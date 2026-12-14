package mx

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

// An index as c-client writes it.
func TestReadCClientIndex(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "box")
	os.Mkdir(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "1"), raw(1), 0o600)
	os.WriteFile(filepath.Join(dir, "3"), raw(3), 0o600)
	os.WriteFile(filepath.Join(dir, indexName),
		[]byte("V5f000000L00000003Kwork\nKhome\nM00000001;00000001.0001M00000003;00000002.000c"), 0o600)
	if !(format{}).Detect(dir, nil) {
		t.Fatal("not detected")
	}
	msgs := scan(t, open(t, dir))
	if len(msgs) != 2 || msgs[0].UID != 1 || msgs[1].UID != 3 {
		t.Fatalf("%+v", msgs)
	}
	f1, f3 := msgs[0].Flags, msgs[1].Flags
	if !f1.Has(mail.FlagSeen) || !f1.Has("work") || len(f1) != 2 {
		t.Fatalf("msg 1: %v", f1)
	}
	if !f3.Has(mail.FlagFlagged) || !f3.Has(mail.FlagAnswered) || !f3.Has("home") || len(f3) != 3 {
		t.Fatalf("msg 3: %v", f3)
	}
	ix := parseIndex([]byte("V5f000000L00000003Kwork\nKhome\nM00000001;00000001.0001M00000003;00000002.000c"))
	if got := string(ix.bytes([]uint32{1, 3})); got != "V5f000000L00000003Kwork\nKhome\nM00000001;00000001.0001M00000003;00000002.000c" {
		t.Fatalf("written again: %q", got)
	}
}

func TestMX(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "box")
	if err := (format{}).Create(dir); err != nil {
		t.Fatal(err)
	}
	if !(format{}).Detect(dir, nil) {
		t.Fatal("new box not detected")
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
	ixData, _ := os.ReadFile(filepath.Join(dir, indexName))
	ix := parseIndex(ixData)
	if ix.last != 3 || len(ix.recs) != 3 || ix.recs[3].sys != local.FSeen|local.FAnswered {
		t.Fatalf("index %q", ixData)
	}

	mb = open(t, dir)
	msgs := scan(t, mb)
	if len(msgs) != 3 {
		t.Fatalf("%d messages", len(msgs))
	}
	for i, m := range msgs {
		got, err := mb.Read(m.UID)
		if m.UID != mail.UID(i+1) || err != nil || string(got) != string(raw(i+1)) || !m.Date.Equal(date) {
			t.Fatalf("msg %d: %+v %q %v", i, m, got, err)
		}
		h, _ := mb.Header(m.UID)
		if !strings.HasSuffix(string(h), "\r\n\r\n") || strings.Contains(string(h), "body") {
			t.Fatalf("header %q", h)
		}
	}
	if !msgs[2].Flags.Has(mail.FlagForwarded) || !msgs[1].Flags.Has(mail.FlagFlagged) || msgs[1].Flags.Has(mail.FlagSeen) {
		t.Fatalf("flags %v %v", msgs[1].Flags, msgs[2].Flags)
	}

	if err := mb.SetFlags([]mail.UID{2}, []mail.Flag{mail.FlagSeen, mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	msgs = scan(t, open(t, dir))
	if !msgs[1].Flags.Has(mail.FlagDeleted) || !msgs[1].Flags.Has(mail.FlagSeen) {
		t.Fatalf("after SetFlags: %v", msgs[1].Flags)
	}

	if err := mb.Remove([]mail.UID{2}); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]bool{"1": true, "2": false, "3": true} {
		if _, err := os.Stat(filepath.Join(dir, n)); (err == nil) != want {
			t.Fatalf("file %s: %v", n, err)
		}
	}
	ixData, _ = os.ReadFile(filepath.Join(dir, indexName))
	if strings.Contains(string(ixData), "M00000002") {
		t.Fatalf("record of 2 stays: %q", ixData)
	}

	// Another program adds file 7; the next Append takes 8.
	os.WriteFile(filepath.Join(dir, "7"), raw(7), 0o600)
	if got := scan(t, mb); len(got) != 3 || got[2].UID != 7 {
		t.Fatalf("new file: %+v", got)
	}
	if err := mb.Append(raw(8), nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "8")); err != nil {
		t.Fatal(err)
	}

	// A changed file is not removed by an old UID.
	os.WriteFile(filepath.Join(dir, "1"), []byte("Subject: x\n\nanother, longer message\n"), 0o600)
	if err := mb.Remove([]mail.UID{1}); !errors.Is(err, mail.ErrNotFound) {
		t.Fatalf("remove changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "1")); err != nil {
		t.Fatal("changed file removed")
	}

	if err := (format{}).Delete(dir); err != nil {
		t.Fatal(err)
	}
}
