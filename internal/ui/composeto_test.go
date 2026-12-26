package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// composedTo checks that the top screen is a new, empty message to the
// address, with the cursor on the subject, and leaves it.
func (ta *testApp) composedTo(where string, ac *Account, to ...string) {
	ta.t.Helper()
	a := ta.a
	s, ok := a.top().(*ComposeScreen)
	if !ok {
		ta.t.Fatalf("%s: no composer: %T, status %q, prompt %+v", where, a.top(), a.status, a.prompt)
	}
	if a.prompt != nil {
		ta.t.Fatalf("%s: a question: %q", where, a.prompt.Label)
	}
	if s.acct != ac {
		ta.t.Errorf("%s: the message is of the account %q", where, s.acct.Name())
	}
	if s.reply != nil {
		ta.t.Errorf("%s: the message is a reply: %+v", where, s.reply)
	}
	if f := s.cur(); f == nil || f.name != "Subject" {
		ta.t.Errorf("%s: the cursor is not on the subject: %+v", where, f)
	}
	d, err := s.build(a)
	if err != nil {
		ta.t.Fatalf("%s: %v", where, err)
	}
	var got []string
	for _, ad := range d.To {
		got = append(got, ad.Email)
	}
	if strings.Join(got, ",") != strings.Join(to, ",") {
		ta.t.Errorf("%s: To %q, want %q", where, got, to)
	}
	if len(d.Cc)+len(d.Bcc) != 0 || d.Subject != "" || d.InReplyTo != "" || len(d.References) != 0 || len(d.Attachments) != 0 {
		ta.t.Errorf("%s: not an empty message: Cc %v, Bcc %v, subject %q, In-Reply-To %q, References %v, %d files",
			where, d.Cc, d.Bcc, d.Subject, d.InReplyTo, d.References, len(d.Attachments))
	}
	if d.From.Email != ac.Cfg.Email {
		ta.t.Errorf("%s: From %q", where, d.From.Email)
	}
	// C gives the same text: the signature, when the account has one.
	text := d.Body
	a.Pop()
	ta.run(a.Compose(&msg.Draft{}, nil))
	c := a.top().(*ComposeScreen)
	if blank, _ := c.build(a); blank == nil || blank.Body != text {
		ta.t.Errorf("%s: the text is not that of a new message: %q", where, text)
	}
	a.Pop()
}

// TestComposeTo: @ in the index and in the message text starts a new,
// empty message to the sender of the message. It is C with the To line
// filled, not a reply: the message gets no \Answered flag.
func TestComposeTo(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	uid := ta.subjectAt("COBOL code review")
	e := a.folder.envs[uid]
	if e == nil || len(e.From) != 1 || e.From[0].Name == "" {
		t.Fatalf("the test message: %+v", e)
	}
	sender := e.From[0]
	if !hasKey(a.top().Keys(a), composeToKey, "ComposeTo") {
		t.Error("the key menu of the index has no ComposeTo")
	}

	ta.key(composeToKey)
	if s, ok := a.top().(*ComposeScreen); !ok || !strings.Contains(s.fields[1].edit.Value(), sender.Name) {
		t.Fatalf("the To line has no name of the sender: %T", a.top())
	}
	ta.composedTo("index", ta.ac, sender.Email)

	ta.key("enter")
	v, ok := a.top().(*ViewerScreen)
	if !ok || v.uid != uid {
		t.Fatalf("Return: %T", a.top())
	}
	if !hasKey(v.Keys(a), composeToKey, "ComposeTo") {
		t.Error("the key menu of the message text has no ComposeTo")
	}
	ta.key(composeToKey)
	ta.composedTo("message text", ta.ac, sender.Email)
	if a.top() != Screen(v) {
		t.Fatalf("after the composer: %T", a.top())
	}
	if a.folder.Flags(uid).Has(mail.FlagAnswered) {
		t.Error("the message is marked as answered")
	}

	// The help of both screens names the key.
	for name, text := range map[string]string{"index": helpIndex, "message text": helpViewer} {
		if !strings.Contains(text, "@ compose to") {
			t.Errorf("the help of the %s has no line for @", name)
		}
	}
}

// TestComposeToPreview: with the preview pane, @ is for the message the
// pane shows.
func TestComposeToPreview(t *testing.T) {
	ta, s := panesApp(t, "preview = true\n")
	a := ta.a
	uid := ta.subjectAt("COBOL code review")
	if s.pv == nil || s.pv.uid != uid {
		t.Fatalf("the preview: %+v", s.pv)
	}
	sender := a.folder.envs[uid].From[0].Email
	ta.key(composeToKey)
	ta.composedTo("preview", ta.ac, sender)
	if a.top() != Screen(s) {
		t.Fatalf("after the composer: %T", a.top())
	}
}

// TestComposeToNoSender: a message that names no address of a sender
// starts no message.
func TestComposeToNoSender(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	ta.deliver("To: you@neopine.example\r\nSubject: Nobody wrote this\r\nDate: Tue, 22 Dec 2026 10:00:00 +0000\r\n\r\ntext\r\n")
	check := func(where string) {
		t.Helper()
		if _, ok := a.top().(*ComposeScreen); ok || !a.statusErr || !strings.Contains(a.status, "no address of a sender") {
			t.Fatalf("%s: %T, status %q", where, a.top(), a.status)
		}
	}
	ta.subjectAt("Nobody wrote this")
	ta.key(composeToKey)
	check("index")
	ta.key("enter")
	if _, ok := a.top().(*ViewerScreen); !ok {
		t.Fatalf("Return: %T", a.top())
	}
	a.status, a.statusErr = "", false
	ta.key(composeToKey)
	check("message text")
}

