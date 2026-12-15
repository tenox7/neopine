package maildir

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// fuzzFlags are the flags a maildir keeps (Work is not one of them).
var fuzzFlags = []mail.Flag{mail.FlagSeen, mail.FlagAnswered, mail.FlagFlagged, mail.FlagDeleted,
	mail.FlagDraft, mail.FlagForwarded, "Work"}

// mdModel is what each folder must hold: message text -> its flags (as
// sorted letters). Every text is different.
type mdModel map[string]map[string]string

func letters(fs mail.Flags) string {
	return infoSuffix(fs)[3:]
}

// mdRun runs ops from data on two Stores of one maildir tree, and on the
// files themselves as other programs would, and checks the tree against
// the model after each one.
func mdRun(t *testing.T, data []byte) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "Maildir")
	var stores [2]mail.Store
	for i := range stores {
		st, err := backend.NewStore(&config.Account{Name: "m", Type: "maildir", Path: root}, backend.Env{})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		stores[i] = st
	}
	model := mdModel{"INBOX": {}}
	names := []string{"INBOX", "a", "b", "a.c", "Trash", "missing"}
	pos, n := 0, 0
	next := func() byte {
		if pos >= len(data) {
			return 0
		}
		pos++
		return data[pos-1]
	}
	// pick finds a message of folder f in st: its UID and text.
	pick := func(st mail.Store, f string, b byte) (mail.UID, string, bool) {
		fst, err := st.Open(ctx, f)
		if err != nil || len(fst.UIDs) == 0 {
			return 0, "", false
		}
		uid := fst.UIDs[int(b)%len(fst.UIDs)]
		m, err := st.Fetch(ctx, f, uid)
		if err != nil {
			t.Fatalf("fetch %s %d: %v", f, uid, err)
		}
		return uid, string(m.Raw), true
	}
	var log []string
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("ops:\n%s", strings.Join(log, "\n"))
		}
	})
	for steps := 0; pos < len(data) && steps < 60; steps++ {
		op, st := next(), stores[next()%2]
		f, g := names[int(next())%len(names)], names[int(next())%len(names)]
		var fl []mail.Flag
		for i, b := 0, next(); i < len(fuzzFlags); i++ {
			if b&(1<<i) != 0 {
				fl = append(fl, fuzzFlags[i])
			}
		}
		_, fok := model[f]
		_, gok := model[g]
		log = append(log, fmt.Sprintf("op %d %s %s %v", op%12, f, g, fl))
		switch op % 12 {
		case 0, 1: // append
			n++
			text := fmt.Sprintf("Subject: m%d\n\nbody %d\n", n, n)
			if next()%4 == 0 {
				text = fmt.Sprintf("Subject: m%d\r\n\r\n%s", n, data[pos:min(len(data), pos+8)])
			}
			date := time.Unix(int64(next())*1e6, 0)
			err := st.Append(ctx, f, []byte(text), fl, date)
			if fok != (err == nil) {
				t.Fatalf("append to %s (exists %v): %v", f, fok, err)
			}
			if err == nil {
				model[f][text] = letters(mail.NewFlags(fl...))
			}
		case 2: // copy
			uid, text, ok := pick(st, f, next())
			if _, dup := model[g][text]; !ok || dup && f != g {
				continue // the model holds each text once in a folder
			}
			err := st.Copy(ctx, f, []mail.UID{uid}, g)
			if gok != (err == nil) {
				t.Fatalf("copy %s to %s (exists %v): %v", f, g, gok, err)
			}
			if err == nil && f != g {
				model[g][text] = model[f][text]
			}
			if err == nil && f == g {
				// The same text twice in one folder: the model cannot
				// tell them apart, so take the copy away again.
				fst, _ := st.Open(ctx, f)
				for _, u := range fst.UIDs {
					if m, _ := st.Fetch(ctx, f, u); u != uid && m != nil && string(m.Raw) == text {
						if err := st.SetFlags(ctx, f, []mail.UID{u}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
							t.Fatal(err)
						}
						if err := st.Expunge(ctx, f, []mail.UID{u}); err != nil {
							t.Fatal(err)
						}
						break
					}
				}
			}
		case 3: // move
			uid, text, ok := pick(st, f, next())
			if _, dup := model[g][text]; !ok || dup && f != g {
				continue
			}
			err := st.Move(ctx, f, []mail.UID{uid}, g)
			if want := gok && f != g; want != (err == nil) {
				t.Fatalf("move %s to %s (exists %v): %v", f, g, gok, err)
			}
			if err == nil {
				model[g][text] = model[f][text]
				delete(model[f], text)
			}
		case 4, 5: // flags
			uid, text, ok := pick(st, f, next())
			if !ok {
				continue
			}
			add := next()%2 == 0
			if err := st.SetFlags(ctx, f, []mail.UID{uid}, fl, add); err != nil {
				t.Fatalf("flags: %v", err)
			}
			fs := mail.Flags{}
			for _, c := range model[f][text] {
				fs[letterFlag(byte(c))] = true
			}
			for _, x := range fl {
				if add {
					fs[x] = true
				} else {
					delete(fs, x)
				}
			}
			model[f][text] = mergeLetters(model[f][text], letters(fs))
		case 6: // expunge
			if !fok {
				continue
			}
			var uids []mail.UID
			all := next()%2 == 0
			if !all {
				uid, _, ok := pick(st, f, next())
				if !ok {
					continue
				}
				uids = []mail.UID{uid}
			}
			fst, err := st.Open(ctx, f)
			if err != nil {
				t.Fatal(err)
			}
			gone := map[string]bool{}
			for _, u := range fst.UIDs {
				m, err := st.Fetch(ctx, f, u)
				if err != nil {
					t.Fatal(err)
				}
				if fst.Flags[u].Has(mail.FlagDeleted) && (all || slices.Contains(uids, u)) {
					gone[string(m.Raw)] = true
				}
			}
			if err := st.Expunge(ctx, f, uids); err != nil {
				t.Fatalf("expunge: %v", err)
			}
			for text := range gone {
				delete(model[f], text)
			}
		case 7: // another program delivers into new/, maybe under a name cur has
			if !fok {
				continue
			}
			n++
			text := fmt.Sprintf("Subject: mda%d\n\nmda %d\n", n, n)
			name := fmt.Sprintf("%d.mda.host", n)
			if cur, _ := os.ReadDir(filepath.Join(mdDir(root, f), "cur")); len(cur) > 0 && next()%2 == 0 {
				name = key(cur[int(next())%len(cur)].Name())
			}
			if err := os.WriteFile(filepath.Join(mdDir(root, f), "new", name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			model[f][text] = ""
		case 8: // another program changes flags (with a keyword letter)
			if !fok {
				continue
			}
			cur, _ := os.ReadDir(filepath.Join(mdDir(root, f), "cur"))
			if len(cur) == 0 {
				continue
			}
			old := cur[int(next())%len(cur)].Name()
			fs := mail.NewFlags(fl...)
			delete(fs, "Work")
			nl := letters(fs)
			if next()%2 == 0 {
				nl = mergeLetters(nl, "a")
			}
			raw, err := os.ReadFile(filepath.Join(mdDir(root, f), "cur", old))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(mdDir(root, f), "cur", old), filepath.Join(mdDir(root, f), "cur", key(old)+":2,"+nl)); err != nil {
				t.Fatal(err)
			}
			model[f][string(raw)] = nl
		case 9: // create
			err := st.CreateFolder(ctx, f)
			if f == "INBOX" || fok {
				continue // INBOX refused; an existing folder stays as it is
			}
			if err != nil {
				t.Fatalf("create %s: %v", f, err)
			}
			model[f] = map[string]string{}
		case 10: // rename
			err := st.RenameFolder(ctx, f, g)
			ok := fok && !gok && f != "INBOX" && g != "INBOX"
			if ok != (err == nil) {
				t.Fatalf("rename %s to %s: %v", f, g, err)
			}
			if err == nil {
				for name, m := range model {
					if name == f || strings.HasPrefix(name, f+delim) {
						delete(model, name)
						model[g+strings.TrimPrefix(name, f)] = m
					}
				}
			}
		case 11: // delete an empty folder (the UI copies the mail first)
			if !fok || f == "INBOX" || len(model[f]) > 0 {
				continue
			}
			if err := st.DeleteFolder(ctx, f); err != nil {
				t.Fatalf("delete %s: %v", f, err)
			}
			delete(model, f)
		}
		mdCheck(t, stores[next()%2], model, log)
	}
	mdCheck(t, stores[0], model, log)
	mdCheck(t, stores[1], model, log)
}

