//go:build unix

package term

import (
	"os"
	"testing"
	"time"
)

// TestReadUntil: the probe stops at the end of the DA1 answer and leaves
// the keys typed after it; it stops at EOF and at the timeout.
func TestReadUntil(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	w.Write([]byte("\x1b_Gi=31;OK\x1b\\\x1b[?62;4cjk"))
	if got := readUntil(int(r.Fd()), 'c', 2*time.Second); got != "\x1b_Gi=31;OK\x1b\\\x1b[?62;4c" {
		t.Errorf("got %q", got)
	}
	start := time.Now()
	if got := readUntil(int(r.Fd()), 'c', 100*time.Millisecond); got != "jk" {
		t.Errorf("after the answer: got %q, want the keys", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("timeout not kept")
	}
	w.Close()
	if got := readUntil(int(r.Fd()), 'c', 2*time.Second); got != "" {
		t.Errorf("EOF: got %q", got)
	}
}
