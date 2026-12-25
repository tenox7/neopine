package ui

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// Tests of undo send (undo_send_seconds, outbox.go). The test helper
// drops timers, so a test ends the wait itself (sendTick).

const sendWaitOn = "undo_send_seconds = 10\n"

// sendApp is a test App whose account sends into a recSender.
func sendApp(t *testing.T, general string) (*testApp, *recSender) {
	t.Helper()
	ta := newTestApp(t, general)
	rec := &recSender{}
	ta.ac.Sender = rec
	return ta, rec
}

// writeMail opens the composer and writes a message, ready for ^X.
func (ta *testApp) writeMail(to, subject, text string) *ComposeScreen {
	ta.t.Helper()
	s := ta.compose()
	for _, f := range s.fields {
		switch f.name {
		case "To":
			f.edit.Set(to)
		case "Subject":
			f.edit.Set(subject)
		}
	}
	ta.write(text)
	return s
}

// sendMail is ^X, then y.
func (ta *testApp) sendMail() {
	ta.t.Helper()
	ta.key("ctrl+x")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, "Send") {
		ta.t.Fatalf("no send question: %+v, status %q", ta.a.prompt, ta.a.status)
	}
	ta.key("y")
}

// sendTick ends the wait of the newest waiting message.
func (ta *testApp) sendTick() {
	ta.t.Helper()
	w := ta.a.sendsWaiting()
	if len(w) == 0 {
		ta.t.Fatal("no message waits to be sent")
	}
	ta.msg(sendTickMsg{w[len(w)-1]})
}

func (ta *testApp) onStack(s Screen) bool { return slices.Contains(ta.a.stack, s) }

func (r *recSender) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// ^X closes the composer at once; the server gets the message when the
// wait ends. U before that opens the composer again as it was.
func TestUndoSend(t *testing.T) {
	ta, rec := sendApp(t, sendWaitOn)
	sent := len(ta.uids("Sent"))
	s := ta.writeMail("Friend <friend@neopine.example>", "Lunch", "Lunch at noon?")
	ta.sendMail()
	if ta.onStack(s) || rec.count() != 0 {
		t.Fatalf("composer on the screen %v, sent %d: want gone, 0", ta.onStack(s), rec.count())
	}
	if _, ok := ta.a.top().(*IndexScreen); !ok {
		t.Fatalf("top screen %T, want the index", ta.a.top())
	}
	if hint := ta.a.sendsHint(); !strings.Contains(hint, "Sending to Friend in 10 s") || !strings.Contains(hint, "U takes it back") {
		t.Fatalf("the waiting line is %q", hint)
	}
	if _, line, _ := ta.a.statusLine(); !strings.Contains(line, "U takes it back") {
		t.Fatalf("the status line is %q", line)
	}
	// Its copy stays while it waits, but C does not offer it.
	if len(interrupted()) != 1 {
		t.Fatalf("local copies: %q", interrupted())
	}

	ta.key("u")
	if ta.a.top() != s || len(ta.a.outbox) != 0 || rec.count() != 0 {
		t.Fatalf("after U: top %T, outbox %d, sent %d", ta.a.top(), len(ta.a.outbox), rec.count())
	}
	if !strings.Contains(s.body.Value(), "Lunch at noon?") || !strings.Contains(ta.a.status, "Not sent") {
		t.Fatalf("text %q, status %q", s.body.Value(), ta.a.status)
	}
	ta.want("Sent", sent)

	ta.write(" Or one?")
	ta.sendMail()
	ta.sendTick()
	if rec.count() != 1 || !strings.Contains(string(rec.raw), "Lunch at noon? Or one?") {
		t.Fatalf("sent %d: %q", rec.count(), rec.raw)
	}
	ta.want("Sent", sent+1)
	if len(interrupted()) != 0 || len(ta.a.outbox) != 0 || ta.a.sendsHint() != "" {
		t.Fatalf("after the send: copies %q, outbox %d, line %q", interrupted(), len(ta.a.outbox), ta.a.sendsHint())
	}
	ta.wantStatus("Message sent")
	// A late timer of the message does nothing.
	ta.msg(sendTickMsg{&outgoing{s: s}})
	if rec.count() != 1 {
		t.Fatalf("sent %d times", rec.count())
	}
}

// With undo_send_seconds = 0 the composer waits for the server, as
// before.
func TestUndoSendOff(t *testing.T) {
	ta, rec := sendApp(t, "")
	s := ta.writeMail("friend@neopine.example", "Now", "At once.")
	ta.sendMail()
	if rec.count() != 1 || ta.onStack(s) || len(ta.a.outbox) != 0 {
		t.Fatalf("sent %d, composer %v, outbox %d", rec.count(), ta.onStack(s), len(ta.a.outbox))
	}
	ta.key("u") // nothing to take back: U of the index
	if rec.count() != 1 || ta.onStack(s) {
		t.Fatal("U took a sent message back")
	}
}

