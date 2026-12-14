package mbox

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

// A mailbox as Pine writes it: the internal data message, Status headers,
// a quoted From line and one that is no From line.
const pineBox = "From MAILER-DAEMON Wed Dec  9 10:00:00 2026\n" +
	"Date: 09 Dec 2026 10:00:00 +0000\n" +
	"From: Mail System Internal Data <MAILER-DAEMON@host>\n" +
	"Subject: DON'T DELETE THIS MESSAGE -- FOLDER INTERNAL DATA\n" +
	"X-IMAP: 1765274400 0000000003 $Forwarded\n" +
	"Status: RO\n\n" +
	"This text is part of the internal format of your mail folder.\n\n" +
	"From alice@example.com Wed Dec  9 10:01:00 2026\n" +
	"From: Alice <alice@example.com>\n" +
	"Subject: one\n" +
	"Status: RO\n" +
	"X-Status: A\n" +
	"X-Keywords: $Forwarded\n" +
	"X-UID: 1\n\n" +
	"Hello.\n" +
	">From the quoted line\n" +
	"From here, not a From line\n\n" +
	"From bob@example.com Wed Dec  9 10:02:00 2026\n" +
	"From: Bob <bob@example.com>\n" +
	"Subject: two\n\n" +
	"Second.\n\n" +
	"From carol@example.com Wed Dec  9 10:03:00 2026\n" +
	"From: Carol <carol@example.com>\n" +
	"Subject: three\n" +
	"Status: O\n" +
	"X-Status: F\n\n" +
	"Third.\n"

func setup(t *testing.T, name, text string) (string, local.Options) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if text != "" {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p, local.Options{TempDir: filepath.Join(dir, "tmp")}
}

func open(t *testing.T, p string, opt local.Options) *Box {
	t.Helper()
	mb, err := local.Lookup("mbox").Open(p, opt)
	if err != nil {
		t.Fatal(err)
	}
	return mb.(*Box)
}