// TestComposeToAttached: in an attached message @ writes to the sender
// of that message, with the account, and changes nothing in the folder.
func TestComposeToAttached(t *testing.T) {
	ta := newTestApp(t, "")
	ta.deliver(holder("Fwd: Printer manual", false, innerMsg))
	v := ta.openAttached("Fwd: Printer")
	before := ta.stateOf("INBOX") // after the open: that marks the message read
	if !hasKey(v.Keys(ta.a), composeToKey, "ComposeTo") {
		t.Error("the key menu of an attached message has no ComposeTo")
	}
	ta.key(composeToKey)
	ta.composedTo("attached message", ta.ac, "ann@example.org")
	if now := ta.stateOf("INBOX"); now != before {
		t.Errorf("INBOX changed:\n%s\n%s", before, now)
	}
}

// TestComposeToOutlook: the index of an Outlook data file has the name
// of a sender only: @ reads the message for the address, and the account
// that sends mail writes. A sender with no internet address gets none.
func TestComposeToOutlook(t *testing.T) {
	ta, path := pstApp(t, true)
	a := ta.a
	sum := fileSum(t, path)
	ta.subjectAt("Welcome")
	ta.key(composeToKey)
	ta.composedTo("Outlook data file", ta.account("Demo"), "ann@example.org")
	ta.subjectAt("Report")
	ta.key(composeToKey)
	if _, ok := a.top().(*ComposeScreen); ok || !strings.Contains(a.status, "no address of a sender") {
		t.Fatalf("a sender with an Exchange address only: %T, status %q", a.top(), a.status)
	}
	if fileSum(t, path) != sum {
		t.Fatal("the file changed")
	}
}

// TestComposeToInterrupted: @ does not offer an interrupted message (C
// does): the user asked for a message to this sender.
func TestComposeToInterrupted(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	if err := os.MkdirAll(interruptedDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(interruptedDir(), "20261221-000000-aaaaaaaa.eml")
	old := "From: you@neopine.example\r\nTo: friend@neopine.example\r\nSubject: old one\r\n\r\ntext\r\n"
	if err := os.WriteFile(file, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	uid := ta.subjectAt("COBOL code review")
	ta.key(composeToKey)
	s, ok := a.top().(*ComposeScreen)
	if !ok || a.prompt != nil {
		t.Fatalf("@: %T, prompt %+v", a.top(), a.prompt)
	}
	if d, _ := s.build(a); d == nil || d.Subject != "" || len(d.To) != 1 || d.To[0].Email != a.folder.envs[uid].From[0].Email {
		t.Fatalf("not a new message to the sender: %+v", d)
	}
	a.Pop()
	if b, err := os.ReadFile(file); err != nil || string(b) != old {
		t.Fatalf("the interrupted message: %v", err)
	}
	// C still offers it.
	ta.key("c")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "interrupted") {
		t.Fatalf("C: %+v", a.prompt)
	}
	ta.key("ctrl+c")
}

// TestComposeToOwn: on the user's own mail (Sent, Drafts, or from the
// user's address) @ writes to the To line, not to the user.
func TestComposeToOwn(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a

	// In INBOX, a message from the user: to all of its To line.
	ta.deliver("From: You <" + ta.ac.Cfg.Email + ">\r\nTo: Bob <bob@x.example>, carol@x.example\r\n" +
		"Subject: Note to self\r\nDate: Tue, 22 Dec 2026 10:00:00 +0000\r\n\r\ntext\r\n")
	ta.subjectAt("Note to self")
	ta.key(composeToKey)
	ta.composedTo("own mail in INBOX", ta.ac, "bob@x.example", "carol@x.example")

	ta.openFolder("Sent")
	if !strings.Contains(helpIndex, "To line of your own mail") || !strings.Contains(helpViewer, "To line of your own mail") {
		t.Error("the help does not say where @ writes for own mail")
	}
	ta.subjectAt("Re: Photo from the coast")
	ta.key(composeToKey)
	if s, ok := a.top().(*ComposeScreen); !ok || !strings.Contains(s.fields[1].edit.Value(), "Ada Lovelace") {
		t.Fatalf("Sent: the To line has no name of the recipient: %T", a.top())
	}
	ta.composedTo("Sent, index", ta.ac, "ada@engine.example")
	ta.key("enter")
	if _, ok := a.top().(*ViewerScreen); !ok {
		t.Fatalf("Return: %T", a.top())
	}
	ta.key(composeToKey)
	ta.composedTo("Sent, message text", ta.ac, "ada@engine.example")
	ta.key("<")

	// In Sent, a message from another address still goes to its To line:
	// the folder says it was sent.
	err := ta.ac.Store.Append(context.Background(), "Sent", []byte("From: Old <old@x.example>\r\nTo: dan@x.example\r\n"+
		"Subject: From an old address\r\nDate: Tue, 22 Dec 2026 11:00:00 +0000\r\n\r\ntext\r\n"), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// No To line: nothing to write to, and not the user's own address.
	err = ta.ac.Store.Append(context.Background(), "Sent", []byte("From: You <"+ta.ac.Cfg.Email+">\r\nBcc: eve@x.example\r\n"+
		"Subject: Only Bcc\r\nDate: Tue, 22 Dec 2026 12:00:00 +0000\r\n\r\ntext\r\n"), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ta.key("ctrl+r")
	ta.msg(nil)
	ta.subjectAt("From an old address")
	ta.key(composeToKey)
	ta.composedTo("Sent, another From", ta.ac, "dan@x.example")
	ta.subjectAt("Only Bcc")
	a.status, a.statusErr = "", false
	ta.key(composeToKey)
	if _, ok := a.top().(*ComposeScreen); ok || !a.statusErr || !strings.Contains(a.status, "no address in its To line") {
		t.Fatalf("Sent, no To: %T, status %q", a.top(), a.status)
	}
}
