package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// allFormats runs a test once for each backup format.
func allFormats(t *testing.T, fn func(t *testing.T, format string)) {
	for _, format := range Formats() {
		t.Run(format, func(t *testing.T) { fn(t, format) })
	}
}

func TestFormats(t *testing.T) {
	got := strings.Join(Formats(), " ")
	for _, want := range []string{"eml", "maildir", "mbox", "mmdf", "mbx", "mtx", "tenex", "mh", "mx", "mix"} {
		if !strings.Contains(" "+got+" ", " "+want+" ") {
			t.Errorf("format %s is missing: %s", want, got)
		}
	}
	if Formats()[0] != FormatEML {
		t.Errorf("the first format is %s, want eml", Formats()[0])
	}
	for _, f := range Formats() {
		if FormatInfo(f) == "" {
			t.Errorf("%s: no description", f)
		}
	}
}

// TestBackup: a first run copies all, a second run nothing, a third run
// only the new message.
func TestBackup(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := filepath.Join(t.TempDir(), "bk")
		s := newFake("Work")
		for i := 1; i <= 5; i++ {
			s.add("INBOX", msgText(i, "hello"))
		}
		s.add("Lists/go", msgText(10, "nested"))
		s.add("Lists", msgText(11, "a folder with mail and a folder in it"))
		s.folder("Empty")
		s.folder("Top").noSelect = true
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}

		res := mustRun(t, o)
		if res.New != 7 || res.Messages != 7 || res.Accounts != 1 || res.Folders != 4 || res.Format != format {
			t.Fatalf("first run: %+v", res.Stats)
		}
		checkHolds(t, dir, format, s)
		if s.connects != 1 || s.closes != 1 {
			t.Errorf("connects %d, closes %d", s.connects, s.closes)
		}

		before, fetches := tree(t, dir), s.fetches
		res = mustRun(t, o)
		if res.New != 0 || s.fetches != fetches {
			t.Fatalf("second run: %d new, %d fetches more", res.New, s.fetches-fetches)
		}
		if after := tree(t, dir); !sameTree(before, after) {
			t.Fatalf("second run changed files:\n%v\n%v", before, after)
		}

		s.add("INBOX", msgText(6, "new"))
		res = mustRun(t, o)
		if res.New != 1 || s.fetches != fetches+1 {
			t.Fatalf("third run: %d new, %d fetches more", res.New, s.fetches-fetches)
		}
		checkHolds(t, dir, format, s)

		c, err := Verify(context.Background(), Options{Dir: dir})
		if err != nil || !c.OK() || c.Copies != 8 || c.Folders != 4 || c.Format != format {
			t.Fatalf("verify: %+v, %v", c, err)
		}
	})
}

func sameTree(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || v != w {
			return false
		}
	}
	return true
}

// TestEMLFiles: the eml format keeps every byte, and the file names tell
// the date and the subject.
func TestEMLFiles(t *testing.T) {
	dir := t.TempDir()
	s := newFake("me")
	raw := "Subject: =?utf-8?q?Za=C5=BC=C3=B3=C5=82=C4=87_g=C4=99=C5=9Bl=C4=85?= / <x>\r\nDate: Mon, 14 Dec 2026 09:30:05 +0100\r\n\r\nbody\r\nFrom here\r\n>From there\r\n\x00\xff bytes"
	s.add("INBOX", raw, mail.FlagSeen, mail.FlagFlagged)
	s.add("INBOX", "no header at all")
	mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}})
	files := mailFiles(t, dir)
	want := "me/INBOX/20261214-083005_Zażółć-gęślą-x_" + exactID([]byte(raw))[:8] + ".eml"
	if len(files) != 2 || files[1] != want {
		t.Fatalf("files: %q, want %q", files, want)
	}
	if !strings.HasPrefix(files[0], "me/INBOX/20261201-100002_no-subject_") {
		t.Errorf("file without a header: %q", files[0])
	}
	if got := readAll(t, filepath.Join(dir, want)); got != raw {
		t.Fatalf("content changed: %q", got)
	}
	fi, err := os.Stat(filepath.Join(dir, want))
	if err != nil || !fi.ModTime().Equal(time.Date(2026, 12, 14, 8, 30, 5, 0, time.UTC)) {
		t.Errorf("file time: %v %v", fi.ModTime(), err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
	}
	// The flags are in the state.
	st := loadFolderState(rootOf(t, dir), "me", "INBOX", "")
	if st.flags[filepath.Base(want)] != "SF" {
		t.Errorf("flags in the state: %q", st.flags)
	}
}

