package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
)

// Tests of moves that wait (undo_seconds, moves.go). The test helper
// drops timers, so a test ends the wait itself (tick).

const undoOn = "undo_seconds = 60\n"

// tick ends the wait, as the timer does.
func (ta *testApp) tick() { ta.msg(moveTickMsg{seq: ta.a.moveSeq}) }

func (ta *testApp) shown() []mail.UID { return slices.Clone(ta.a.folder.order) }

func (ta *testApp) want(folder string, n int) {
	ta.t.Helper()
	if got := len(ta.uids(folder)); got != n {
		ta.t.Fatalf("%s has %d messages on the server, want %d (status %q)", folder, got, n, ta.a.status)
	}
}

func (ta *testApp) wantShown(n int) {
	ta.t.Helper()
	if got := ta.a.folder.Count(); got != n {
		ta.t.Fatalf("the index shows %d messages, want %d (status %q)", got, n, ta.a.status)
	}
}

// D hides the message at once; the server is told only when the wait ends.
func TestUndoWait(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	first := ta.cur()
	ta.key("d")
	ta.key("d")
	ta.wantShown(inbox - 2)
	if slices.Contains(ta.shown(), first) {
		t.Fatal("the deleted message still shows")
	}
	ta.want("INBOX", inbox) // nothing happened on the server
	ta.want("Trash", trash)
	if hint := ta.a.movesHint(); !strings.Contains(hint, "2 messages wait for Trash") || !strings.Contains(hint, "U undoes") {
		t.Fatalf("the waiting line is %q", hint)
	}
	// A timer of before the last D does nothing.
	ta.msg(moveTickMsg{seq: ta.a.moveSeq - 1})
	ta.want("INBOX", inbox)
	ta.tick()
	ta.want("INBOX", inbox-2)
	ta.want("Trash", trash+2)
	ta.wantShown(inbox - 2)
	if ta.a.movesHint() != "" || len(ta.a.moves) != 0 || ta.a.moving != 0 {
		t.Fatalf("moves left: %d waiting, %d running", len(ta.a.moves), ta.a.moving)
	}
	if !strings.Contains(ta.a.status, "2 messages moved to Trash") {
		t.Fatalf("status %q", ta.a.status)
	}
}

// U brings back the last D, then the one before; the server saw nothing.
func TestUndo(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("home")
	before := ta.shown()
	a, b, c := before[0], before[1], before[2]
	ta.key("d")
	ta.key("d")
	ta.key("d")
	ta.wantShown(inbox - 3)
	ta.key("u")
	if ta.cur() != c {
		t.Fatalf("after U the cursor is on %d, want the message that came back (%d)", ta.cur(), c)
	}
	ta.wantShown(inbox - 2)
	ta.key("u")
	ta.key("u")
	if ta.cur() != a {
		t.Fatalf("after 3 U the cursor is on %d, want %d", ta.cur(), a)
	}
	if got := ta.shown(); !slices.Equal(got, before) {
		t.Fatalf("after 3 U the index is %v, want %v", got, before)
	}
	_ = b
	if len(ta.a.moves) != 0 {
		t.Fatalf("%d moves still wait", len(ta.a.moves))
	}
	ta.tick()
	ta.want("INBOX", inbox)
	ta.want("Trash", trash)
	// One more U: nothing waits, so it is Pine's undelete (no change here).
	ta.key("u")
	ta.wantShown(inbox)
}

// Undo of one of two: the other one still moves.
func TestUndoOne(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("home")
	first, second := ta.shown()[0], ta.shown()[1]
	ta.key("d")
	ta.key("d")
	ta.key("u")
	if !strings.Contains(ta.a.status, "1 more waits") {
		t.Fatalf("status %q", ta.a.status)
	}
	ta.tick()
	ta.want("Trash", trash+1)
	got := ta.uids("INBOX")
	if len(got) != inbox-1 || slices.Contains(got, first) || !slices.Contains(got, second) {
		t.Fatalf("INBOX on the server: %v (deleted %d, undone %d)", got, first, second)
	}
}

// A reload (new mail, a check) while moves wait or run must not show the
// hidden messages again. This was the index that jumped under D D D.
func TestReloadKeepsHidden(t *testing.T) {
	for _, mode := range []string{undoOn, "undo_seconds = 0\n"} {
		t.Run(strings.TrimSpace(mode), func(t *testing.T) {
			ta := newTestApp(t, mode)
			a := ta.a
			inbox := len(ta.uids("INBOX"))
			ta.key("home")
			uid := ta.cur()
			old, err := ta.ac.Store.Open(context.Background(), "INBOX") // a reload that began before D
			if err != nil {
				t.Fatal(err)
			}
			seq := a.reloadSeq
			_, cmd := a.Update(tea.KeyPressMsg{Code: 'd', Text: "d"}) // D; its command does not run yet
			ta.wantShown(inbox - 1)
			a.Update(folderOpenedMsg{acct: ta.ac, name: "INBOX", state: old, reopen: true, seq: a.reloadSeq})
			ta.wantShown(inbox - 1)
			if slices.Contains(ta.shown(), uid) {
				t.Fatal("a reload showed the deleted message again")
			}
			ta.run(a.openCmd(ta.ac, "INBOX", true, false)) // ^R, a check, new mail
			ta.wantShown(inbox - 1)
			ta.run(cmd)
			if mode == undoOn {
				ta.tick()
			}
			ta.want("INBOX", inbox-1)
			ta.wantShown(inbox - 1)
			// The reload from before D ends only now: it still lists the
			// message, and must be dropped.
			a.Update(folderOpenedMsg{acct: ta.ac, name: "INBOX", state: old, reopen: true, seq: seq})
			ta.wantShown(inbox - 1)
			if a.folder.hidden[uid] {
				t.Fatal("the moved message is still in the hidden set")
			}
		})
	}
}

