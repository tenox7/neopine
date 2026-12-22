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

// TestFolderSize: the size of a folder, from a server with STATUS=SIZE
// (one answer) and from one without (the sizes of all messages). The
// two ways must give the same number, also for the folder that is
// selected and for an empty one, and the open folder must still work
// after another folder was counted.
func TestFolderSize(t *testing.T) {
	ctx := context.Background()
	want := int64(len(plainMsg) + len(attachMsg))
	for name, c := range map[string]struct {
		caps  imap.CapSet
		quick bool
	}{
		"status":  {imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapStatusSize: {}}, true},
		"fetch":   {rev1Caps, false},
		"rev2":    {rev2Caps, true}, // IMAP4rev2 has the size in STATUS
		"move":    {imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}}, false},
		"neither": {imap.CapSet{imap.CapIMAP4rev1: {}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := startServer(t, c.caps)
			if s.QuickSize() {
				t.Fatal("QuickSize before the connect")
			}
			size := func(folder string) int64 {
				t.Helper()
				n, err := s.FolderSize(ctx, folder)
				if err != nil {
					t.Fatalf("FolderSize(%q): %v", folder, err)
				}
				return n
			}
			if got := size("INBOX"); got != want {
				t.Fatalf("INBOX: %d bytes, want %d", got, want)
			}
			if s.QuickSize() != c.quick {
				t.Fatalf("QuickSize %v, want %v", s.QuickSize(), c.quick)
			}
			if got := size("Archive"); got != 0 {
				t.Fatalf("an empty folder: %d bytes", got)
			}
			// The folder the store has open.
			st, err := s.Open(ctx, "INBOX")
			if err != nil || len(st.UIDs) != 2 {
				t.Fatalf("open: %v %v", st, err)
			}
			if got := size("INBOX"); got != want {
				t.Fatalf("INBOX while it is open: %d bytes, want %d", got, want)
			}
			// Another folder is counted: the open one still answers.
			if got := size("Archive"); got != 0 {
				t.Fatalf("Archive: %d", got)
			}
			envs, err := s.Envelopes(ctx, "INBOX", st.UIDs)
			if err != nil || len(envs) != 2 {
				t.Fatalf("envelopes after a count of another folder: %d %v", len(envs), err)
			}
			if envs[0].Size+envs[1].Size != want {
				t.Fatalf("the sizes of the messages are %d, the folder said %d", envs[0].Size+envs[1].Size, want)
			}
			// New mail counts.
			more := "Subject: more\r\n\r\n" + fmt.Sprint(time.Now().UnixNano()) + "\r\n"
			if err := s.Append(ctx, "INBOX", []byte(more), nil, time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := size("INBOX"); got != want+int64(len(more)) {
				t.Fatalf("after new mail: %d bytes, want %d", got, want+int64(len(more)))
			}
			if _, err := s.FolderSize(ctx, "NoSuchFolder"); err == nil {
				t.Fatal("a folder that is not there has a size")
			}
			// Nothing was changed: no flag, no message.
			st, err = s.Open(ctx, "INBOX")
			if err != nil || len(st.UIDs) != 3 {
				t.Fatalf("open after the counts: %v %v", st, err)
			}
			for _, u := range st.UIDs {
				if st.Flags[u].Has(mail.FlagSeen) || st.Flags[u].Has(mail.FlagDeleted) {
					t.Fatalf("message %d got a flag from the count: %v", u, st.Flags[u])
				}
			}
		})
	}
}

// TestFolderSizeCancel: a count that is stopped ends at once, and the
// store works again after it.
func TestFolderSizeCancel(t *testing.T) {
	s := startServer(t, rev1Caps)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.FolderSize(ctx, "INBOX"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped count: %v", err)
	}
	if n, err := s.FolderSize(context.Background(), "INBOX"); err != nil || n == 0 {
		t.Fatalf("after a stopped count: %d %v", n, err)
	}
}