func rootOf(t testing.TB, dir string) fsys {
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return rootFS{root}
}

// TestNeverRemoves: mail that goes away on the server stays in the backup.
func TestNeverRemoves(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		u1 := s.add("INBOX", msgText(1, "one"))
		s.add("INBOX", msgText(2, "two"))
		s.add("Old", msgText(3, "three"))
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
		mustRun(t, o)
		before := inBackup(t, dir)

		s.remove("INBOX", u1)
		s.deleteFolder("Old")
		s.add("INBOX", msgText(4, "four"))
		res := mustRun(t, o)
		if res.New != 1 {
			t.Fatalf("new: %d", res.New)
		}
		after := inBackup(t, dir)
		for folder, ids := range before["a"] {
			if !contains(after["a"][folder], ids) {
				t.Fatalf("%s lost mail: %v -> %v", folder, ids, after["a"][folder])
			}
		}
		if len(after["a"]["INBOX"]) != 3 || len(after["a"]["Old"]) != 1 {
			t.Fatalf("after: %v", after)
		}
		// A run with no account at all removes nothing too.
		mustRun(t, Options{Dir: dir, Format: format})
		if got := inBackup(t, dir); len(got["a"]["INBOX"]) != 3 {
			t.Fatalf("after an empty run: %v", got)
		}
	})
}

// TestRenumber: a folder with a new UIDVALIDITY is read again, and no
// message is written twice.
func TestRenumber(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		for i := 1; i <= 4; i++ {
			s.add("INBOX", msgText(i, "x"))
		}
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
		mustRun(t, o)
		s.remove("INBOX", 2)
		s.renumber("INBOX")
		s.add("INBOX", msgText(9, "new"))
		fetches := s.fetches
		res := mustRun(t, o)
		if res.New != 1 || s.fetches-fetches != 4 {
			t.Fatalf("after new UIDs: %d new, %d fetches", res.New, s.fetches-fetches)
		}
		if got := inBackup(t, dir)["a"]["INBOX"]; len(got) != 5 {
			t.Fatalf("copies: %v", got)
		}
		// The new UIDs are known now.
		fetches = s.fetches
		if res := mustRun(t, o); res.New != 0 || s.fetches != fetches {
			t.Fatalf("next run: %d new, %d fetches", res.New, s.fetches-fetches)
		}
	})
}

// TestNoUIDValidity: a store with UIDVALIDITY 0 (maildir) has no UIDs
// that last: every run reads all, and writes only what is new.
func TestNoUIDValidity(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		s.folder("INBOX").uv = 0
		s.add("INBOX", msgText(1, "x"))
		s.add("INBOX", msgText(2, "y"))
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
		mustRun(t, o)
		// The UIDs now name other messages.
		f := s.folder("INBOX")
		f.msgs[0].uid, f.msgs[1].uid = f.msgs[1].uid, f.msgs[0].uid
		s.add("INBOX", msgText(3, "z"))
		fetches := s.fetches
		res := mustRun(t, o)
		if res.New != 1 || s.fetches-fetches != 3 {
			t.Fatalf("%d new, %d fetches", res.New, s.fetches-fetches)
		}
		checkHolds(t, dir, format, s)
		if got := inBackup(t, dir)["a"]["INBOX"]; len(got) != 3 {
			t.Fatalf("copies: %v", got)
		}
	})
}

// TestSameMessageTwice: two messages with the same bytes in one folder
// are two copies in the backup, also after the folder got new UIDs.
func TestSameMessageTwice(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		s.add("INBOX", msgText(1, "same"))
		s.add("INBOX", msgText(1, "same"))
		s.add("INBOX", msgText(2, "other"))
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
		if res := mustRun(t, o); res.New != 3 {
			t.Fatalf("new: %d", res.New)
		}
		s.renumber("INBOX")
		if res := mustRun(t, o); res.New != 0 {
			t.Fatalf("after new UIDs: %d new", res.New)
		}
		s.add("INBOX", msgText(1, "same"))
		if res := mustRun(t, o); res.New != 1 {
			t.Fatalf("third copy: %d new", res.New)
		}
		got := inBackup(t, dir)["a"]["INBOX"]
		if len(got) != 4 || !contains(got, s.ids(format)["INBOX"]) {
			t.Fatalf("copies: %v", got)
		}
		// One of the three goes: the backup keeps its three.
		s.remove("INBOX", 1)
		if res := mustRun(t, o); res.New != 0 {
			t.Fatalf("after a removal: %d new", res.New)
		}
		if got := inBackup(t, dir)["a"]["INBOX"]; len(got) != 4 {
			t.Fatalf("copies after a removal: %v", got)
		}
	})
}

