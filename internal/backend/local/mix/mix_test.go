package mix

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func newBox(t *testing.T) (string, *Box) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "box")
	if err := (format{}).Create(dir); err != nil {
		t.Fatal(err)
	}
	return dir, open(t, dir)
}

func open(t *testing.T, dir string) *Box {
	t.Helper()
	if !(format{}).Detect(dir, nil) {
		t.Fatal("not detected as MIX")
	}
	mb, err := format{}.Open(dir, local.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mb.Close() })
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

func msgText(n string) []byte {
	return []byte("From: a@example.com\nSubject: " + n + "\n\nbody " + n + "\n")
}

func TestCreateLayout(t *testing.T) {
	dir, _ := newBox(t)
	meta, _ := os.ReadFile(filepath.Join(dir, metaFile))
	if !regexp.MustCompile(`^S([0-9a-f]{8})\r\nV([0-9a-f]{8})\r\nL00000000\r\nN([0-9a-f]{8})\r\n$`).Match(meta) {
		t.Fatalf("meta = %q", meta)
	}
	n := regexp.MustCompile(`N([0-9a-f]{8})`).FindSubmatch(meta)[1]
	for _, f := range []string{idxFile, statFile, ".mix" + string(n)} {
		if fi, err := os.Stat(filepath.Join(dir, f)); err != nil || fi.Size() != 0 {
			t.Fatalf("%s: %v", f, err)
		}
	}
}

func TestAppendReadFlags(t *testing.T) {
	dir, b := newBox(t)
	date := time.Date(2026, 12, 11, 13, 14, 15, 0, time.FixedZone("", -7*3600))
	for i, fl := range []mail.Flags{
		mail.NewFlags(mail.FlagSeen),
		mail.NewFlags(mail.FlagFlagged, mail.FlagForwarded),
		{},
	} {
		if err := b.Append(msgText(string(rune('A'+i))), fl, date); err != nil {
			t.Fatal(err)
		}
	}
	msgs := scan(t, b)
	if len(msgs) != 3 || msgs[0].UID != 1 || msgs[2].UID != 3 {
		t.Fatalf("msgs = %+v", msgs)
	}
	if !msgs[0].Flags.Has(mail.FlagSeen) || !msgs[1].Flags.Has(mail.FlagFlagged) ||
		!msgs[1].Flags.Has(mail.FlagForwarded) || len(msgs[2].Flags) != 0 {
		t.Fatalf("flags = %v %v %v", msgs[0].Flags, msgs[1].Flags, msgs[2].Flags)
	}
	if !msgs[0].Date.Equal(date) {
		t.Fatalf("date = %v", msgs[0].Date)
	}

	// The files as c-client writes them.
	idx, _ := os.ReadFile(filepath.Join(dir, idxFile))
	if !regexp.MustCompile(`^S[0-9a-f]{8}\r\n(:0000000[123]:20261211131415-0700:[0-9a-f]{8}:[0-9a-f]{8}:[0-9a-f]{8}:[0-9a-f]{8}:[0-9a-f]{8}:\r\n){3}$`).Match(idx) {
		t.Fatalf("index = %q", idx)
	}
	st, _ := os.ReadFile(filepath.Join(dir, statFile))
	if !regexp.MustCompile(`^S[0-9a-f]{8}\r\n:00000001:00000000:0001:[0-9a-f]{8}:\r\n:00000002:00000001:0004:[0-9a-f]{8}:\r\n:00000003:00000000:0000:[0-9a-f]{8}:\r\n$`).Match(st) {
		t.Fatalf("status = %q", st)
	}
	meta, _ := os.ReadFile(filepath.Join(dir, metaFile))
	if !regexp.MustCompile(`\r\nL00000003\r\nN[0-9a-f]{8}\r\nK\$Forwarded\r\n$`).Match(meta) {
		t.Fatalf("meta = %q", meta)
	}
	n := regexp.MustCompile(`N([0-9a-f]{8})`).FindSubmatch(meta)[1]
	data, _ := os.ReadFile(filepath.Join(dir, ".mix"+string(n)))
	want := ":msg:00000001:20261211131415-0700:0000002b:\r\nFrom: a@example.com\r\nSubject: A\r\n\r\nbody A\r\n"
	if !strings.HasPrefix(string(data), want) {
		t.Fatalf("data = %q", data)
	}

	// Another program (a second Box) sees the same.
	b2 := open(t, dir)
	msgs2 := scan(t, b2)
	if len(msgs2) != 3 || !msgs2[1].Flags.Has(mail.FlagForwarded) {
		t.Fatalf("reopen = %+v", msgs2)
	}
	h, err := b2.Header(2)
	if err != nil || string(h) != "From: a@example.com\r\nSubject: B\r\n\r\n" {
		t.Fatalf("header = %q, %v", h, err)
	}
	raw, err := b2.Read(3)
	if err != nil || string(raw) != "From: a@example.com\r\nSubject: C\r\n\r\nbody C\r\n" {
		t.Fatalf("read = %q, %v", raw, err)
	}
	if _, err := b2.Read(9); !errors.Is(err, mail.ErrNotFound) {
		t.Fatalf("read 9: %v", err)
	}
}

