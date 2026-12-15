package local_test

import (
	"context"
	"crypto/sha1"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// snapshot lists every file under dir with its contents' hash, except
// the trees in skip.
func snapshot(t *testing.T, dir string, skip ...string) string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		for _, s := range skip {
			if p == s {
				return filepath.SkipDir
			}
		}
		line := p
		if d.Type().IsRegular() {
			data, _ := os.ReadFile(p)
			line += fmt.Sprintf(" %x", sha1.Sum(data))
		} else if d.IsDir() {
			line += "/"
		}
		out = append(out, line)
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// FuzzFolderName gives the store random folder names. A name that does
// not start with / or ~ (those are paths, as in Pine) must never reach a
// file outside the folder collection: nothing else in the test folder
// may change, whatever the store does with the name.
func FuzzFolderName(f *testing.F) {
	for i, s := range []string{
		"a", "..", "../x", "../../x", "a/../../b", "a/./b", "a//b", "a/", "/abs/path", "~/x", "~", "~root/x",
		".hidden", "a/.b", "a\\..\\b", "INBOX", "inbox", "InBoX/x", "x\x00y", "é", "é", "😀", "שלום", "日本語",
		"c d", " ", strings.Repeat("x", 300), strings.Repeat("a/", 40) + "z", "$HOME", "${HOME}/x", "a/..", "...", "-", "a:b",
	} {
		f.Add(s, "a", uint8(i*9))
	}
	f.Fuzz(func(t *testing.T, name, other string, op uint8) {
		for _, n := range []string{name, other} {
			if strings.HasPrefix(n, "/") || strings.HasPrefix(n, "~") || len(n) > 1000 {
				return // a path, as Pine: not a folder name
			}
		}
		dir := t.TempDir()
		home, cache, root := filepath.Join(dir, "home"), filepath.Join(dir, "cache"), filepath.Join(dir, "mail")
		t.Setenv("HOME", home)
		t.Setenv("NEOPINE_CACHE_DIR", cache)
		t.Setenv("NEOPINE_CONFIG_DIR", filepath.Join(dir, "config"))
		inbox := filepath.Join(dir, "spool", "you")
		for _, d := range []string{home, filepath.Dir(inbox), filepath.Join(dir, "outside", "x"), root} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		os.WriteFile(inbox, []byte("From a Mon Dec 14 10:00:00 2026\nSubject: in\n\nIn.\n"), 0o600)
		os.WriteFile(filepath.Join(dir, "outside", "x", "mbox"), []byte("From a Mon Dec 14 10:00:00 2026\nSubject: out\n\nOut.\n"), 0o600)
		os.WriteFile(filepath.Join(dir, "outside", "empty"), nil, 0o600)
		os.WriteFile(filepath.Join(home, "notes"), nil, 0o600)
		formats := []string{"mbox", "mh", "maildir", "mix"}
		acct := &config.Account{Name: "l", Type: "local", InboxPath: inbox, Path: root,
			FolderFormat: formats[int(op/8)%len(formats)], Trash: name}
		st, err := backend.NewStore(acct, backend.Env{})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if err := st.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, dir, root, cache)
		raw := []byte("Subject: x\n\nx\n")
		switch op % 8 {
		case 0:
			st.CreateFolder(ctx, name)
			st.RenameFolder(ctx, name, other)
			st.DeleteFolder(ctx, other)
		case 1:
			st.CreateFolder(ctx, other)
			st.RenameFolder(ctx, other, name)
			st.Append(ctx, name, raw, nil, time.Time{})
			st.Open(ctx, name)
			st.DeleteFolder(ctx, name)
		case 2:
			st.Append(ctx, name, raw, nil, time.Time{}) // Trash is name: made
			if s, err := st.Open(ctx, "INBOX"); err == nil && len(s.UIDs) > 0 {
				st.Copy(ctx, "INBOX", s.UIDs, name)
				st.Move(ctx, "INBOX", s.UIDs, other)
			}
		case 3:
			st.CreateFolder(ctx, name+"/")
			st.CreateFolder(ctx, name+"/"+other)
			st.DeleteFolder(ctx, name+"/"+other)
			st.DeleteFolder(ctx, name)
		default:
			st.Open(ctx, name)
			st.Status(ctx, name)
			st.Search(ctx, name, mail.Query{Text: "x"})
			st.Expunge(ctx, name, nil)
			st.DeleteFolder(ctx, name)
		}
		st.Folders(ctx)
		st.Close()
		after := snapshot(t, dir, root, cache)
		// INBOX is the spool: it may change (Close marks mail old, a Move
		// takes it); nothing else may.
		before = dropLine(before, inbox)
		after = dropLine(after, inbox)
		if before != after {
			t.Fatalf("names %q %q changed files outside the folders:\nbefore:\n%s\nafter:\n%s", name, other, before, after)
		}
	})
}

func dropLine(s, prefix string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