// A refresh of a folder that is not open any more must not open it again.
func TestStaleReloadOtherFolder(t *testing.T) {
	ta := newTestApp(t, "")
	old, err := ta.ac.Store.Open(context.Background(), "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	ta.open("Trash")
	ta.msg(folderOpenedMsg{acct: ta.ac, name: "INBOX", state: old, reopen: true, seq: ta.a.reloadSeq + 1})
	if ta.a.folder.name != "Trash" {
		t.Fatalf("a late refresh of INBOX opened it again: the open folder is %q", ta.a.folder.name)
	}
}

// Opening another folder sends the waiting moves first: Trash shows them.
func TestUndoLeaveFolder(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("d")
	ta.want("Trash", trash)
	ta.open("Trash")
	ta.wantShown(trash + 1)
	ta.want("INBOX", inbox-1)
	if len(ta.a.moves) != 0 || ta.a.moving != 0 {
		t.Fatalf("moves left: %d waiting, %d running", len(ta.a.moves), ta.a.moving)
	}
	// U in Trash has nothing to undo: it must not bring anything back.
	ta.key("u")
	ta.want("INBOX", inbox-1)
}

// Quit does the waiting moves, then quits.
func TestUndoQuit(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("d")
	ta.key("d")
	ta.key("q")
	if !ta.a.quitting {
		t.Fatalf("NeoPine did not quit (status %q)", ta.a.status)
	}
	ta.ac.Store.Connect(context.Background())
	ta.want("INBOX", inbox-2)
	ta.want("Trash", trash+2)
}

// X sends the waiting moves; it still asks only about marked mail.
func TestUndoExpunge(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("d")
	ta.key("x")
	if ta.a.prompt != nil {
		t.Fatal("X asked, but no message is marked deleted")
	}
	ta.want("INBOX", inbox-1)
	ta.want("Trash", trash+1)
}

// The move fails when the wait ends: the messages show again, with an
// error, and nothing changed on the server.
func TestUndoMoveFails(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox := len(ta.uids("INBOX"))
	ta.key("home")
	uid := ta.cur()
	ta.key("d")
	ta.wantShown(inbox - 1)
	if err := ta.ac.Store.DeleteFolder(context.Background(), "Trash"); err != nil {
		t.Fatal(err)
	}
	ta.tick()
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "nothing deleted") {
		t.Fatalf("status %q (error %v)", ta.a.status, ta.a.statusErr)
	}
	ta.wantShown(inbox)
	if !slices.Contains(ta.shown(), uid) {
		t.Fatal("the message did not come back")
	}
	ta.want("INBOX", inbox)
}

// In the viewer D goes to the next message and U shows the deleted one
// again.
func TestUndoViewer(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox := len(ta.uids("INBOX"))
	ta.key("home")
	first, second := ta.shown()[0], ta.shown()[1]
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok || v.uid != first {
		t.Fatalf("the viewer did not open the first message: %T", ta.a.top())
	}
	ta.key("d")
	v, ok = ta.a.top().(*ViewerScreen)
	if !ok || v.uid != second {
		t.Fatalf("after D the viewer shows %T, want the next message", ta.a.top())
	}
	ta.key("u")
	v, ok = ta.a.top().(*ViewerScreen)
	if !ok || v.uid != first {
		t.Fatalf("after U the viewer does not show the message that came back")
	}
	ta.wantShown(inbox)
	ta.tick()
	ta.want("INBOX", inbox)
}

// U on a message marked deleted unmarks it, as in Pine, also when moves
// wait.
func TestUndoKeepsUndelete(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox := len(ta.uids("INBOX"))
	ta.key("home")
	ta.key("d") // waits
	marked := ta.cur()
	ta.a.folder.SetFlag(marked, mail.FlagDeleted, true)
	ta.key("u")
	if ta.a.folder.Flags(marked).Has(mail.FlagDeleted) {
		t.Fatal("U did not unmark the message under the cursor")
	}
	ta.wantShown(inbox - 1) // the waiting D was not undone
	if len(ta.a.moves) != 1 {
		t.Fatalf("%d moves wait, want 1", len(ta.a.moves))
	}
}

