package maildirfolder

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func raw(n int) []byte {
	return []byte(fmt.Sprintf("From: a@b.c\nSubject: msg %d\n\nbody %d\n", n, n))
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

func TestMaildirFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "box")
	if err := (format{}).Create(dir); err != nil {
		t.Fatal(err)
	}
	if !(format{}).Detect(dir, nil) || (format{}).Detect(dir, []byte("x")) {
		t.Fatal("detect")
	}
	mb := open(t, dir)
	date := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for i, fs := range []mail.Flags{
		mail.NewFlags(mail.FlagSeen),
		mail.NewFlags(mail.FlagFlagged),
		mail.NewFlags(mail.FlagSeen, mail.FlagAnswered, mail.FlagForwarded),
	} {
		if err := mb.Append(raw(i+1), fs, date.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	mb = open(t, dir)
	msgs := scan(t, mb)
	if len(msgs) != 3 {
		t.Fatalf("%d messages", len(msgs))
	}
	for i, m := range msgs {
		got, err := mb.Read(m.UID)
		if err != nil || string(got) != string(raw(i+1)) {
			t.Fatalf("msg %d: %q %v", i, got, err)
		}
	}
	if !msgs[0].Flags.Has(mail.FlagSeen) || !msgs[1].Flags.Has(mail.FlagFlagged) || !msgs[2].Flags.Has(mail.FlagForwarded) {
		t.Fatalf("flags %v %v %v", msgs[0].Flags, msgs[1].Flags, msgs[2].Flags)
	}

	if err := mb.SetFlags([]mail.UID{msgs[1].UID}, []mail.Flag{mail.FlagSeen}, true); err != nil {
		t.Fatal(err)
	}
	again := scan(t, open(t, dir))
	if !again[1].Flags.Has(mail.FlagSeen) || !again[1].Flags.Has(mail.FlagFlagged) {
		t.Fatalf("after SetFlags: %v", again[1].Flags)
	}

	if err := mb.Remove([]mail.UID{msgs[1].UID}); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "cur")); len(ents) != 2 {
		t.Fatalf("%d files left", len(ents))
	}

	// New mail in new/ moves to cur/ and shows.
	os.WriteFile(filepath.Join(dir, "new", "1700000000.x.host"), raw(9), 0o600)
	got := scan(t, mb)
	if len(got) != 3 || got[2].Flags.Has(mail.FlagSeen) {
		t.Fatalf("new mail: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "cur", "1700000000.x.host:2,")); err != nil {
		t.Fatal(err)
	}

	// Keyword letters of other programs stay.
	if n := "k:2,Sab"; info(n, mail.NewFlags(mail.FlagFlagged)) != ":2,Fab" {
		t.Fatal(info(n, mail.NewFlags(mail.FlagFlagged)))
	}

	if err := (format{}).Delete(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("folder stays")
	}
}