func scan(t *testing.T, b local.Mailbox) []local.Msg {
	t.Helper()
	msgs, err := b.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func read(t *testing.T, b local.Mailbox, uid mail.UID) string {
	t.Helper()
	raw, err := b.Read(uid)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestDetect(t *testing.T) {
	f := local.Lookup("mbox")
	for _, c := range []struct {
		head string
		want bool
	}{
		{"From alice@example.com Wed Dec  9 10:01:00 2026\n", true},
		{"From alice Wed Dec 2 05:53 1992\n", true},
		{"From alice Wed Dec 2 05:53:22 PST 1992\n", true},
		{"From alice Wed Dec 2 05:53:22 -0700 1992\n", true},
		{"From alice Wed Dec 2 05:53:22 1992 -0700\n", true},
		{"From - Wed Dec 2 05:53:22 1992\n", true},
		{"From here, not a From line\n", false},
		{"Return-Path: <a@b>\n", false},
	} {
		if got := f.Detect("x", []byte(c.head)); got != c.want {
			t.Errorf("Detect(%q) = %v", c.head, got)
		}
	}
	if !local.Lookup("mmdf").Detect("x", []byte(mmdfSep+"From: a\n")) {
		t.Error("MMDF not detected")
	}
}

func TestReadPineBox(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	b := open(t, p, opt)
	defer b.Close()
	msgs := scan(t, b)
	if len(msgs) != 3 {
		t.Fatalf("got %d messages, want 3 (the internal data message hidden)", len(msgs))
	}
	if !msgs[0].Flags.Has(mail.FlagSeen) || !msgs[0].Flags.Has(mail.FlagAnswered) || !msgs[0].Flags.Has(mail.FlagForwarded) {
		t.Errorf("flags of one: %v", msgs[0].Flags)
	}
	if len(msgs[1].Flags) != 0 {
		t.Errorf("flags of two: %v", msgs[1].Flags)
	}
	if msgs[2].Flags.Has(mail.FlagSeen) || !msgs[2].Flags.Has(mail.FlagFlagged) {
		t.Errorf("flags of three: %v", msgs[2].Flags)
	}
	if want := time.Date(2026, 12, 9, 10, 2, 0, 0, time.Local); !msgs[1].Date.Equal(want) {
		t.Errorf("date %v, want %v", msgs[1].Date, want)
	}
	got := read(t, b, msgs[0].UID)
	want := "From: Alice <alice@example.com>\nSubject: one\n\nHello.\n>From the quoted line\nFrom here, not a From line\n"
	if got != want {
		t.Errorf("Read:\n%q\nwant\n%q", got, want)
	}
	if got := read(t, b, msgs[2].UID); !strings.HasSuffix(got, "\n\nThird.\n") || strings.Contains(got, "Status") {
		t.Errorf("last message: %q", got)
	}
	h, err := b.Header(msgs[1].UID)
	if err != nil || string(h) != "From: Bob <bob@example.com>\nSubject: two\n\n" {
		t.Errorf("Header: %q %v", h, err)
	}
}

// segments cuts a mailbox text at its From lines.
func segments(text string) []string {
	var out []string
	for _, part := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(part, "From ") && isFrom([]byte(part)) || len(out) == 0 {
			out = append(out, part)
			continue
		}
		out[len(out)-1] += part
	}
	return out
}

func TestSyncFlagsAndRemove(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	b := open(t, p, opt)
	msgs := scan(t, b)
	if err := b.SetFlags([]mail.UID{msgs[1].UID}, []mail.Flag{mail.FlagSeen, mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove([]mail.UID{msgs[2].UID}); err != nil {
		t.Fatal(err)
	}
	if got := scan(t, b); len(got) != 2 {
		t.Fatalf("removed message still listed: %d", len(got))
	}
	data, _ := os.ReadFile(p)
	if string(data) != pineBox {
		t.Fatal("the file changed before Sync")
	}
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(p)
	seg, old := segments(string(data)), segments(pineBox)
	if len(seg) != 3 {
		t.Fatalf("got %d messages in the file, want 3:\n%s", len(seg), data)
	}
	if seg[0] != old[0] || seg[1] != old[1] {
		t.Error("untouched messages changed")
	}
	if !strings.Contains(seg[2], "Subject: two\nStatus: RO\nX-Status: F\n\nSecond.\n") {
		t.Errorf("flags not written:\n%s", seg[2])
	}
	if strings.Contains(string(data), "Third.") {
		t.Error("removed message still in the file")
	}
	// The UIDs stay; a new reader sees the same.
	after := scan(t, b)
	if after[0].UID != msgs[0].UID || after[1].UID != msgs[1].UID || !after[1].Flags.Has(mail.FlagFlagged) {
		t.Errorf("after Sync: %+v", after)
	}
	b.Close()
	b2 := open(t, p, opt)
	defer b2.Close()
	re := scan(t, b2)
	if len(re) != 2 || !re[1].Flags.Has(mail.FlagSeen) || !re[1].Flags.Has(mail.FlagFlagged) {
		t.Errorf("reopened: %+v", re)
	}
}

func TestDeliveryWhileOpen(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	b := open(t, p, opt)
	defer b.Close()
	msgs := scan(t, b)
	if err := b.SetFlags([]mail.UID{msgs[0].UID}, []mail.Flag{mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	// The mail system delivers a message.
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("\nFrom dave@example.com Wed Dec  9 11:00:00 2026\nFrom: dave@example.com\nSubject: new\n\nNew mail.\n")
	f.Close()
	got := scan(t, b)
	if len(got) != 4 || got[3].UID <= msgs[2].UID || got[0].UID != msgs[0].UID || got[2].UID != msgs[2].UID {
		t.Fatalf("after delivery: %+v", got)
	}
	if !got[0].Flags.Has(mail.FlagFlagged) {
		t.Error("pending flag lost")
	}
	if r := read(t, b, got[3].UID); !strings.Contains(r, "New mail.") {
		t.Errorf("new mail: %q", r)
	}
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), "New mail.") || len(segments(string(data))) != 5 {
		t.Errorf("delivered mail lost by Sync:\n%s", data)
	}
}

func TestRewriteByAnotherProgram(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	b := open(t, p, opt)
	defer b.Close()
	msgs := scan(t, b)
	b.SetFlags([]mail.UID{msgs[2].UID}, []mail.Flag{mail.FlagSeen}, true)
	b.Remove([]mail.UID{msgs[1].UID})
	// Another program removes message one, and changes no other.
	old := segments(pineBox)
	text := old[0] + old[2] + old[3]
	if err := os.WriteFile(p+".new", []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Rename(p+".new", p)
	got := scan(t, b)
	if len(got) != 1 || got[0].UID != msgs[2].UID || !got[0].Flags.Has(mail.FlagSeen) {
		t.Fatalf("after the rewrite: %+v", got)
	}
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if strings.Contains(string(data), "Second.") || !strings.Contains(string(data), "Subject: three\nStatus: RO\nX-Status: F\n") {
		t.Errorf("after Sync:\n%s", data)
	}
}

func TestAppendToMissingInbox(t *testing.T) {
	p, opt := setup(t, "inbox", "")
	opt.Missing = true
	b := open(t, p, opt)
	if len(scan(t, b)) != 0 {
		t.Fatal("missing file not empty")
	}
	raw := "From: Eve <eve@example.com>\r\nReturn-Path: <eve@example.com>\r\nSubject: hi\r\n\r\nFrom the start.\r\nbye\r\n"
	date := time.Date(2026, 12, 10, 8, 0, 0, 0, time.Local)
	if err := b.Append([]byte(raw), mail.NewFlags(mail.FlagSeen), date); err != nil {
		t.Fatal(err)
	}
	if err := b.Append([]byte("Subject: two\n\nno end of line"), nil, date); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	want := "From eve@example.com Thu Dec 10 08:00:00 2026\n" +
		"From: Eve <eve@example.com>\nReturn-Path: <eve@example.com>\nSubject: hi\n" +
		"Status: RO\nX-Status: \n\n>From the start.\nbye\n\n" +
		"From MAILER-DAEMON Thu Dec 10 08:00:00 2026\nSubject: two\nStatus: O\nX-Status: \n\nno end of line\n\n"
	if string(data) != want {
		t.Errorf("file:\n%q\nwant\n%q", data, want)
	}
	msgs := scan(t, b)
	if len(msgs) != 2 || !msgs[0].Flags.Has(mail.FlagSeen) || !msgs[0].Date.Equal(date) {
		t.Fatalf("%+v", msgs)
	}
	if got := read(t, b, msgs[0].UID); got != "From: Eve <eve@example.com>\nReturn-Path: <eve@example.com>\nSubject: hi\n\n>From the start.\nbye\n" {
		t.Errorf("Read: %q", got)
	}
	b.Close()
}

func TestMMDF(t *testing.T) {
	p, opt := setup(t, "box", "")
	if err := local.Lookup("mmdf").Create(p); err != nil {
		t.Fatal(err)
	}
	if f, err := local.Detect(p); err != nil || f.Name() != "mmdf" {
		t.Fatalf("new MMDF detected as %v %v", f, err)
	}
	mb, err := local.Lookup("mmdf").Open(p, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan(t, mb)) != 0 {
		t.Fatal("new MMDF not empty")
	}
	for _, s := range []string{"one", "two", "three"} {
		if err := mb.Append([]byte("Subject: "+s+"\n\nFrom "+s+"\n\x01\x01\x01\x01\n"), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	msgs := scan(t, mb)
	if len(msgs) != 3 {
		t.Fatalf("got %d", len(msgs))
	}
	if got := read(t, mb, msgs[1].UID); got != "Subject: two\n\nFrom two\n\n" {
		t.Errorf("Read: %q", got)
	}
	mb.SetFlags([]mail.UID{msgs[0].UID}, []mail.Flag{mail.FlagDeleted}, true)
	mb.Remove([]mail.UID{msgs[1].UID})
	if err := mb.Close(); err != nil {
		t.Fatal(err)
	}
	mb, _ = local.Lookup("mmdf").Open(p, opt)
	defer mb.Close()
	msgs = scan(t, mb)
	if len(msgs) != 2 || !msgs[0].Flags.Has(mail.FlagDeleted) || !strings.Contains(read(t, mb, msgs[1].UID), "three") {
		t.Errorf("after reopen: %+v", msgs)
	}
}

func TestLocked(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	b := open(t, p, opt)
	defer b.Close()
	msgs := scan(t, b)
	b.SetFlags([]mail.UID{msgs[0].UID}, []mail.Flag{mail.FlagFlagged}, true)
	old := local.LockTimeout
	local.LockTimeout = 500 * time.Millisecond
	defer func() { local.LockTimeout = old }()
	os.WriteFile(p+".lock", []byte("1\n"), 0o644)
	if err := b.Sync(); !errors.Is(err, local.ErrLocked) {
		t.Fatalf("Sync with a fresh lock: %v", err)
	}
	if data, _ := os.ReadFile(p); string(data) != pineBox {
		t.Fatal("wrote without the lock")
	}
	// A lock from a crash long ago is removed.
	past := time.Now().Add(-time.Hour)
	os.Chtimes(p+".lock", past, past)
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p + ".lock"); err == nil {
		t.Error("lock left behind")
	}
}

func TestRewriteFailureKeepsCopy(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	f, err := os.Open(p) // read only: writing back fails
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = local.Rewrite(f, p, 10, opt.TempDir, func(w io.Writer) error {
		_, err := io.WriteString(w, "new text")
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "saved") {
		t.Fatalf("Rewrite into a read-only file: %v", err)
	}
	saved, _ := filepath.Glob(filepath.Join(opt.TempDir, "*.saved"))
	if len(saved) != 1 {
		t.Fatalf("saved copies: %v", saved)
	}
	if data, _ := os.ReadFile(saved[0]); string(data) != "new text" {
		t.Errorf("saved copy: %q", data)
	}
	if data, _ := os.ReadFile(p); string(data) != pineBox {
		t.Error("mailbox changed")
	}
}

// Close marks the messages of the session old ("Status: O"), as c-client
// does, so Pine no longer shows them as new.
func TestCloseMarksOld(t *testing.T) {
	const text = "From alice@example.com Wed Dec  9 10:01:00 2026\n" +
		"From: Alice <alice@example.com>\n" +
		"Subject: one\n" +
		"Status: O\n\n" +
		"First.\n\n" +
		"From bob@example.com Wed Dec  9 10:02:00 2026\n" +
		"From: Bob <bob@example.com>\n" +
		"Subject: two\n\n" +
		"Second.\n"
	p, opt := setup(t, "box", text)
	b := open(t, p, opt)
	if n := len(scan(t, b)); n != 2 {
		t.Fatalf("got %d messages, want 2", n)
	}
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); string(data) != text {
		t.Fatal("Sync before Close marked messages old")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	seg := segments(string(data))
	if len(seg) != 2 {
		t.Fatalf("got %d messages in the file, want 2:\n%s", len(seg), data)
	}
	if seg[0] != segments(text)[0] {
		t.Errorf("the old message changed:\n%s", seg[0])
	}
	if !strings.Contains(seg[1], "Subject: two\nStatus: O\nX-Status: \n\nSecond.\n") {
		t.Errorf("not marked old:\n%s", seg[1])
	}
	for _, body := range []string{"\n\nFirst.\n", "\n\nSecond.\n"} {
		if !strings.Contains(string(data), body) {
			t.Errorf("body %q changed:\n%s", body, data)
		}
	}
	b2 := open(t, p, opt)
	defer b2.Close()
	for _, m := range scan(t, b2) {
		if m.Flags.Has(mail.FlagSeen) {
			t.Errorf("message %d became seen: old is not seen", m.UID)
		}
	}
}

// A file where every message is old stays as it is: no rewrite at Close.
func TestCloseAllOldKeepsFile(t *testing.T) {
	p, opt := setup(t, "box", pineBox)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(p, past, past); err != nil {
		t.Fatal(err)
	}
	b := open(t, p, opt)
	scan(t, b)
	// pineBox's "two" has no Status: mark it old first, then reset times.
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	once, _ := os.ReadFile(p)
	if err := os.Chtimes(p, past, past); err != nil {
		t.Fatal(err)
	}
	b = open(t, p, opt)
	scan(t, b)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(p)
	if string(again) != string(once) {
		t.Errorf("an all-old file changed at Close:\n%s", again)
	}
	if fi, err := os.Stat(p); err != nil || !fi.ModTime().Equal(past) {
		t.Errorf("mtime changed: %v, want %v", fi.ModTime(), past)
	}
}
