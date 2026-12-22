package eml

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

const (
	one = "From: Ann Example <ann@example.org>\r\nTo: bob@example.net\r\nSubject: first\r\nDate: Sun, 15 Nov 2026 10:11:12 -0800\r\nMessage-ID: <1@example.org>\r\n\r\nThe body of one, with a needle in it.\r\n"
	two = "From: Carl <carl@example.org>\nTo: ann@example.org\nSubject: second\nContent-Type: multipart/mixed; boundary=b\n\n--b\n\ntext\n--b\nContent-Disposition: attachment; filename=a.bin\n\nxx\n--b--\n"
)

func write(t *testing.T, dir, name, text string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func sums(t *testing.T, paths ...string) [][32]byte {
	t.Helper()
	var out [][32]byte
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sha256.Sum256(b))
	}
	return out
}

func TestFiles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, b := write(t, dir, "one.eml", one), write(t, dir, "two.eml", two)
	odd := write(t, dir, "notes.eml", "this is no mail message\n")
	gone := filepath.Join(dir, "gone.eml")
	s := Files([]string{a, b, odd, gone})
	before := sums(t, a, b, odd)
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	fs, err := s.Folders(ctx)
	if err != nil || len(fs) != 1 || fs[0].Name != Inbox || fs[0].Messages != 4 || fs[0].Unseen != 4 || fs[0].Role != mail.RoleInbox {
		t.Fatalf("folders: %+v %v", fs, err)
	}
	st, err := s.Open(ctx, "INBOX")
	if err != nil || !slices.Equal(st.UIDs, []mail.UID{1, 2, 3, 4}) || !st.ReadOnly {
		t.Fatalf("open: %+v %v", st, err)
	}
	if _, err := s.Open(ctx, "Sent"); !errors.Is(err, mail.ErrNoFolder) {
		t.Fatalf("another folder: %v", err)
	}
	envs, err := s.Envelopes(ctx, "INBOX", []mail.UID{1, 2, 3, 4, 9})
	if err != nil || len(envs) != 4 {
		t.Fatalf("envelopes: %d %v", len(envs), err)
	}
	if e := envs[0]; e.Subject != "first" || e.From[0].Email != "ann@example.org" || e.Date.Year() != 2026 || e.Size != int64(len(one)) || e.Attachment {
		t.Errorf("one: %+v", e)
	}
	if e := envs[1]; e.Subject != "second" || !e.Attachment || e.Date.IsZero() {
		t.Errorf("two (no Date header: the time of the file): %+v", e)
	}
	if e := envs[2]; e.Subject != "(notes.eml)" {
		t.Errorf("not a message: %+v", e)
	}
	if e := envs[3]; !strings.HasPrefix(e.Subject, "(cannot read gone.eml") {
		t.Errorf("a file that is gone: %+v", e)
	}
	m, err := s.Fetch(ctx, "INBOX", 1)
	if err != nil || string(m.Raw) != one || m.Envelope.Subject != "first" {
		t.Fatalf("fetch: %v %v", m, err)
	}
	if _, err := s.Fetch(ctx, "INBOX", 4); err == nil {
		t.Error("a file that is gone was fetched")
	}
	if _, err := s.Fetch(ctx, "INBOX", 5); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("no such message: %v", err)
	}
	// The file is read when its message is asked for: a change shows.
	write(t, dir, "one.eml", strings.Replace(one, "first", "changed", 1))
	if envs, _ := s.Envelopes(ctx, "INBOX", []mail.UID{1}); envs[0].Subject != "changed" {
		t.Errorf("after a change of the file: %+v", envs[0])
	}
	write(t, dir, "one.eml", one)

	for q, want := range map[mail.Query][]mail.UID{
		{Text: "NEEDLE"}:       {1},
		{From: "carl"}:         {2},
		{Subject: "second"}:    {2},
		{Text: "no such word"}: nil,
		{}:                     {1, 2, 3},
	} {
		if got, err := s.Search(ctx, "INBOX", q); err != nil || !slices.Equal(got, want) {
			t.Errorf("search %+v: %v %v, want %v", q, got, err, want)
		}
	}

	// A mark lasts for the session; a delete mark is refused.
	if err := s.SetFlags(ctx, "INBOX", []mail.UID{1}, []mail.Flag{mail.FlagSeen, mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFlags(ctx, "INBOX", []mail.UID{1}, []mail.Flag{mail.FlagFlagged}, false); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Open(ctx, "INBOX"); !st.Flags[1].Has(mail.FlagSeen) || st.Flags[1].Has(mail.FlagFlagged) || st.Flags[2].Has(mail.FlagSeen) {
		t.Errorf("flags: %v", st.Flags)
	}
	if f, _ := s.Status(ctx, "INBOX"); f.Unseen != 3 {
		t.Errorf("unseen: %d", f.Unseen)
	}
	for what, err := range map[string]error{
		"delete mark": s.SetFlags(ctx, "INBOX", []mail.UID{1}, []mail.Flag{mail.FlagDeleted}, true),
		"copy":        s.Copy(ctx, "INBOX", []mail.UID{1}, "X"),
		"move":        s.Move(ctx, "INBOX", []mail.UID{1}, "X"),
		"expunge":     s.Expunge(ctx, "INBOX", nil),
		"append":      s.Append(ctx, "INBOX", []byte(one), nil, time.Now()),
		"create":      s.CreateFolder(ctx, "X"),
		"delete":      s.DeleteFolder(ctx, "INBOX"),
		"rename":      s.RenameFolder(ctx, "INBOX", "X"),
	} {
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if st, _ := s.Open(ctx, "INBOX"); len(st.UIDs) != 4 || st.Flags[1].Has(mail.FlagDeleted) {
		t.Errorf("after the refused calls: %+v", st)
	}
	if got := sums(t, a, b, odd); !slices.Equal(got, before) {
		t.Fatal("a file changed")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 3 {
		t.Fatalf("the folder has %d files", len(ents))
	}
	if !s.ReadOnly() || s.Close() != nil {
		t.Error("read only, close")
	}
}

// A message in memory: an attached message.
func TestOf(t *testing.T) {
	ctx := context.Background()
	raw := []byte(one)
	s := Of(raw)
	st, err := s.Open(ctx, Inbox)
	if err != nil || len(st.UIDs) != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	envs, _ := s.Envelopes(ctx, Inbox, st.UIDs)
	m, err := s.Fetch(ctx, Inbox, 1)
	if err != nil || len(envs) != 1 || envs[0].Subject != "first" || string(m.Raw) != one || envs[0].Size != int64(len(one)) {
		t.Fatalf("%+v %v %v", envs, m, err)
	}
	if string(raw) != one {
		t.Fatal("the bytes changed")
	}
	// Nothing, and text that is no message.
	for _, r := range [][]byte{nil, []byte("\x00\xff no header"), []byte("\r\n\r\n")} {
		s := Of(r)
		if envs, err := s.Envelopes(ctx, Inbox, []mail.UID{1}); err != nil || len(envs) != 1 {
			t.Errorf("%q: %v %v", r, envs, err)
		}
		if m, err := s.Fetch(ctx, Inbox, 1); err != nil || m.Envelope == nil {
			t.Errorf("%q: %v %v", r, m, err)
		}
	}
	if st, _ := Of().Open(ctx, Inbox); len(st.UIDs) != 0 {
		t.Error("no messages")
	}
}

// A file that is too large is not read: only its first bytes, for the
// index. A header with no end is cut.
func TestLimits(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	big := filepath.Join(dir, "big.eml")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("Subject: big\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxFile + 1); err != nil { // a sparse file
		t.Skip(err)
	}
	f.Close()
	long := write(t, dir, "long.eml", "Subject: long\r\nX-Pad: "+strings.Repeat("x", 2*maxHead)+"\r\n\r\nbody\r\n")
	s := Files([]string{big, long})
	envs, err := s.Envelopes(ctx, Inbox, []mail.UID{1, 2})
	if err != nil || len(envs) != 2 || envs[0].Subject != "big" || envs[1].Subject != "long" {
		t.Fatalf("%+v %v", envs, err)
	}
	if _, err := s.Fetch(ctx, Inbox, 1); err == nil || !strings.Contains(err.Error(), "MB") {
		t.Fatalf("a file over the limit: %v", err)
	}
	if m, err := s.Fetch(ctx, Inbox, 2); err != nil || len(m.Raw) < 2*maxHead {
		t.Fatalf("a long header: %v", err)
	}
	if got, err := s.Search(ctx, Inbox, mail.Query{Subject: "long"}); err != nil || !slices.Equal(got, []mail.UID{2}) {
		t.Fatalf("search: %v %v", got, err)
	}
}

// TestFolderSize: the size is the sum of the files, and of an attached
// message its bytes. A file that is gone has none.
func TestFolderSize(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, b := write(t, dir, "one.eml", one), write(t, dir, "two.eml", two)
	s := Files([]string{a, b, filepath.Join(dir, "gone.eml")})
	var fs mail.FolderSizer = s
	if !fs.QuickSize() {
		t.Fatal("no quick sizes")
	}
	if n, err := fs.FolderSize(ctx, "INBOX"); err != nil || n != int64(len(one)+len(two)) {
		t.Fatalf("files: %d %v, want %d", n, err, len(one)+len(two))
	}
	if _, err := fs.FolderSize(ctx, "Other"); err == nil {
		t.Fatal("a folder that is not there has a size")
	}
	if n, err := Of([]byte(one)).FolderSize(ctx, "INBOX"); err != nil || n != int64(len(one)) {
		t.Fatalf("an attached message: %d %v, want %d", n, err, len(one))
	}
}