// Quit sends what waits, then quits.
func TestUndoSendQuit(t *testing.T) {
	ta, rec := sendApp(t, sendWaitOn)
	ta.writeMail("friend@neopine.example", "Before quit", "Bye.")
	ta.sendMail()
	ta.key("q")
	if rec.count() != 1 || !ta.a.quitting {
		t.Fatalf("sent %d, quitting %v (status %q)", rec.count(), ta.a.quitting, ta.a.status)
	}
	if len(interrupted()) != 0 {
		t.Fatalf("copies after the send: %q", interrupted())
	}
}

// A send that fails opens the composer again; the copy stays. At quit
// it stops the quit.
func TestUndoSendFails(t *testing.T) {
	ta, rec := sendApp(t, sendWaitOn)
	rec.err = errors.New("550 no relay")
	s := ta.writeMail("friend@neopine.example", "Fails", "Will it go?")
	ta.sendMail()
	ta.sendTick()
	if ta.a.top() != s || !ta.a.statusErr || !strings.Contains(ta.a.status, "550 no relay") || !strings.Contains(ta.a.status, "open again") {
		t.Fatalf("top %T, status %q", ta.a.top(), ta.a.status)
	}
	if len(interrupted()) != 1 {
		t.Fatalf("copies: %q", interrupted())
	}

	ta.sendMail()
	ta.key("<") // to the index under it: < in the text is a letter
	if ta.a.top() == s {
		ta.a.Pop()
	}
	if ta.onStack(s) {
		t.Fatal("the composer did not leave")
	}
	ta.key("q")
	if ta.a.quitting || ta.a.top() != s || !strings.Contains(ta.a.status, "did not quit") {
		t.Fatalf("quitting %v, top %T, status %q", ta.a.quitting, ta.a.top(), ta.a.status)
	}
	rec.err = nil
	ta.sendMail()
	ta.key("q")
	if rec.count() != 1 || !ta.a.quitting {
		t.Fatalf("sent %d, quitting %v (status %q)", rec.count(), ta.a.quitting, ta.a.status)
	}
}

// U undoes the newest thing that waits: a D after the send first.
func TestUndoSendAndMove(t *testing.T) {
	ta, rec := sendApp(t, sendWaitOn+undoOn)
	inbox := len(ta.uids("INBOX"))
	s := ta.writeMail("friend@neopine.example", "Both", "Text.")
	ta.sendMail()
	ta.key("d")
	ta.wantShown(inbox - 1)
	if hint := ta.a.sendsHint(); hint != "" {
		t.Fatalf("the send's line shows over the newer D: %q", hint)
	}
	ta.key("u")
	ta.wantShown(inbox)
	if ta.onStack(s) {
		t.Fatal("U took the message back before the D")
	}
	ta.key("u")
	if ta.a.top() != s || rec.count() != 0 {
		t.Fatalf("top %T, sent %d", ta.a.top(), rec.count())
	}
}

// While a message waits, C does not offer its copy as interrupted.
func TestUndoSendNotInterrupted(t *testing.T) {
	ta, _ := sendApp(t, sendWaitOn)
	ta.writeMail("friend@neopine.example", "Waits", "Text.")
	ta.sendMail()
	ta.key("c")
	if ta.a.prompt != nil {
		t.Fatalf("C asks %q", ta.a.prompt.Label)
	}
	if s, ok := ta.a.top().(*ComposeScreen); !ok || !s.body.Empty() && !strings.HasPrefix(s.body.Value(), "\n\n-- ") {
		t.Fatalf("top %T", ta.a.top())
	}
}

// After a signal main sends what waits (FinishSends).
func TestFinishSends(t *testing.T) {
	ta, rec := sendApp(t, sendWaitOn)
	ta.writeMail("friend@neopine.example", "Signal", "Text.")
	ta.sendMail()
	out := ta.a.FinishSends(5e9)
	if rec.count() != 1 || len(out) != 1 || !strings.Contains(out[0], "was sent") || len(interrupted()) != 0 {
		t.Fatalf("sent %d, %q, copies %q", rec.count(), out, interrupted())
	}

	ta2, rec2 := sendApp(t, sendWaitOn)
	rec2.err = errors.New("network down")
	ta2.writeMail("friend@neopine.example", "Signal", "Text.")
	ta2.sendMail()
	out = ta2.a.FinishSends(5e9)
	if len(out) != 1 || !strings.Contains(out[0], "not sent") || !strings.Contains(out[0], "C offers it") || len(interrupted()) != 1 {
		t.Fatalf("%q, copies %q", out, interrupted())
	}
}

// An account with a message that waits is not changed or removed.
func TestUndoSendAccount(t *testing.T) {
	ta, rec := sendApp(t, sendWaitOn)
	ta.writeMail("friend@neopine.example", "Account", "Text.")
	ta.sendMail()
	ta.a.Push(newAccountsScreen())
	ta.key("d")
	if ta.a.prompt != nil || !strings.Contains(ta.a.status, "waits to be sent") {
		t.Fatalf("prompt %+v, status %q", ta.a.prompt, ta.a.status)
	}
	if cmd := ta.a.replaceAccount(ta.ac.Cfg, ta.ac.Cfg); cmd != nil || !strings.Contains(ta.a.status, "waits to be sent") {
		t.Fatalf("status %q", ta.a.status)
	}
	ta.a.Pop()
	ta.sendTick()
	if rec.count() != 1 {
		t.Fatalf("sent %d", rec.count())
	}
}
