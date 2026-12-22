package maildir

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// TestFolderSize: the size of a folder is the size of its message files.
func TestFolderSize(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	st, err := backend.NewStore(&config.Account{Name: "m", Type: "maildir", Path: root}, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	fs, ok := st.(mail.FolderSizer)
	if !ok || !fs.QuickSize() {
		t.Fatal("the maildir store has no quick sizes")
	}
	os.WriteFile(filepath.Join(root, "new", "100.A.host"), []byte(msg1), 0o600)
	os.WriteFile(filepath.Join(root, "cur", "200.B.host:2,S"), []byte(msg2), 0o600)
	os.WriteFile(filepath.Join(root, "tmp", "300.C.host"), []byte("a delivery that is not done"), 0o600)
	os.WriteFile(filepath.Join(root, "cur", ".hidden"), []byte("no message"), 0o600)
	if err := st.CreateFolder(ctx, "Archive"); err != nil {
		t.Fatal(err)
	}
	if n, err := fs.FolderSize(ctx, "INBOX"); err != nil || n != int64(len(msg1)+len(msg2)) {
		t.Fatalf("INBOX: %d %v, want %d", n, err, len(msg1)+len(msg2))
	}
	if n, err := fs.FolderSize(ctx, "Archive"); err != nil || n != 0 {
		t.Fatalf("an empty folder: %d %v", n, err)
	}
	if _, err := fs.FolderSize(ctx, "NoSuch"); err == nil {
		t.Fatal("a folder that is not there has a size")
	}
	if _, err := fs.FolderSize(ctx, "../x"); err == nil {
		t.Fatal("a size for a name that leaves the mail directory")
	}
}
