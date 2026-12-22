package msg

import (
	"os"
	"path/filepath"
	"testing"
)

// Only a file is read: a folder or a device (it never ends) is refused.
func TestLoadAttachmentOnlyFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	at, err := LoadAttachment(p)
	if err != nil || at.Name != "a.txt" || string(at.Data) != "hello" {
		t.Fatalf("a file: %+v, %v", at, err)
	}
	for _, bad := range []string{dir, os.DevNull, filepath.Join(dir, "none")} {
		if at, err := LoadAttachment(bad); err == nil {
			t.Errorf("%s was read: %d bytes", bad, len(at.Data))
		}
	}
}