// TestSameMessageInTwoFolders: each folder has its own copy.
func TestSameMessageInTwoFolders(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		s.add("INBOX", msgText(1, "same"))
		s.add("Archive", msgText(1, "same"))
		if res := mustRun(t, Options{Dir: dir, Format: format, Sources: []Source{s.source()}}); res.New != 2 {
			t.Fatalf("new: %d", res.New)
		}
		checkHolds(t, dir, format, s)
	})
}

// TestStateLost: without its state the backup reads the mail again and
// writes nothing twice.
func TestStateLost(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		for i := 1; i <= 6; i++ {
			s.add("INBOX", msgText(i, "x"))
		}
		s.add("Sub/Deep", msgText(7, "y"))
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
		mustRun(t, o)
		mail := mailFiles(t, dir)

		for _, what := range []string{"folder states", "all state"} {
			if what == "all state" {
				if err := os.RemoveAll(filepath.Join(dir, stateDir)); err != nil {
					t.Fatal(err)
				}
			} else {
				for name := range tree(t, dir) {
					if strings.HasSuffix(name, stateSuffix) {
						os.Remove(filepath.Join(dir, name))
					}
				}
			}
			fetches := s.fetches
			res := mustRun(t, o)
			if res.New != 0 || s.fetches-fetches != 7 {
				t.Fatalf("%s lost: %d new, %d fetches", what, res.New, s.fetches-fetches)
			}
			if got := mailFiles(t, dir); format == FormatEML && strings.Join(got, "\n") != strings.Join(mail, "\n") {
				t.Fatalf("%s lost: files changed\n%v\n%v", what, mail, got)
			}
			checkHolds(t, dir, format, s)
			if got := inBackup(t, dir)["a"]["INBOX"]; len(got) != 6 {
				t.Fatalf("%s lost: copies %v", what, got)
			}
			// And the state is good again.
			fetches = s.fetches
			if res := mustRun(t, o); res.New != 0 || s.fetches != fetches {
				t.Fatalf("%s lost, next run: %d new, %d fetches", what, res.New, s.fetches-fetches)
			}
		}
	})
}

// TestFormatKept: a backup keeps its format.
func TestFormatKept(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	s.add("INBOX", msgText(1, "x"))
	mustRun(t, Options{Dir: dir, Format: "mbox", Sources: []Source{s.source()}})
	if _, err := Run(context.Background(), Options{Dir: dir, Format: "eml", Sources: []Source{s.source()}}); !errors.Is(err, ErrFormat) {
		t.Fatalf("another format: %v", err)
	}
	// No format given: the one the backup has.
	if res := mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}}); res.Format != "mbox" || res.New != 0 {
		t.Fatalf("no format given: %+v", res)
	}
	if _, err := Run(context.Background(), Options{Dir: t.TempDir(), Format: "zip"}); err == nil || !strings.Contains(err.Error(), "unknown backup format") {
		t.Fatalf("unknown format: %v", err)
	}
	if _, err := Run(context.Background(), Options{}); err == nil {
		t.Fatal("no folder: no error")
	}
	// A damaged format file: the format must be given.
	os.WriteFile(filepath.Join(dir, metaFile), []byte("{"), 0o600)
	if _, err := Run(context.Background(), Options{Dir: dir}); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged format file: %v", err)
	}
	if res := mustRun(t, Options{Dir: dir, Format: "MBOX ", Sources: []Source{s.source()}}); res.New != 0 {
		t.Fatalf("format given again: %+v", res)
	}
	if res := mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}}); res.Format != "mbox" {
		t.Fatalf("format file not written again: %+v", res)
	}
}

// TestLocked: one backup writes to a folder at a time.
func TestLocked(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	s.add("INBOX", msgText(1, "x"))
	var inner error
	s.onFetch = func(int, string, mail.UID) error {
		_, inner = Run(context.Background(), Options{Dir: dir, Sources: []Source{newFake("b").source()}})
		return nil
	}
	mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}})
	if !errors.Is(inner, ErrLocked) {
		t.Fatalf("second backup in the same folder: %v", inner)
	}
	// The lock is free again.
	s.onFetch = nil
	mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}})
	// Through a link it is the same folder.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	s.add("INBOX", msgText(2, "y"))
	s.onFetch = func(int, string, mail.UID) error {
		_, inner = Run(context.Background(), Options{Dir: link})
		return nil
	}
	inner = nil
	mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}})
	if !errors.Is(inner, ErrLocked) {
		t.Fatalf("second backup through a link: %v", inner)
	}
}

