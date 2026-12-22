package local_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// TestFolderSize: the size of a folder is what it has on the disk: its
// file, or the files of its directory without the folders in it.
func TestFolderSize(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	fs, ok := e.st.(mail.FolderSizer)
	if !ok || !fs.QuickSize() {
		t.Fatal("the local store has no quick sizes")
	}
	size := func(name string) int64 {
		t.Helper()
		n, err := fs.FolderSize(ctx, name)
		if err != nil {
			t.Fatalf("FolderSize(%q): %v", name, err)
		}
		return n
	}
	if got := size("INBOX"); got != int64(len(spool)) {
		t.Fatalf("INBOX: %d, want %d", got, len(spool))
	}
	os.MkdirAll(filepath.Join(e.root, "lists"), 0o700)
	os.WriteFile(filepath.Join(e.root, "lists", "go"), []byte(spool), 0o600)
	os.WriteFile(filepath.Join(e.root, "empty"), nil, 0o600)
	if got := size("lists/go"); got != int64(len(spool)) {
		t.Fatalf("lists/go: %d, want %d", got, len(spool))
	}
	if got := size("empty"); got != 0 {
		t.Fatalf("an empty folder: %d", got)
	}
	if got := size("lists"); got != 0 {
		t.Fatalf("a directory that holds only folders: %d (its folders must not count)", got)
	}
	if _, err := fs.FolderSize(ctx, "nosuch"); !errors.Is(err, mail.ErrNoFolder) {
		t.Fatalf("a folder that is not there: %v", err)
	}
	if _, err := fs.FolderSize(ctx, "../spool/you"); err == nil {
		t.Fatal("a size for a path outside the folder collection by a relative name")
	}

	// A folder that is a directory (MH): its messages count, the folder
	// inside it does not.
	mh := filepath.Join(e.root, "mh")
	os.MkdirAll(filepath.Join(mh, "inner"), 0o700)
	os.WriteFile(filepath.Join(mh, ".mh_sequences"), nil, 0o600)
	os.WriteFile(filepath.Join(mh, "1"), []byte("Subject: a\n\nbody\n"), 0o600)
	os.WriteFile(filepath.Join(mh, "2"), []byte("Subject: bb\n\nbody\n"), 0o600)
	os.WriteFile(filepath.Join(mh, "inner", ".mh_sequences"), nil, 0o600)
	os.WriteFile(filepath.Join(mh, "inner", "1"), []byte("Subject: inner, and longer than the others\n\nbody\n"), 0o600)
	if got, want := size("mh"), int64(len("Subject: a\n\nbody\n")+len("Subject: bb\n\nbody\n")); got != want {
		t.Fatalf("MH folder: %d, want %d", got, want)
	}

	// A maildir folder: the files of cur and new.
	md := filepath.Join(e.root, "md")
	for _, sub := range []string{"cur", "new", "tmp"} {
		os.MkdirAll(filepath.Join(md, sub), 0o700)
	}
	os.WriteFile(filepath.Join(md, "cur", "1.a.host:2,S"), []byte("Subject: x\n\n1234\n"), 0o600)
	os.WriteFile(filepath.Join(md, "new", "2.b.host"), []byte("Subject: y\n\n12\n"), 0o600)
	if got, want := size("md"), int64(len("Subject: x\n\n1234\n")+len("Subject: y\n\n12\n")); got != want {
		t.Fatalf("maildir folder: %d, want %d", got, want)
	}

	// No spool file yet.
	os.Remove(e.inbox)
	if got := size("INBOX"); got != 0 {
		t.Fatalf("INBOX with no spool file: %d", got)
	}
}