func TestSetFlagsRemove(t *testing.T) {
	dir, b := newBox(t)
	for _, n := range []string{"A", "B", "C"} {
		if err := b.Append(msgText(n), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	scan(t, b)
	if err := b.SetFlags([]mail.UID{1, 3}, []mail.Flag{mail.FlagSeen, mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := b.SetFlags([]mail.UID{3}, []mail.Flag{mail.FlagSeen}, false); err != nil {
		t.Fatal(err)
	}
	msgs := scan(t, open(t, dir))
	if !msgs[0].Flags.Has(mail.FlagSeen) || !msgs[0].Flags.Has(mail.FlagDeleted) || len(msgs[1].Flags) != 0 ||
		msgs[2].Flags.Has(mail.FlagSeen) || !msgs[2].Flags.Has(mail.FlagDeleted) {
		t.Fatalf("flags after reopen: %+v", msgs)
	}

	if err := b.Remove([]mail.UID{2}); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove([]mail.UID{7}); !errors.Is(err, mail.ErrNotFound) {
		t.Fatalf("remove 7: %v", err)
	}
	b3 := open(t, dir)
	msgs = scan(t, b3)
	if len(msgs) != 2 || msgs[0].UID != 1 || msgs[1].UID != 3 {
		t.Fatalf("after remove: %+v", msgs)
	}
	for uid, n := range map[mail.UID]string{1: "A", 3: "C"} {
		raw, err := b3.Read(uid)
		if err != nil || !strings.Contains(string(raw), "body "+n) {
			t.Fatalf("read %d: %q %v", uid, raw, err)
		}
	}
	// A new message after a removal gets a new UID, never an old one.
	if err := b3.Append(msgText("D"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	msgs = scan(t, b)
	if len(msgs) != 3 || msgs[2].UID != 4 {
		t.Fatalf("after append: %+v", msgs)
	}
}

func TestOtherProgramAppends(t *testing.T) {
	dir, b1 := newBox(t)
	if err := b1.Append(msgText("A"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(scan(t, b1)) != 1 {
		t.Fatal("want 1")
	}
	b2 := open(t, dir)
	if err := b2.Append(msgText("B"), mail.NewFlags(mail.FlagAnswered), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := b2.SetFlags([]mail.UID{1}, []mail.Flag{mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	msgs := scan(t, b1)
	if len(msgs) != 2 || !msgs[1].Flags.Has(mail.FlagAnswered) || !msgs[0].Flags.Has(mail.FlagFlagged) {
		t.Fatalf("b1 sees %+v", msgs)
	}
	raw, err := b1.Read(2)
	if err != nil || !strings.Contains(string(raw), "body B") {
		t.Fatalf("read: %q %v", raw, err)
	}
}

func TestRollDataFile(t *testing.T) {
	dir, b := newBox(t)
	big := []byte("Subject: big\n\n" + strings.Repeat("x", 700<<10) + "\n")
	for i := 0; i < 2; i++ {
		if err := b.Append(big, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if b.ents[0].file == b.ents[1].file {
		t.Fatal("second message should go to a new file")
	}
	ents, _ := os.ReadDir(dir)
	n := 0
	for _, e := range ents {
		if regexp.MustCompile(`^\.mix[0-9a-f]{8}$`).MatchString(e.Name()) {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d message files", n)
	}
	raw, err := open(t, dir).Read(2)
	if err != nil || len(raw) != len(big)+3 {
		t.Fatalf("read big: %d %v", len(raw), err)
	}
}

// A mailbox written by hand in c-client's exact layout.
func TestReadCClientLayout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cc")
	os.Mkdir(dir, 0o700)
	m1 := "Date: Fri, 11 Dec 2026 10:00:00 +0100\r\nSubject: one\r\n\r\nfirst\r\n"
	m2 := "Subject: two\r\n\r\nsecond\r\n"
	r1 := ":msg:00000005:20261211100000+0100:" + hex8(len(m1)) + ":\r\n"
	r2 := ":msg:00000009:20261211110000+0100:" + hex8(len(m2)) + ":\r\n"
	files := map[string]string{
		metaFile: "S675a0003\r\nV675a0000\r\nL00000009\r\nN675a0000\r\nKwork $Forwarded\r\n",
		idxFile: "S675a0002\r\n" +
			":00000005:20261211100000+0100:" + hex8(len(m1)) + ":675a0000:00000000:" + hex8(len(r1)) + ":" + hex8(len(m1)-len("first\r\n")) + ":\r\n" +
			":00000009:20261211110000+0100:" + hex8(len(m2)) + ":675a0000:" + hex8(len(r1)+len(m1)) + ":" + hex8(len(r2)) + ":" + hex8(len(m2)-len("second\r\n")) + ":\r\n",
		statFile:       "S675a0002\r\n:00000005:00000002:0011:675a0001:\r\n:00000009:00000001:000c:675a0002:\r\n",
		".mix675a0000": r1 + m1 + r2 + m2,
	}
	for n, d := range files {
		os.WriteFile(filepath.Join(dir, n), []byte(d), 0o600)
	}
	b := open(t, dir)
	msgs := scan(t, b)
	if len(msgs) != 2 || msgs[0].UID != 5 || msgs[1].UID != 9 {
		t.Fatalf("msgs = %+v", msgs)
	}
	if f := msgs[0].Flags; !f.Has(mail.FlagSeen) || !f.Has(mail.FlagForwarded) || f.Has(mail.Flag("work")) || len(f) != 2 {
		t.Fatalf("flags 5 = %v", f)
	}
	if f := msgs[1].Flags; !f.Has(mail.FlagFlagged) || !f.Has(mail.FlagAnswered) || !f.Has(mail.Flag("work")) || len(f) != 3 {
		t.Fatalf("flags 9 = %v", f)
	}
	want := time.Date(2026, 12, 11, 11, 0, 0, 0, time.FixedZone("", 3600))
	if !msgs[1].Date.Equal(want) {
		t.Fatalf("date = %v", msgs[1].Date)
	}
	if h, err := b.Header(5); err != nil || string(h) != "Date: Fri, 11 Dec 2026 10:00:00 +0100\r\nSubject: one\r\n\r\n" {
		t.Fatalf("header = %q %v", h, err)
	}
	if raw, err := b.Read(9); err != nil || string(raw) != m2 {
		t.Fatalf("read = %q %v", raw, err)
	}
	// Flag changes keep the fOLD bit and the record layout.
	if err := b.SetFlags([]mail.UID{9}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	st, _ := os.ReadFile(filepath.Join(dir, statFile))
	if !regexp.MustCompile(`^S[0-9a-f]{8}\r\n:00000005:00000002:0011:675a0001:\r\n:00000009:00000001:000e:[0-9a-f]{8}:\r\n$`).Match(st) {
		t.Fatalf("status = %q", st)
	}
}

func hex8(n int) string { return fmt.Sprintf("%08x", n) }

func TestDelete(t *testing.T) {
	dir, b := newBox(t)
	if err := b.Append(msgText("A"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Open elsewhere: delete must refuse.
	if err := (format{}).Delete(dir); err == nil {
		t.Fatal("deleted an open mailbox")
	}
	b.Close()
	os.Mkdir(filepath.Join(dir, "sub"), 0o700)
	if err := (format{}).Delete(dir); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "sub" {
		t.Fatalf("left: %v", ents)
	}
	os.Remove(filepath.Join(dir, "sub"))
	dir2, b2 := newBox(t)
	b2.Close()
	if err := (format{}).Delete(dir2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir2); !os.IsNotExist(err) {
		t.Fatalf("dir stays: %v", err)
	}
}