func mdDir(root, f string) string {
	if f == "INBOX" {
		return root
	}
	return filepath.Join(root, "."+f)
}

func letterFlag(c byte) mail.Flag {
	for _, fl := range flagLetters {
		if fl.c == c {
			return fl.f
		}
	}
	return mail.Flag("letter " + string(c))
}

// mergeLetters is the known letters of b with the keyword letters of a.
func mergeLetters(a, b string) string {
	out := []byte(b)
	for _, c := range []byte(a + b) {
		if (c < 'A' || c > 'Z') && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return string(out)
}

// mdCheck compares the folders of st with the model: the same folders,
// the same texts byte for byte, each once, with the same flags.
func mdCheck(t *testing.T, st mail.Store, model mdModel, log []string) {
	t.Helper()
	ctx := context.Background()
	fail := func(format string, a ...any) {
		t.Helper()
		t.Fatalf("%s\nops:\n%s", fmt.Sprintf(format, a...), strings.Join(log, "\n"))
	}
	folders, err := st.Folders(ctx)
	if err != nil {
		fail("folders: %v", err)
	}
	var got, want []string
	for _, f := range folders {
		got = append(got, f.Name)
	}
	for f := range model {
		want = append(want, f)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		fail("folders %v, want %v", got, want)
	}
	for f, msgs := range model {
		fst, err := st.Open(ctx, f)
		if err != nil {
			fail("open %s: %v", f, err)
		}
		seen := map[string]bool{}
		for _, uid := range fst.UIDs {
			m, err := st.Fetch(ctx, f, uid)
			if err != nil {
				fail("fetch %s %d: %v", f, uid, err)
			}
			text := string(m.Raw)
			wl, ok := msgs[text]
			if !ok {
				fail("%s: message not in the model: %q", f, text)
			}
			if seen[text] {
				fail("%s: message twice: %q", f, text)
			}
			seen[text] = true
			name := filepath.Base(fst2path(t, st, f, uid))
			gl := ""
			if i := strings.Index(name, ":2,"); i >= 0 {
				gl = name[i+3:]
			}
			if gl != wl {
				fail("%s: %q has flags %q, want %q", f, text, gl, wl)
			}
		}
		for text := range msgs {
			if !seen[text] {
				fail("%s: message lost: %q", f, text)
			}
		}
		status, err := st.Status(ctx, f)
		if err != nil || status.Messages != len(msgs) {
			fail("status %s: %d messages, want %d (%v)", f, status.Messages, len(msgs), err)
		}
	}
}

func fst2path(t *testing.T, st mail.Store, f string, uid mail.UID) string {
	s := st.(*Store)
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.pathLocked(f, uid)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// FuzzMaildirModel runs random actions of two NeoPine sessions and of
// other programs on one maildir tree: no message may be lost, changed,
// doubled or get wrong flags.
func FuzzMaildirModel(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0, 1, 2, 0, 0, 1, 0, 3, 0, 0, 2, 0, 0})
	f.Add([]byte{9, 0, 1, 0, 0, 0, 0, 1, 0, 0, 7, 0, 1, 0, 0, 1, 0, 3, 1, 1, 0, 0, 0})
	f.Add([]byte{0, 0, 0, 0, 0xff, 0, 7, 1, 0, 0, 0, 1, 1, 8, 0, 0, 0, 3, 0, 1, 4, 1, 0, 0, 1, 0, 0, 6, 0, 0, 0, 0, 0})
	f.Add([]byte{9, 0, 2, 0, 0, 0, 9, 0, 3, 0, 0, 0, 0, 0, 3, 0, 0, 2, 3, 0, 3, 3, 0, 0, 10, 1, 1, 2, 0, 0, 10, 0, 2, 3, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		t.Setenv("NEOPINE_CONFIG_DIR", t.TempDir())
		t.Setenv("NEOPINE_CACHE_DIR", t.TempDir())
		mdRun(t, data)
	})
}

