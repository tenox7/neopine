package imap

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	imap "github.com/tenox7/neopine/third_party/go-imap"

	"github.com/tenox7/neopine/internal/mail"
)

// TestJunkKeyword: a spam report is the keyword $Junk and a move to the
// Junk folder (ui/spam.go). The keyword must be on the message when it
// is there, with MOVE and with COPY; "not spam" takes it away and sets
// $NotJunk. A server with no MOVE and no UIDPLUS leaves the original
// marked deleted (mail.ErrLeftDeleted): the copy still has the keyword.
func TestJunkKeyword(t *testing.T) {
	ctx := context.Background()
	for _, caps := range []imap.CapSet{
		{imap.CapIMAP4rev1: {}},
		{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
	} {
		t.Run(fmt.Sprint(len(caps)), func(t *testing.T) {
			fs := fuzzServer{addr: memServer(t, caps), tls: "none", user: "bob", pass: "secret"}
			s := fs.store(t, "")
			if err := s.CreateFolder(ctx, "Junk"); err != nil {
				t.Fatal(err)
			}
			for i := range 3 {
				raw := fmt.Sprintf("Subject: m%d\r\nMessage-ID: <m%d@x>\r\n\r\nbody\r\n", i, i)
				if err := s.Append(ctx, "INBOX", []byte(raw), nil, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			flagsOf := func(folder string) map[string]mail.Flags {
				t.Helper()
				st, err := s.Open(ctx, folder)
				if err != nil {
					t.Fatal(err)
				}
				envs, err := s.Envelopes(ctx, folder, st.UIDs)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]mail.Flags{}
				for _, e := range envs {
					out[e.Subject] = e.Flags
				}
				return out
			}
			inbox, err := s.Open(ctx, "INBOX")
			if err != nil || len(inbox.UIDs) != 3 {
				t.Fatalf("INBOX: %v %v", inbox, err)
			}
			spam := inbox.UIDs[1:2]
			if err := s.SetFlags(ctx, "INBOX", spam, []mail.Flag{mail.FlagJunk}, true); err != nil {
				t.Fatalf("the server refused $Junk: %v", err)
			}
			if err := s.SetFlags(ctx, "INBOX", spam, []mail.Flag{mail.FlagNotJunk}, false); err != nil {
				t.Fatal(err)
			}
			err = s.Move(ctx, "INBOX", spam, "Junk")
			left := errors.Is(err, mail.ErrLeftDeleted)
			if err != nil && !left || left != (len(caps) == 1) {
				t.Fatalf("move: %v", err)
			}
			junk := flagsOf("Junk")
			if fl, ok := junk["m1"]; len(junk) != 1 || !ok || !fl.Has(mail.FlagJunk) || fl.Has(mail.FlagNotJunk) || fl.Has(mail.FlagDeleted) {
				t.Fatalf("Junk after the report: %v", junk)
			}
			in := flagsOf("INBOX")
			if in["m0"].Has(mail.FlagJunk) || in["m2"].Has(mail.FlagJunk) {
				t.Fatalf("INBOX after the report: %v", in)
			}
			if fl, there := in["m1"]; there != left || left && !fl.Has(mail.FlagDeleted) {
				t.Fatalf("the original after the report (left %v): %v", left, in)
			}

			// Not spam: back to INBOX.
			st, err := s.Open(ctx, "Junk")
			if err != nil || len(st.UIDs) != 1 {
				t.Fatalf("Junk: %v %v", st, err)
			}
			if err := s.SetFlags(ctx, "Junk", st.UIDs, []mail.Flag{mail.FlagNotJunk}, true); err != nil {
				t.Fatal(err)
			}
			if err := s.SetFlags(ctx, "Junk", st.UIDs, []mail.Flag{mail.FlagJunk, mail.FlagPhishing}, false); err != nil {
				t.Fatal(err)
			}
			if err := s.Move(ctx, "Junk", st.UIDs, "INBOX"); err != nil && !errors.Is(err, mail.ErrLeftDeleted) {
				t.Fatal(err)
			}
			if left {
				return // two messages m1 in INBOX: the first part said what matters
			}
			in = flagsOf("INBOX")
			if fl := in["m1"]; len(in) != 3 || !fl.Has(mail.FlagNotJunk) || fl.Has(mail.FlagJunk) || fl.Has(mail.FlagDeleted) {
				t.Fatalf("INBOX after not spam: %v", in)
			}
			if rest := flagsOf("Junk"); len(rest) != 0 {
				t.Fatalf("Junk after not spam: %v", rest)
			}
		})
	}
}
