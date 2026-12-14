package mbx

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func msgText(i int) string {
	return fmt.Sprintf("From: a%d@example.com\r\nSubject: test %d\r\n\r\nbody %d\r\n", i, i, i)
}

func open(t *testing.T, path string) *Box {
	t.Helper()
	mb, err := format{}.Open(path, local.Options{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return mb.(*Box)
}

func scan(t *testing.T, b *Box) []local.Msg {
	t.Helper()
	msgs, err := b.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

var date0 = time.Date(2026, 12, 10, 12, 0, 1, 0, time.FixedZone("", 3600))

func fill(t *testing.T) (string, *Box) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "box")
	if err := (format{}).Create(path); err != nil {
		t.Fatal(err)
	}
	b := open(t, path)
	for i := 1; i <= 3; i++ {
		fl := mail.NewFlags()
		if i == 2 {
			fl = mail.NewFlags(mail.FlagSeen, mail.FlagForwarded)
		}
		// LF in, CRLF stored.
		if err := b.Append([]byte(strings.ReplaceAll(msgText(i), "\r\n", "\n")), fl, date0.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	return path, b
}

func TestAppendReopen(t *testing.T) {
	path, b := fill(t)
	b.Close()
	head, _ := os.ReadFile(path)
	if !(format{}).Detect(path, head[:512]) || len(head) < hdrSize {
		t.Fatal("Detect: no")
	}
	b = open(t, path)
	defer b.Close()
	msgs := scan(t, b)
	if len(msgs) != 3 {
		t.Fatalf("%d messages", len(msgs))
	}
	for i, m := range msgs {
		raw, err := b.Read(m.UID)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != msgText(i+1) {
			t.Errorf("message %d: %q", i+1, raw)
		}
		if !m.Date.Equal(date0.Add(time.Duration(i+1) * time.Hour)) {
			t.Errorf("date %v", m.Date)
		}
	}
	if !msgs[1].Flags.Has(mail.FlagSeen) || !msgs[1].Flags.Has(mail.FlagForwarded) || msgs[0].Flags.Has(mail.FlagSeen) {
		t.Errorf("flags %v %v", msgs[0].Flags, msgs[1].Flags)
	}
	if len(b.keywords) != 1 || b.keywords[0] != string(mail.FlagForwarded) {
		t.Errorf("keywords %q", b.keywords)
	}
}

func TestSetFlagsPersist(t *testing.T) {
	path, b := fill(t)
	msgs := scan(t, b)
	if err := b.SetFlags([]mail.UID{msgs[0].UID, msgs[2].UID}, []mail.Flag{mail.FlagFlagged, "Work"}, true); err != nil {
		t.Fatal(err)
	}
	if err := b.SetFlags([]mail.UID{msgs[1].UID}, []mail.Flag{mail.FlagSeen}, false); err != nil {
		t.Fatal(err)
	}
	b.Close()
	b = open(t, path)
	defer b.Close()
	got := scan(t, b)
	if !got[0].Flags.Has(mail.FlagFlagged) || !got[2].Flags.Has("Work") ||
		got[1].Flags.Has(mail.FlagSeen) || !got[1].Flags.Has(mail.FlagForwarded) || got[1].Flags.Has("Work") {
		t.Errorf("after reopen: %v / %v / %v", got[0].Flags, got[1].Flags, got[2].Flags)
	}
	raw, _ := b.Read(got[2].UID)
	if string(raw) != msgText(3) {
		t.Errorf("text changed: %q", raw)
	}
}

func TestRemoveOnlyGiven(t *testing.T) {
	path, b := fill(t)
	msgs := scan(t, b)
	before, _ := os.ReadFile(path)
	r2 := b.byUID[msgs[1].UID]
	if err := b.Remove([]mail.UID{msgs[1].UID}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if len(after) != len(before) {
		t.Fatal("size changed")
	}
	field := after[r2.text-23 : r2.text-11]
	if string(field) != fmt.Sprintf("%08x%04x", r2.ubits, r2.sbits) || r2.sbits&local.FExpunged == 0 {
		t.Errorf("field %q", field)
	}
	// Only the 12 flag bytes of message 2 changed.
	copy(after[r2.text-23:r2.text-11], before[r2.text-23:r2.text-11])
	if !bytes.Equal(after, before) {
		t.Error("other bytes changed")
	}
	got := scan(t, b)
	if len(got) != 2 || got[0].UID != msgs[0].UID || got[1].UID != msgs[2].UID {
		t.Fatalf("after Remove: %v", got)
	}
	b.Close()
	b = open(t, path)
	defer b.Close()
	if got := scan(t, b); len(got) != 2 {
		t.Fatalf("after reopen: %d messages", len(got))
	}
}

func TestExternalAppend(t *testing.T) {
	path, b := fill(t)
	defer b.Close()
	msgs := scan(t, b)
	text := msgText(4)
	fd, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	fmt.Fprintf(fd, "11-Dec-2026 08:00:00 +0000,%d;000000000000-00000000\r\n%s", len(text), text)
	fd.Close()
	got := scan(t, b)
	if len(got) != 4 || got[0].UID != msgs[0].UID || got[2].UID != msgs[2].UID || got[3].UID <= msgs[2].UID {
		t.Fatalf("after delivery: %v", got)
	}
	raw, _ := b.Read(got[3].UID)
	if string(raw) != text {
		t.Errorf("new message %q", raw)
	}
}

// cclientFile is an MBX file as c-client writes it: two keywords, a
// message with $Forwarded, seen, flagged and answered, an expunged one,
// and a deleted one.
func cclientFile() (string, []string) {
	m := []string{
		"Subject: one\r\n\r\nfirst\r\n",
		"Subject: gone\r\n\r\nexpunged\r\n",
		"Subject: three\r\n\r\nthird\r\n",
	}
	var h strings.Builder
	h.WriteString("*mbx*\r\n5f0a1b2c00000003\r\n$Forwarded\r\nWork\r\n")
	for i := 2; i < nKeywords; i++ {
		h.WriteString("\r\n")
	}
	hdr := []byte(h.String())
	hdr = append(hdr, make([]byte, hdrSize-10-len(hdr))...)
	hdr = append(hdr, "0000abcd\r\n"...)
	data := string(hdr) +
		fmt.Sprintf(" 2-Dec-1992 05:53:22 -0700,%d;00000001001d-00000001\r\n%s", len(m[0]), m[0]) +
		fmt.Sprintf(" 3-Dec-1992 05:53:22 -0700,%d;000000008011-00000002\r\n%s", len(m[1]), m[1]) +
		fmt.Sprintf("10-Dec-2026 23:59:59 +0100,%d;000000020012-00000003\r\n%s", len(m[2]), m[2])
	return data, m
}

func TestCClientFile(t *testing.T) {
	data, m := cclientFile()
	path := filepath.Join(t.TempDir(), "box")
	os.WriteFile(path, []byte(data), 0o600)
	if !(format{}).Detect(path, []byte(data[:512])) {
		t.Fatal("Detect: no")
	}
	b := open(t, path)
	defer b.Close()
	got := scan(t, b)
	if len(got) != 2 {
		t.Fatalf("%d messages (the expunged one must not show)", len(got))
	}
	f := got[0].Flags
	if !f.Has(mail.FlagSeen) || !f.Has(mail.FlagFlagged) || !f.Has(mail.FlagAnswered) || !f.Has(mail.FlagForwarded) || f.Has("Work") {
		t.Errorf("flags 1: %v", f)
	}
	if f := got[1].Flags; !f.Has(mail.FlagDeleted) || !f.Has("Work") || f.Has(mail.FlagSeen) {
		t.Errorf("flags 3: %v", f)
	}
	if want := time.Date(1992, 12, 2, 5, 53, 22, 0, time.FixedZone("", -7*3600)); !got[0].Date.Equal(want) {
		t.Errorf("date %v", got[0].Date)
	}
	raw, _ := b.Read(got[1].UID)
	if string(raw) != m[2] {
		t.Errorf("text %q", raw)
	}
	// A flag change writes only the flags, and keeps the c-client UID.
	if err := b.SetFlags([]mail.UID{got[1].UID}, []mail.Flag{mail.FlagDeleted}, false); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if want := strings.Replace(data, "000000020012-00000003", "000000020010-00000003", 1); string(after) != want {
		t.Errorf("file after SetFlags differs")
	}
}

func TestBadFiles(t *testing.T) {
	for _, head := range []string{"*mbx*\n0000", "From x Wed Dec  2 05:53:22 1992\n", "*mbx*\r\nzzzzzzzzzzzzzzzz\r\n"} {
		if (format{}).Detect("", []byte(head)) {
			t.Errorf("Detect(%q): yes", head)
		}
	}
}