// TestFilters: -folder and -exclude.
func TestFilters(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	for _, f := range []string{"INBOX", "Sent", "Trash", "Lists/go"} {
		s.add(f, msgText(1, f))
	}
	res := mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}, Folders: []string{"inbox", "Lists/go"}})
	if res.Folders != 2 || res.New != 2 {
		t.Fatalf("only: %+v", res.Stats)
	}
	res = mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}, Exclude: []string{"Trash"}})
	if res.Folders != 3 || res.New != 1 {
		t.Fatalf("exclude: %+v", res.Stats)
	}
	if got := inBackup(t, dir)["a"]; len(got) != 3 || got["Trash"] != nil {
		t.Fatalf("backup: %v", got)
	}
}

// TestEmptyMessage: a message with no bytes is not written, is no error,
// and is not read again.
func TestEmptyMessage(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		s := newFake("a")
		s.add("INBOX", "")
		s.add("INBOX", msgText(1, "x"))
		o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
		if res := mustRun(t, o); res.New != 1 {
			t.Fatalf("new: %d", res.New)
		}
		fetches := s.fetches
		if res := mustRun(t, o); res.New != 0 || s.fetches != fetches {
			t.Fatalf("second run: %d new, %d fetches", res.New, s.fetches-fetches)
		}
	})
}

// TestDeletedFlag: a copy is never marked deleted, so a mail program that
// opens the backup does not expunge it.
func TestDeletedFlag(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	s.add("INBOX", msgText(1, "x"), mail.FlagDeleted, mail.FlagSeen)
	mustRun(t, Options{Dir: dir, Format: "mbox", Sources: []Source{s.source()}})
	text := readAll(t, filepath.Join(dir, "a", "INBOX.mbox"))
	if !strings.Contains(text, "Status: RO") || strings.Contains(text, "X-Status: D") {
		t.Fatalf("mbox:\n%s", text)
	}
}

// TestTwoAccounts: accounts whose names differ only by case get two
// directories.
func TestTwoAccounts(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir := t.TempDir()
		a, b := newFake("Work"), newFake("work")
		a.add("INBOX", msgText(1, "a"))
		b.add("INBOX", msgText(2, "b"))
		b.add("INBOX", msgText(3, "b"))
		o := Options{Dir: dir, Format: format, Sources: []Source{a.source(), b.source()}}
		res := mustRun(t, o)
		if res.Accounts != 2 || res.New != 3 {
			t.Fatalf("%+v", res.Stats)
		}
		got := inBackup(t, dir)
		if len(got["Work"]["INBOX"]) != 1 || len(got["work~2"]["INBOX"]) != 2 {
			t.Fatalf("backup: %v", got)
		}
		if res := mustRun(t, o); res.New != 0 {
			t.Fatalf("second run: %d new", res.New)
		}
		// The other order finds the same directories.
		o.Sources = []Source{b.source(), a.source()}
		if res := mustRun(t, o); res.New != 0 {
			t.Fatalf("other order: %d new", res.New)
		}
	})
}

// TestProgress: the events tell what happens.
func TestProgress(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	s.add("INBOX", msgText(1, "x"))
	s.add("INBOX", msgText(2, "y"))
	var lines []string
	var last Event
	res := mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}, Progress: func(e Event) {
		if e.Text != "" {
			lines = append(lines, e.Text)
		}
		if e.Todo > 0 {
			last = e
		}
	}})
	if len(lines) != 2 || lines[0] != "Counted 2 messages in 1 folder: 2 to read" || lines[1] != "INBOX: reading 2 of 2" {
		t.Errorf("lines: %q", lines)
	}
	if last.Done != 2 || last.Todo != 2 || last.Account != "a" || last.Folder != "INBOX" || last.Stats.New != 2 {
		t.Errorf("last event: %+v", last)
	}
	if tot := last.Total; tot.Folders != 1 || tot.Messages != 2 || tot.Todo != 2 || tot.Done != 2 || last.Counting {
		t.Errorf("last event, the whole run: %+v", last)
	}
	if res.Bytes != int64(len(msgText(1, "x"))+len(msgText(2, "y"))) {
		t.Errorf("bytes: %d", res.Bytes)
	}
}
