package ui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
)

// seenOf says whether the message is read, and checks that the folder on
// the screen and the store say the same.
func (ta *testApp) seenOf(uid mail.UID) bool {
	ta.t.Helper()
	st, err := ta.ac.Store.Open(context.Background(), "INBOX")
	if err != nil {
		ta.t.Fatal(err)
	}
	ui, store := ta.a.folder.Flags(uid).Has(mail.FlagSeen), st.Flags[uid].Has(mail.FlagSeen)
	if ui != store {
		ta.t.Fatalf("read: the screen says %v, the store %v", ui, store)
	}
	return ui
}

func hasUnreadKey(keys []Key) bool {
	for _, k := range keys {
		if k.Label == "^T" && k.Name == "Read/Unread" && k.bind() == "ctrl+t" {
			return true
		}
	}
	return false
}

// TestIndexMenuComplete: every command of the index that has no other
// place on the screen is in its key menu. ^T, ; and ^R worked and were in
// no menu until 2026-12-21.
func TestIndexMenuComplete(t *testing.T) {
	ta := newTestApp(t, "")
	have := map[string]string{}
	for _, k := range ta.a.top().Keys(ta.a) {
		have[k.bind()] = k.Name
	}
	for _, k := range []string{"ctrl+t", ";", "ctrl+r", "/", "!", "*", ":", "$", "tab", "[", "]", "=", "\\", "~", "(", ")", "g", "x", "v", "e", "|", "t", "w", "@", "h"} {
		if have[k] == "" {
			t.Errorf("the key menu of the index has no %q", k)
		}
	}
}

// TestUnreadKey: ^T (and Alt+U) marks a message unread and read again, in
// the index and in the message text, and both key menus show the key.
func TestUnreadKey(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	if !hasUnreadKey(a.top().Keys(a)) {
		t.Error("the key menu of the index has no ^T")
	}
	uid := ta.subjectAt("COBOL code review")
	if ta.seenOf(uid) {
		t.Fatal("the test message is read at the start")
	}
	ta.key("ctrl+t")
	if !ta.seenOf(uid) {
		t.Fatal("index, ^T on an unread message: not read")
	}
	ta.key("ctrl+t")
	if ta.seenOf(uid) {
		t.Fatal("index, ^T on a read message: not unread")
	}

	ta.key("enter")
	v, ok := a.top().(*ViewerScreen)
	if !ok || !ta.seenOf(uid) {
		t.Fatalf("Return: %T, read %v", a.top(), ta.seenOf(uid))
	}
	if !hasUnreadKey(v.Keys(a)) {
		t.Error("the key menu of the message text has no ^T")
	}
	ta.key("ctrl+t")
	if ta.seenOf(uid) {
		t.Fatal("message text, ^T: not unread")
	}
	ta.wantStatus("Message marked as unread")
	if now, ok := a.top().(*ViewerScreen); !ok || now.uid != uid {
		t.Fatalf("^T left the message: %T", a.top())
	}
	ta.key("ctrl+t")
	if !ta.seenOf(uid) {
		t.Fatal("message text, ^T again: not read")
	}
	ta.wantStatus("Message marked as read")
	ta.msg(tea.KeyPressMsg{Code: 'u', Mod: tea.ModAlt})
	if ta.seenOf(uid) {
		t.Fatal("message text, Alt+U: not unread")
	}
	// Back in the index it is still unread, and another message did not change.
	ta.key("<")
	if _, ok := a.top().(*IndexScreen); !ok || ta.seenOf(uid) {
		t.Fatalf("back in the index: %T, read %v", a.top(), ta.seenOf(uid))
	}
	// To open it again reads it.
	ta.key("enter")
	if !ta.seenOf(uid) {
		t.Fatal("opened again: not read")
	}
}

