package mbx

import (
	"errors"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// TestTwoPrograms: two programs on one MBX file. B removes a message
// and sets a flag (in place), then adds one at the end. A, with the old
// view, must not write its old flags over B's: the removed message must
// stay removed (it came back, so a moved message was there twice), and
// B's flag must stay.
func TestTwoPrograms(t *testing.T) {
	path, a := fill(t)
	if err := a.Append([]byte(msgText(4)), nil, date0); err != nil {
		t.Fatal(err)
	}
	am := scan(t, a) // 1 2 3 4: the changes are in the middle
	b := open(t, path)
	bm := scan(t, b)
	if err := b.Remove([]mail.UID{bm[1].UID}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetFlags([]mail.UID{bm[2].UID}, []mail.Flag{mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Append([]byte(msgText(9)), nil, date0); err != nil {
		t.Fatal(err)
	}
	if err := a.SetFlags([]mail.UID{am[1].UID}, []mail.Flag{mail.FlagSeen}, true); !errors.Is(err, mail.ErrNotFound) {
		t.Fatalf("flags of a removed message: %v", err)
	}
	if err := a.Remove([]mail.UID{am[1].UID}); !errors.Is(err, mail.ErrNotFound) {
		t.Fatalf("remove of a removed message: %v", err)
	}
	if err := a.SetFlags([]mail.UID{am[2].UID}, []mail.Flag{mail.FlagSeen}, true); err != nil {
		t.Fatal(err)
	}
	got := scan(t, open(t, path))
	if len(got) != 4 {
		t.Fatalf("%d messages, want 4", len(got))
	}
	if fl := got[1].Flags; !fl.Has(mail.FlagSeen) || !fl.Has(mail.FlagFlagged) {
		t.Fatalf("flags %v", fl)
	}
}
