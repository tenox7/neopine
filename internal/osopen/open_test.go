package osopen

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestOpenCommand: a chosen command gets the target as one argument, even
// with spaces and shell characters in it.
func TestOpenCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	target := "https://example.com/a b?x=1&y=$(echo no)"
	if err := Open(target, `printf %s >`+out); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if b, _ := os.ReadFile(out); string(b) == target {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(out)
	t.Fatalf("got %q", b)
}