// TestUnreadStaysInPreview: a message the user marked unread stays unread
// while the cursor is on it. The preview pane marks a message read after
// 2 seconds, and must not take the mark back.
func TestUnreadStaysInPreview(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	uid := ta.subjectAt("COBOL code review")
	readTick := func() {
		a.View()
		ta.msg(nil)
		ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	}
	readTick()
	if !ta.seenOf(uid) {
		t.Fatal("the preview did not mark the message read")
	}
	// Unread by hand in the index: a later tick (a message with pictures
	// gets one) leaves it.
	ta.key("ctrl+t")
	readTick()
	if ta.seenOf(uid) {
		t.Fatal("index: the preview marked it read again")
	}
	// The cursor leaves and comes back: now the preview reads it.
	ta.key("n")
	a.View()
	ta.msg(nil)
	ta.key("p")
	if ta.cur() != uid {
		t.Fatalf("the cursor is on %d, want %d", ta.cur(), uid)
	}
	readTick()
	if !ta.seenOf(uid) {
		t.Fatal("after the cursor came back the preview did not mark it read")
	}
	// Unread by hand in the message text, then back to the index.
	ta.key("ctrl+t") // unread, so that Return is what reads it
	ta.key("enter")
	if _, ok := a.top().(*ViewerScreen); !ok || !ta.seenOf(uid) {
		t.Fatalf("Return: %T, read %v", a.top(), ta.seenOf(uid))
	}
	ta.key("ctrl+t")
	ta.key("<")
	if _, ok := a.top().(*IndexScreen); !ok {
		t.Fatalf("back: %T", a.top())
	}
	readTick()
	if ta.seenOf(uid) {
		t.Fatal("message text: the preview marked it read again")
	}
	// ^T on it again reads it, and the hold ends.
	ta.key("ctrl+t")
	if !ta.seenOf(uid) || a.folder.keepNew != 0 {
		t.Fatalf("^T again: read %v, hold %d", ta.seenOf(uid), a.folder.keepNew)
	}
}

// TestUnreadMarked: with marked messages ^T works on all of them, and
// they decide which way, not the message under the cursor.
func TestUnreadMarked(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	// The cursor rests on a third message, a read one.
	other := ta.subjectAt("UTF-8")
	if !ta.seenOf(other) {
		ta.key("ctrl+t")
	}
	var one, two mail.UID
	markBoth := func() {
		one = ta.subjectAt("COBOL code review")
		ta.key(":")
		two = ta.subjectAt("lunch?")
		ta.key(":")
		ta.subjectAt("UTF-8")
		if len(a.folder.marked) != 2 || ta.cur() != other {
			t.Fatalf("%d marked, cursor on %d", len(a.folder.marked), ta.cur())
		}
	}
	markBoth()
	if !ta.seenOf(other) || ta.seenOf(one) || ta.seenOf(two) {
		t.Fatalf("at the start: read %v %v %v", ta.seenOf(other), ta.seenOf(one), ta.seenOf(two))
	}
	ta.key("ctrl+t")
	if !ta.seenOf(one) || !ta.seenOf(two) {
		t.Fatalf("^T on 2 marked unread messages: read %v %v", ta.seenOf(one), ta.seenOf(two))
	}
	ta.wantStatus("2 messages seen")
	if len(a.folder.marked) != 0 {
		t.Errorf("%d messages stay marked", len(a.folder.marked))
	}
	markBoth()
	ta.key("ctrl+t")
	if ta.seenOf(one) || ta.seenOf(two) {
		t.Fatalf("^T on 2 marked read messages: read %v %v", ta.seenOf(one), ta.seenOf(two))
	}
	ta.wantStatus("2 messages unseen")
	// One is read, one is not: both become read.
	ta.subjectAt("lunch?")
	ta.key("ctrl+t")
	markBoth()
	if ta.seenOf(one) || !ta.seenOf(two) {
		t.Fatalf("before the mixed case: read %v %v", ta.seenOf(one), ta.seenOf(two))
	}
	ta.key("ctrl+t")
	if !ta.seenOf(one) || !ta.seenOf(two) {
		t.Fatalf("^T on a read and an unread message: read %v %v", ta.seenOf(one), ta.seenOf(two))
	}
	if !ta.seenOf(other) {
		t.Error("the message under the cursor changed: it was not marked")
	}
}

// TestUnreadAttached: an attached message is in no folder. ^T there is
// refused and changes nothing in the folder behind it.
func TestUnreadAttached(t *testing.T) {
	ta := newTestApp(t, "")
	ta.deliver(holder("Fwd: Printer manual", false, innerMsg))
	ta.subjectAt("Fwd: Printer")
	v := ta.openAttached("Fwd: Printer")
	if hasUnreadKey(v.Keys(ta.a)) {
		t.Error("the key menu of an attached message has ^T")
	}
	before := ta.stateOf("INBOX")
	ta.key("ctrl+t")
	ta.wantStatus("attached message")
	ta.a.status = ""
	ta.msg(tea.KeyPressMsg{Code: 'u', Mod: tea.ModAlt})
	ta.wantStatus("attached message")
	if now := ta.stateOf("INBOX"); now != before {
		t.Fatalf("^T in an attached message changed the folder\n%s\n%s", before, now)
	}
}
