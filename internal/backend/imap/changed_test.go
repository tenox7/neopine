package imap

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tenox7/neopine/third_party/go-imap"

	"github.com/tenox7/neopine/internal/mail"
)

// TestFolderChanged: another program deletes a folder and makes it again
// while NeoPine has it open. The old UIDs now name new messages: Expunge,
// Move and a \Deleted mark must refuse (mail.ErrFolderChanged) and leave
// the new messages alone. Open again makes them work.
func TestFolderChanged(t *testing.T) {
	ctx := context.Background()
	for _, caps := range []imap.CapSet{
		{imap.CapIMAP4rev1: {}},
		{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
	} {
		t.Run(fmt.Sprint(len(caps)), func(t *testing.T) {
			fs := fuzzServer{addr: memServer(t, caps), tls: "none", user: "bob", pass: "secret"}
			s, o := fs.store(t, ""), fs.store(t, "")
			add := func(st *Store, f string, n int) {
				for i := range n {
					raw := fmt.Sprintf("Subject: %s %d\r\nMessage-ID: <%s.%d@x>\r\n\r\nbody\r\n", f, i, f, i)
					if err := st.Append(ctx, f, []byte(raw), nil, time.Now()); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, f := range []string{"F", "Trash"} {
				if err := s.CreateFolder(ctx, f); err != nil {
					t.Fatal(err)
				}
			}
			add(s, "F", 3)
			st, err := s.Open(ctx, "F")
			if err != nil {
				t.Fatal(err)
			}
			old := st.UIDs
			if err := s.SetFlags(ctx, "F", old[:1], []mail.Flag{mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}

			// The other program.
			if err := o.DeleteFolder(ctx, "F"); err != nil {
				t.Fatal(err)
			}
			if err := o.CreateFolder(ctx, "F"); err != nil {
				t.Fatal(err)
			}
			add(o, "F", 3)
			if err := o.SetFlags(ctx, "F", old[:1], []mail.Flag{mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}

			for name, fn := range map[string]func() error{
				"expunge": func() error { return s.Expunge(ctx, "F", old[:1]) },
				"move":    func() error { return s.Move(ctx, "F", old, "Trash") },
				"delete":  func() error { return s.SetFlags(ctx, "F", old, []mail.Flag{mail.FlagDeleted}, true) },
			} {
				if err := fn(); !errors.Is(err, mail.ErrFolderChanged) {
					t.Errorf("%s with old UIDs: %v, want ErrFolderChanged", name, err)
				}
			}
			now, err := o.Open(ctx, "F")
			if err != nil {
				t.Fatal(err)
			}
			if len(now.UIDs) != 3 {
				t.Fatalf("the new folder has %d messages, want 3", len(now.UIDs))
			}
			for _, u := range now.UIDs[1:] {
				if now.Flags[u][mail.FlagDeleted] {
					t.Errorf("new message %d got \\Deleted", u)
				}
			}
			if tr, _ := o.Open(ctx, "Trash"); len(tr.UIDs) != 0 {
				t.Errorf("Trash has %d messages, want 0", len(tr.UIDs))
			}

			// Open again: the new UIDs work.
			if _, err := s.Open(ctx, "F"); err != nil {
				t.Fatal(err)
			}
			if err := s.Move(ctx, "F", now.UIDs[1:2], "Trash"); err != nil && !errors.Is(err, mail.ErrLeftDeleted) {
				t.Fatalf("move after open: %v", err)
			}
		})
	}
}

// TestWaitedMove: a move that waited (undo_seconds) names UIDs from before
// the last Open. The folder was made again meanwhile and NeoPine opened it
// again (a reload), so the store knows only the new UIDVALIDITY. The move
// gives the old one (mail.WithUIDValidity) and must refuse: the old UIDs
// name new messages.
func TestWaitedMove(t *testing.T) {
	ctx := context.Background()
	for _, caps := range []imap.CapSet{
		{imap.CapIMAP4rev1: {}},
		{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
	} {
		t.Run(fmt.Sprint(len(caps)), func(t *testing.T) {
			fs := fuzzServer{addr: memServer(t, caps), tls: "none", user: "bob", pass: "secret"}
			s, o := fs.store(t, ""), fs.store(t, "")
			add := func(st *Store, f string, n int) {
				for i := range n {
					raw := fmt.Sprintf("Subject: %s %d\r\nMessage-ID: <%s.%d@x>\r\n\r\nbody\r\n", f, i, f, i)
					if err := st.Append(ctx, f, []byte(raw), nil, time.Now()); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, f := range []string{"F", "Trash"} {
				if err := s.CreateFolder(ctx, f); err != nil {
					t.Fatal(err)
				}
			}
			add(s, "F", 3)
			old, err := s.Open(ctx, "F")
			if err != nil {
				t.Fatal(err)
			}
			// The user pressed D here. The move waits.
			if err := o.DeleteFolder(ctx, "F"); err != nil {
				t.Fatal(err)
			}
			if err := o.CreateFolder(ctx, "F"); err != nil {
				t.Fatal(err)
			}
			add(o, "F", 3)
			now, err := s.Open(ctx, "F") // the reload
			if err != nil {
				t.Fatal(err)
			}
			if now.UIDValidity == old.UIDValidity {
				t.Skip("the server kept UIDVALIDITY")
			}
			err = s.Move(mail.WithUIDValidity(ctx, old.UIDValidity), "F", old.UIDs, "Trash")
			if !errors.Is(err, mail.ErrFolderChanged) {
				t.Fatalf("waited move with old UIDs: %v, want ErrFolderChanged", err)
			}
			if st, _ := o.Open(ctx, "F"); len(st.UIDs) != 3 {
				t.Fatalf("the new folder has %d messages, want 3", len(st.UIDs))
			}
			if st, _ := o.Open(ctx, "Trash"); len(st.UIDs) != 0 {
				t.Fatalf("Trash has %d messages, want 0", len(st.UIDs))
			}
			// UIDs of the folder as it is now move.
			err = s.Move(mail.WithUIDValidity(ctx, now.UIDValidity), "F", now.UIDs[:1], "Trash")
			if err != nil && !errors.Is(err, mail.ErrLeftDeleted) {
				t.Fatalf("move with the UIDVALIDITY of now: %v", err)
			}
			if st, _ := o.Open(ctx, "Trash"); len(st.UIDs) != 1 {
				t.Fatalf("Trash has %d messages, want 1", len(st.UIDs))
			}
		})
	}
}