// TestMaildirSameKey: a message delivered into new/ under the name of a
// message in cur must not replace it or hide it.
func TestMaildirSameKey(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Maildir")
	st, err := backend.NewStore(&config.Account{Name: "m", Type: "maildir", Path: root}, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "cur", "1.x.host:2,S"), []byte("one"), 0o600)
	os.WriteFile(filepath.Join(root, "new", "1.x.host"), []byte("two"), 0o600)
	fst, err := st.Open(ctx, "INBOX")
	if err != nil || len(fst.UIDs) != 2 {
		t.Fatalf("open: %v %v", fst, err)
	}
	if _, err := os.Stat(filepath.Join(root, "new", "1.x.host")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("new/ not emptied: %v", err)
	}
}

// TestMaildirOddDirs: a directory NeoPine cannot name as a folder (made
// by another program) must not make the folder list fail.
func TestMaildirOddDirs(t *testing.T) {
	root := t.TempDir()
	st, err := backend.NewStore(&config.Account{Name: "m", Type: "maildir", Path: root}, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"..x", ".a..b", `.c\d`, ".INBOX", ".ok"} {
		if err := makeMaildir(filepath.Join(root, d)); err != nil {
			t.Fatal(err)
		}
	}
	folders, err := st.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range folders {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"INBOX", "ok"}) {
		t.Fatalf("folders %v", names)
	}
}