// M (move to a folder) waits and is undone the same way; a new folder is
// made only when the move runs.
func TestUndoSave(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox := len(ta.uids("INBOX"))
	ta.key("home")
	uid := ta.cur()
	ta.key("m")
	ta.typeText("Kept")
	ta.wantShown(inbox - 1)
	if _, err := ta.ac.Store.Open(context.Background(), "Kept"); err == nil {
		t.Fatal("the new folder was made before the move ran")
	}
	if hint := ta.a.movesHint(); !strings.Contains(hint, `"Kept"`) || !strings.Contains(hint, "last M") {
		t.Fatalf("the waiting line is %q", hint)
	}
	ta.key("u")
	ta.wantShown(inbox)
	if ta.cur() != uid {
		t.Fatal("U did not bring the saved message back")
	}
	ta.key("m")
	ta.typeText("Kept")
	ta.tick()
	ta.want("INBOX", inbox-1)
	ta.want("Kept", 1)
}

// The folder was made again on the server (a new UIDVALIDITY): the UIDs
// of the waiting moves name other messages, so the moves are dropped.
func TestUndoFolderChanged(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("d")
	st, err := ta.ac.Store.Open(context.Background(), "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	changed := *st
	changed.UIDValidity = st.UIDValidity + 1
	ta.msg(folderOpenedMsg{acct: ta.ac, name: "INBOX", state: &changed, reopen: true, seq: ta.a.reloadSeq + 1})
	if len(ta.a.moves) != 0 {
		t.Fatal("the move still waits")
	}
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "not moved") {
		t.Fatalf("status %q", ta.a.status)
	}
	ta.tick()
	ta.want("INBOX", inbox)
	ta.want("Trash", trash)
	ta.wantShown(inbox)
}

// NeoPine ended without Q while moves waited: FinishMoves does them.
func TestFinishMoves(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("d")
	out := ta.a.FinishMoves(5 * time.Second)
	if len(out) != 1 || !strings.Contains(out[0], "1 message moved to Trash") {
		t.Fatalf("FinishMoves said %q", out)
	}
	ta.ac.Store.Connect(context.Background())
	ta.want("INBOX", inbox-1)
	ta.want("Trash", trash+1)
	if out := ta.a.FinishMoves(time.Second); out != nil {
		t.Fatalf("a second FinishMoves said %q", out)
	}
}

// Marked messages: one D hides them all, one U brings them all back.
func TestUndoMarked(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox := len(ta.uids("INBOX"))
	ta.key("home")
	ta.key(":")
	ta.key(":")
	ta.key(":")
	ta.key("d")
	ta.wantShown(inbox - 3)
	ta.key("u")
	ta.wantShown(inbox)
	ta.want("INBOX", inbox)
}

// With undo off D tells the server at once and U is Pine's undelete.
func TestUndoOff(t *testing.T) {
	ta := newTestApp(t, "undo_seconds = 0\n")
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	ta.key("d")
	ta.want("INBOX", inbox-1)
	ta.want("Trash", trash+1)
	if ta.a.movesHint() != "" {
		t.Fatalf("a waiting line shows with undo off: %q", ta.a.movesHint())
	}
	ta.key("u")
	ta.want("INBOX", inbox-1)
}

// A search (;) marks only messages the index shows, not ones whose move
// waits: D on the marks must act on what the user sees.
func TestSearchSkipsHidden(t *testing.T) {
	ta := newTestApp(t, undoOn)
	ta.key("home")
	hidden := ta.cur()
	ta.key("d")
	other := ta.cur()
	ta.msg(searchDoneMsg{word: "x", uids: []mail.UID{hidden, other}})
	f := ta.a.folder
	if f.marked[hidden] || !f.marked[other] || len(f.marked) != 1 {
		t.Fatalf("marked %v, want only %d", f.marked, other)
	}
	if !strings.Contains(ta.a.status, "1 message marked") {
		t.Fatalf("status %q", ta.a.status)
	}
}

// A D made while quit still moves the mail of before goes to the server
// too, before NeoPine ends.
func TestUndoDuringQuit(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	a := ta.a
	ta.key("d")
	_, quit := a.Update(tea.KeyPressMsg{Code: 'q', Text: "q"}) // the moves start; they do not run yet
	if a.moving != 1 || a.quitting {
		t.Fatalf("after Q: %d moves run, quitting %v", a.moving, a.quitting)
	}
	a.Update(tea.KeyPressMsg{Code: 'd', Text: "d"}) // the user is fast
	if len(a.moves) != 1 {
		t.Fatalf("%d moves wait, want 1", len(a.moves))
	}
	ta.run(quit)
	if !a.quitting {
		t.Fatalf("NeoPine did not quit (status %q, prompt %v)", a.status, a.prompt != nil)
	}
	if len(a.moves) != 0 || a.moving != 0 {
		t.Fatalf("at quit %d moves wait and %d run", len(a.moves), a.moving)
	}
	ta.ac.Store.Connect(context.Background())
	ta.want("INBOX", inbox-2)
	ta.want("Trash", trash+2)
}
