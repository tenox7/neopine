package mbox

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

// TestLiveSpool works on a real system mailbox while a delivery program
// writes to it, as a mail server does. make spooltest runs it in Debian
// in Docker, with /var/mail owned by root:mail and dotlockfile.
//
// NeoPine marks the even messages read and removes every third one, again
// and again while mail comes in. At the end every message must be there
// once, the removed ones not at all.
func TestLiveSpool(t *testing.T) {
	p := os.Getenv("NEOPINE_TEST_SPOOL")
	if p == "" {
		t.Skip("set NEOPINE_TEST_SPOOL (make spooltest)")
	}
	n, _ := strconv.Atoi(os.Getenv("NEOPINE_TEST_N"))
	mb, err := local.Lookup("mbox").Open(p, local.Options{TempDir: t.TempDir(), Missing: true})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", os.Getenv("NEOPINE_TEST_DELIVER"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	removed := map[int]bool{}
	pass := func() {
		msgs, err := mb.Scan()
		if err != nil {
			t.Fatal(err)
		}
		var gone, seen []mail.UID
		for _, m := range msgs {
			h, err := mb.Header(m.UID)
			if err != nil {
				t.Fatal(err)
			}
			k := liveNumber(h)
			if k == 0 {
				t.Fatalf("message without its number:\n%s", h)
			}
			switch {
			case k%3 == 0:
				gone = append(gone, m.UID)
				removed[k] = true
			case k%2 == 0 && !m.Flags.Has(mail.FlagSeen):
				seen = append(seen, m.UID)
			}
		}
		if err := mb.SetFlags(seen, []mail.Flag{mail.FlagSeen}, true); err != nil {
			t.Fatal(err)
		}
		if err := mb.Remove(gone); err != nil {
			t.Fatal(err)
		}
		if err := mb.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	passes := 0
	for running := true; running; passes++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("delivery: %v", err)
			}
			running = false
		default:
			time.Sleep(20 * time.Millisecond)
		}
		pass()
	}
	if err := mb.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d passes", passes)

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for k := 1; k <= n; k++ {
		c := bytes.Count(data, []byte(fmt.Sprintf("Subject: live %d\n", k)))
		want := 1
		if k%3 == 0 {
			want = 0
		}
		if c != want {
			t.Errorf("message %d is there %d times, want %d", k, c, want)
		}
	}
	check, err := local.Lookup("mbox").Open(p, local.Options{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	msgs, err := check.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != n-n/3 {
		t.Errorf("%d messages, want %d", len(msgs), n-n/3)
	}
	for _, m := range msgs {
		h, _ := check.Header(m.UID)
		if k := liveNumber(h); k%2 == 0 && !m.Flags.Has(mail.FlagSeen) {
			t.Errorf("message %d not marked read", k)
		}
	}
}

func liveNumber(h []byte) int {
	i := bytes.Index(h, []byte("Subject: live "))
	if i < 0 {
		return 0
	}
	rest := h[i+len("Subject: live "):]
	j := bytes.IndexByte(rest, '\n')
	k, _ := strconv.Atoi(string(rest[:j]))
	return k
}
