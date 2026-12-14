package mh

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func setup(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MH", "")
	return home
}

func raw(n int) []byte {
	return []byte(fmt.Sprintf("From: a@b.c\r\nSubject: msg %d\r\n\r\nbody %d\r\n", n, n))
}

func open(t *testing.T, dir string) local.Mailbox {
	t.Helper()
	mb, err := format{}.Open(dir, local.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return mb
}

func scan(t *testing.T, mb local.Mailbox) []local.Msg {
	t.Helper()
	msgs, err := mb.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestMH(t *testing.T) {
	home := setup(t)
	dir := filepath.Join(home, "Mail", "inbox")
	os.MkdirAll(filepath.Dir(dir), 0o700)
	if err := (format{}).Create(dir); err != nil {
		t.Fatal(err)
	}
	if !(format{}).Detect(dir, nil) {
		t.Fatal("new folder not detected")
	}
	mb := open(t, dir)
	date := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for i, fs := range []mail.Flags{
		mail.NewFlags(mail.FlagSeen),
		mail.NewFlags(mail.FlagFlagged),
		mail.NewFlags(mail.FlagSeen, mail.FlagAnswered, mail.FlagForwarded),
	} {
		if err := mb.Append(raw(i+1), fs, date); err != nil {
			t.Fatal(err)
		}
	}
	seq, _ := os.ReadFile(filepath.Join(dir, seqName))
	if s := string(seq); !strings.Contains(s, "unseen: 2\n") || !strings.Contains(s, "flagged: 2\n") ||
		!strings.Contains(s, "replied: 3\n") || !strings.Contains(s, "forwarded: 3\n") {
		t.Fatalf("sequences:\n%s", s)
	}

	mb = open(t, dir) // read back from disk
	msgs := scan(t, mb)
	if len(msgs) != 3 {
		t.Fatalf("got %d messages", len(msgs))
	}
	want := []mail.Flags{
		mail.NewFlags(mail.FlagSeen),
		mail.NewFlags(mail.FlagFlagged),
		mail.NewFlags(mail.FlagSeen, mail.FlagAnswered, mail.FlagForwarded),
	}
	for i, m := range msgs {
		if m.UID != mail.UID(i+1) || !m.Date.Equal(date) || len(m.Flags) != len(want[i]) {
			t.Fatalf("msg %d: %+v", i, m)
		}
		for f := range want[i] {
			if !m.Flags.Has(f) {
				t.Fatalf("msg %d: no %s in %v", i, f, m.Flags)
			}
		}
		got, err := mb.Read(m.UID)
		if err != nil || string(got) != string(raw(i+1)) {
			t.Fatalf("read %d: %q %v", i, got, err)
		}
		h, err := mb.Header(m.UID)
		if err != nil || string(h) != fmt.Sprintf("From: a@b.c\r\nSubject: msg %d\r\n\r\n", i+1) {
			t.Fatalf("header %d: %q %v", i, h, err)
		}
	}

	// SetFlags persists.
	if err := mb.SetFlags([]mail.UID{2}, []mail.Flag{mail.FlagSeen, mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := mb.SetFlags([]mail.UID{1}, []mail.Flag{mail.FlagSeen}, false); err != nil {
		t.Fatal(err)
	}
	msgs = scan(t, open(t, dir))
	if msgs[0].Flags.Has(mail.FlagSeen) || !msgs[1].Flags.Has(mail.FlagSeen) || !msgs[1].Flags.Has(mail.FlagDeleted) {
		t.Fatalf("flags after SetFlags: %v %v", msgs[0].Flags, msgs[1].Flags)
	}

	// Remove takes out only the given message, and its sequences.
	if err := mb.Remove([]mail.UID{2}); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]bool{"1": true, "2": false, "3": true} {
		if _, err := os.Stat(filepath.Join(dir, n)); (err == nil) != want {
			t.Fatalf("file %s: %v", n, err)
		}
	}
	seq, _ = os.ReadFile(filepath.Join(dir, seqName))
	if strings.Contains(string(seq), "2") {
		t.Fatalf("2 left in sequences:\n%s", seq)
	}
	if got := scan(t, mb); len(got) != 2 || got[0].UID != 1 || got[1].UID != 3 {
		t.Fatalf("after remove: %+v", got)
	}

	// Mail another program adds is seen.
	os.WriteFile(filepath.Join(dir, "10"), raw(10), 0o600)
	if got := scan(t, mb); len(got) != 3 || got[2].UID != 10 || got[2].Flags.Has(mail.FlagSeen) == false {
		// not in unseen: \Seen (mutt reads MH this way)
		t.Fatalf("new file: %+v", got)
	}

	// The next Append takes 11.
	if err := mb.Append(raw(11), nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "11")); err != nil {
		t.Fatal(err)
	}

	// A renumbered file is a new message: the old UID is gone, and
	// Remove with it removes nothing.
	os.WriteFile(filepath.Join(dir, "1"), []byte("Subject: other\n\nother message, longer\n"), 0o600)
	future := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(dir, "1"), future, future)
	if err := mb.Remove([]mail.UID{1}); !errors.Is(err, mail.ErrNotFound) {
		t.Fatalf("remove of a changed file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "1")); err != nil {
		t.Fatal("changed file removed")
	}
	got := scan(t, mb)
	for _, m := range got {
		if m.UID == 1 {
			t.Fatal("UID 1 given again")
		}
	}
	if last := got[len(got)-1]; last.UID <= 11 {
		t.Fatalf("renumbered file UID %d", last.UID)
	}

	// Delete removes the folder.
	if err := (format{}).Delete(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("folder stays")
	}
}

func TestOtherSequencesKept(t *testing.T) {
	home := setup(t)
	os.WriteFile(filepath.Join(home, ".mh_profile"), []byte("Path: Mail\nUnseen-Sequence: new\n"), 0o600)
	dir := filepath.Join(home, "Mail", "inbox")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "1"), raw(1), 0o600)
	os.WriteFile(filepath.Join(dir, "2"), raw(2), 0o600)
	os.WriteFile(filepath.Join(dir, seqName), []byte("cur: 1\nmine: 1-2\nnew: 2\n  \n"), 0o644)
	if !(format{}).Detect(dir, nil) {
		t.Fatal("not detected")
	}
	mb := open(t, dir)
	msgs := scan(t, mb)
	if !msgs[0].Flags.Has(mail.FlagSeen) || msgs[1].Flags.Has(mail.FlagSeen) {
		t.Fatalf("flags: %v %v", msgs[0].Flags, msgs[1].Flags)
	}
	if err := mb.SetFlags([]mail.UID{2}, []mail.Flag{mail.FlagSeen}, true); err != nil {
		t.Fatal(err)
	}
	seq, _ := os.ReadFile(filepath.Join(dir, seqName))
	if string(seq) != "cur: 1\nmine: 1-2\n" {
		t.Fatalf("sequences:\n%q", seq)
	}
	if fi, _ := os.Stat(filepath.Join(dir, seqName)); fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestRanges(t *testing.T) {
	s := parseSeqs([]byte("unseen: 1-3 5\n 7-8\nx: 9\n"))
	if got := formatRanges(s.get("unseen").nums); got != "1-3 5 7-8" {
		t.Fatal(got)
	}
	if !s.has("x", 9) || s.has("x", 8) {
		t.Fatal("x")
	}
}
