package tenex

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// texts reads the messages of a mailbox as strings.
func texts(t *testing.T, b *Box) []string {
	t.Helper()
	var out []string
	for _, m := range scan(t, b) {
		raw, err := b.Read(m.UID)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(raw))
	}
	return out
}

// TestPendingRemovalAfterOtherRewrite: two programs on one file. A marks
// a message for removal (written at Sync); meanwhile B removes another
// one (a rewrite moves the records) and adds two of the same size and
// date. A's Sync must take its own message, no other. (It kept it, so a
// moved message stayed twice; then, matched by place, it took another.)
func TestPendingRemovalAfterOtherRewrite(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "box")
			if err := f.Create(path); err != nil {
				t.Fatal(err)
			}
			msg := func(i int) string { return fmt.Sprintf("Subject: same size %d\n\nbody %d\n", i, i) }
			a := open(t, f, path)
			for i := 1; i <= 4; i++ {
				if err := a.Append([]byte(msg(i)), nil, date0); err != nil {
					t.Fatal(err)
				}
			}
			am := scan(t, a)
			if err := a.Remove([]mail.UID{am[2].UID}); err != nil { // message 3, at Sync
				t.Fatal(err)
			}
			b := open(t, f, path)
			bm := scan(t, b)
			if err := b.Remove([]mail.UID{bm[0].UID}); err != nil { // message 1
				t.Fatal(err)
			}
			if err := b.Sync(); err != nil {
				t.Fatal(err)
			}
			for i := 5; i <= 6; i++ {
				if err := b.Append([]byte(msg(i)), nil, date0); err != nil {
					t.Fatal(err)
				}
			}
			b.Close()
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			got := texts(t, open(t, f, path))
			var want []string
			for _, i := range []int{2, 4, 5, 6} {
				want = append(want, stored(f, msg(i)))
			}
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("messages:\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// TestFlagsOfOtherProgramStay: B sets a flag in place (on a message in
// the middle) while A has the file open; A's flag change on the same
// message must keep it.
func TestFlagsOfOtherProgramStay(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			path, a := fill(t, f)
			am := scan(t, a)
			b := open(t, f, path)
			bm := scan(t, b)
			if err := b.SetFlags([]mail.UID{bm[1].UID}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}
			if err := b.Append([]byte(msgText(9)), nil, date0); err != nil {
				t.Fatal(err)
			}
			if err := a.SetFlags([]mail.UID{am[1].UID}, []mail.Flag{mail.FlagSeen}, true); err != nil {
				t.Fatal(err)
			}
			fl := scan(t, open(t, f, path))[1].Flags
			if !fl.Has(mail.FlagDeleted) || !fl.Has(mail.FlagSeen) {
				t.Fatalf("flags %v", fl)
			}
			// A message the other program took away is not found.
			if err := b.Remove([]mail.UID{bm[1].UID}); err != nil {
				t.Fatal(err)
			}
			if err := b.Sync(); err != nil {
				t.Fatal(err)
			}
			if err := a.SetFlags([]mail.UID{am[1].UID}, []mail.Flag{mail.FlagSeen}, true); !errors.Is(err, mail.ErrNotFound) {
				t.Fatalf("flags of a removed message: %v", err)
			}
		})
	}
}
