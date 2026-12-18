package ui

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/tenox7/neopine/internal/mail"
)

// TestLiveUndo runs the moves that wait (undo_seconds, moves.go) of the
// real App against a real IMAP server (make itest runs it on every
// mailtest server). Setup and variables as TestLiveDelete. The test ends
// the wait itself (tick): the helper has no timers.
func TestLiveUndo(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	keyring.MockInit()
	lv := &live{t: t, addr: addr, tls: os.Getenv("NEOPINE_TEST_IMAP_TLS"),
		user: os.Getenv("NEOPINE_TEST_USER"), pass: os.Getenv("NEOPINE_TEST_PASS")}
	if lv.tls == "" {
		lv.tls = "tls"
	}
	lv.other = lv.store("other")
	ctx := context.Background()

	t.Run("D waits, U undoes, the rest moves", func(t *testing.T) {
		f := lv.folders(t, 4, 0)
		ta := lv.app(t, undoOn, f)
		ta.key("home")
		first, second := ta.shown()[0], ta.shown()[1]
		ta.key("d")
		ta.key("d")
		ta.wantShown(2)
		lv.want(t, f.src, 4, 0) // the server knows nothing yet
		lv.want(t, f.trash, 0, 0)
		ta.run(ta.a.openCmd(ta.ac, f.src, true, false)) // a check for new mail
		ta.wantShown(2)
		ta.key("u")
		ta.wantShown(3)
		if ta.cur() != second {
			t.Fatalf("U put the cursor on %d, want %d", ta.cur(), second)
		}
		lv.want(t, f.src, 4, 0)
		ta.tick()
		lv.want(t, f.trash, 1, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 4, 1) // no MOVE, no UIDPLUS: copied, the original marked
			return
		}
		lv.want(t, f.src, 3, 0)
		got := lv.uids(f.src)
		if slices.Contains(got, first) || !slices.Contains(got, second) {
			t.Fatalf("the folder has %v: %d must be gone, %d must be there", got, first, second)
		}
		ta.wantShown(3)
	})

	t.Run("ten D are one move", func(t *testing.T) {
		f := lv.folders(t, 10, 0)
		ta := lv.app(t, undoOn, f)
		ta.key("home")
		for range 10 {
			ta.key("d")
		}
		ta.wantShown(0)
		lv.want(t, f.src, 10, 0)
		ta.tick()
		lv.want(t, f.trash, 10, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 10, 10)
			return
		}
		lv.want(t, f.src, 0, 0)
		ta.wantStatus("10 messages moved to Trash")
	})

	t.Run("another program removed a waiting message", func(t *testing.T) {
		f := lv.folders(t, 3, 0)
		ta := lv.app(t, undoOn, f)
		ta.key("home")
		uid := ta.cur()
		ta.key("d")
		ta.key("d")
		// The other program removes the first of the two for good.
		if err := lv.other.SetFlags(ctx, f.src, []mail.UID{uid}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
			t.Fatal(err)
		}
		if err := lv.other.Expunge(ctx, f.src, []mail.UID{uid}); errors.Is(err, mail.ErrExpungeAll) {
			err = lv.other.Expunge(ctx, f.src, nil)
			if err != nil {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		lv.want(t, f.src, 2, 0)
		ta.tick()
		t.Logf("status: %s", ta.a.status)
		if ta.leftDeleted() {
			lv.want(t, f.src, 2, 1)
			lv.want(t, f.trash, 1, 0)
			return
		}
		// The other waiting message moved; nothing else changed.
		lv.want(t, f.src, 1, 0)
		lv.want(t, f.trash, 1, 0)
		ta.wantShown(1)
	})

	t.Run("folder made again, NeoPine saw it", func(t *testing.T) {
		f := lv.folders(t, 3, 0)
		ta := lv.app(t, undoOn, f)
		was := ta.a.folder.state.UIDValidity
		ta.key("d")
		ta.key("d")
		lv.remake(t, f.src, 3)
		ta.run(ta.a.openCmd(ta.ac, f.src, true, false)) // the reload sees the new folder
		if ta.a.folder.state.UIDValidity == was {
			t.Skip("the server kept UIDVALIDITY: it gives the new folder the old identity")
		}
		ta.wantStatus("not moved")
		ta.tick()
		lv.want(t, f.src, 3, 0) // the new messages are all there
		lv.want(t, f.trash, 0, 0)
		ta.wantShown(3)
	})

	t.Run("folder made again, NeoPine did not see it", func(t *testing.T) {
		f := lv.folders(t, 3, 0)
		ta := lv.app(t, undoOn, f)
		was := ta.a.folder.state.UIDValidity
		ta.key("d")
		ta.key("d")
		lv.remake(t, f.src, 3)
		if st, err := lv.other.Open(ctx, f.src); err != nil || st.UIDValidity == was {
			t.Skipf("the server kept UIDVALIDITY (%v)", err)
		}
		ta.tick() // the move runs with the old UIDs
		t.Logf("status: %s", ta.a.status)
		lv.want(t, f.src, 3, 0)
		lv.want(t, f.trash, 0, 0)
		if !ta.a.statusErr {
			t.Fatalf("no error after a move into a folder that was made again: %q", ta.a.status)
		}
	})

	t.Run("opening Trash moves first", func(t *testing.T) {
		f := lv.folders(t, 2, 1)
		ta := lv.app(t, undoOn, f)
		ta.key("d")
		lv.want(t, f.trash, 1, 0)
		ta.open(f.trash)
		lv.want(t, f.trash, 2, 0)
		if ta.a.status != "" && ta.leftDeleted() {
			return
		}
		ta.wantShown(2)
	})

	t.Run("quit moves", func(t *testing.T) {
		f := lv.folders(t, 3, 0)
		ta := lv.app(t, undoOn, f)
		ta.key("d")
		ta.key("d")
		ta.key("q")
		if !ta.a.quitting {
			t.Fatalf("NeoPine did not quit: %q", ta.a.status)
		}
		lv.want(t, f.trash, 2, 0)
	})

	t.Run("V waits and makes its folder late", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		kept := f.src + "-kept"
		t.Cleanup(func() { lv.other.DeleteFolder(context.Background(), kept) })
		ta := lv.app(t, undoOn, f)
		ta.key("v")
		ta.typeText(kept)
		ta.wantShown(1)
		if lv.exists(t, kept) {
			t.Fatal("the folder was made before the move ran")
		}
		ta.key("u")
		ta.wantShown(2)
		ta.key("v")
		ta.typeText(kept)
		ta.tick()
		lv.want(t, kept, 1, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 2, 1)
			return
		}
		lv.want(t, f.src, 1, 0)
	})

	t.Run("offline: D does not wait", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, undoOn, f)
		ta.ac.Offline = true // as after a lost connection
		ta.key("d")
		// The move went at once: no wait hides an error.
		if len(ta.a.waiting()) != 0 {
			t.Fatal("a move waits while the account is offline")
		}
		lv.want(t, f.trash, 1, 0)
	})
}

// remake deletes a folder and makes it again with n messages, as another
// program would.
func (lv *live) remake(t *testing.T, folder string, n int) {
	t.Helper()
	ctx := context.Background()
	if err := lv.other.DeleteFolder(ctx, folder); err != nil {
		t.Skipf("the server does not delete a folder that is open elsewhere: %v", err)
	}
	if err := lv.other.CreateFolder(ctx, folder); err != nil {
		t.Fatal(err)
	}
	lv.fill(t, folder, n)
}
