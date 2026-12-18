package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// previewApp opens the index of the demo INBOX with the preview pane. The
// test has no timers: a message loads at once, and the test gives the
// tick that marks it as read.
func previewApp(t *testing.T, general string) (*testApp, *IndexScreen) {
	t.Helper()
	ta := newTestAppWith(t, "preview = true\n"+general, "type = \"demo\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	s := ta.a.top().(*IndexScreen)
	ta.key("home")
	ta.a.View()
	return ta, s
}

// screen is the body of the top screen as text, line by line.
func (ta *testApp) screen() []string {
	return strings.Split(ansi.Strip(strings.Join(ta.a.top().View(ta.a, ta.a.w, ta.a.h-4), "\n")), "\n")
}

// subjectAt puts the cursor on the message with a subject.
func (ta *testApp) subjectAt(subject string) mail.UID {
	ta.t.Helper()
	f := ta.a.folder
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && strings.Contains(e.Subject, subject) {
			f.cur = i
			ta.msg(nil) // any event: the screen loads what it shows
			ta.a.View()
			return f.UIDAt(i)
		}
	}
	ta.t.Fatalf("no message %q", subject)
	return 0
}

func TestPreviewOff(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.a.top().(*IndexScreen)
	lines := ta.screen()
	if s.pvRows != 0 || s.pv != nil || len(lines) != 12 || s.height != ta.a.h-4 {
		t.Fatalf("preview without the option: %d rows, %d lines on the screen", s.pvRows, len(lines))
	}
	if strings.Contains(strings.Join(lines, "\n"), "Three things before Friday") {
		t.Error("the text of a message is in the index")
	}
	// Space pages the list, as ever.
	ta.key("home")
	ta.key("space")
	if ta.a.folder.cur == 0 {
		t.Error("Space did not page the list")
	}
}

func TestPreviewPane(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	h := a.h - 4 // 26 rows: 10 for the list, a line, the bar, 14 for the preview
	if s.height != 10 || s.pvRows != 14 || s.height+2+s.pvRows != h {
		t.Fatalf("rows: list %d, preview %d of %d", s.height, s.pvRows, h)
	}
	uid := ta.subjectAt("COBOL code review")
	lines := ta.screen()
	if len(lines) != h {
		t.Fatalf("%d lines on the screen, want %d", len(lines), h)
	}
	if !strings.Contains(lines[0], "Welcome to NeoPine") || !strings.Contains(lines[7], "COBOL code review") {
		t.Errorf("the list:\n%s", strings.Join(lines[:10], "\n"))
	}
	if lines[10] != strings.Repeat("─", a.w) {
		t.Errorf("the line between: %q", lines[10])
	}
	if !strings.HasPrefix(lines[11], "  Re: COBOL code review") {
		t.Errorf("the bar of the preview: %q", lines[11])
	}
	text := strings.Join(lines[12:], "\n")
	if !strings.Contains(text, "Three things before Friday") {
		t.Errorf("the preview:\n%s", text)
	}
	// No header in the preview: the list has the sender and the subject.
	if strings.Contains(text, "From:") || strings.Contains(text, "Subject:") {
		t.Errorf("the preview has a header:\n%s", text)
	}
	// The preview did not mark the message as read...
	if a.folder.Flags(uid).Has(mail.FlagSeen) {
		t.Fatal("the preview marked the message as read at once")
	}
	// ... the tick after 2 seconds does.
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	if !a.folder.Flags(uid).Has(mail.FlagSeen) {
		t.Fatal("the message is not marked as read after the tick")
	}
	st, err := ta.ac.Store.Open(context.Background(), "INBOX")
	if err != nil || !st.Flags[uid].Has(mail.FlagSeen) {
		t.Fatalf("the store does not have the flag: %v", err)
	}
	// The next message shows when the cursor moves.
	ta.key("n")
	a.View()
	if text := strings.Join(ta.screen()[11:], "\n"); !strings.Contains(text, "漢字") || strings.Contains(text, "Three things before Friday") {
		t.Errorf("after N:\n%s", text)
	}
	// Return opens the full view: header and all.
	ta.key("enter")
	v, ok := a.top().(*ViewerScreen)
	if !ok || v.preview {
		t.Fatalf("Return: %T", a.top())
	}
	if text := strings.Join(ta.screen(), "\n"); !strings.Contains(text, "Subject: UTF-8") || !strings.Contains(text, "From: ") {
		t.Errorf("the full view:\n%s", text)
	}
	ta.key("<")
	if _, ok := a.top().(*IndexScreen); !ok {
		t.Fatalf("back: %T", a.top())
	}
}

// TestPreviewRead: a tick of a message the cursor left marks nothing; a
// message that is read already gets no tick.
func TestPreviewRead(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	uid := ta.subjectAt("COBOL code review")
	seq := s.pvSeq
	next := ta.subjectAt("lunch?")
	ta.msg(previewTickMsg{seq: seq, uid: uid, read: true})
	if a.folder.Flags(uid).Has(mail.FlagSeen) || a.folder.Flags(next).Has(mail.FlagSeen) {
		t.Fatal("an old tick marked a message as read")
	}
	// A tick with the number of now, for another message: nothing.
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	if a.folder.Flags(uid).Has(mail.FlagSeen) {
		t.Fatal("a tick for another message marked it")
	}
	// The tick while another screen is on top: nothing.
	ta.key("f2")
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: next, read: true})
	if a.folder.Flags(next).Has(mail.FlagSeen) {
		t.Fatal("a tick marked a message while the main menu was on the screen")
	}
	ta.key("i") // a new index screen, with a preview of its own
	s = a.top().(*IndexScreen)
	a.View()
	ta.msg(nil)
	if s.pv == nil || s.pv.uid != next || s.pv.c == nil {
		t.Fatalf("the preview of the new index screen: %+v", s.pv)
	}
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: next, read: true})
	if !a.folder.Flags(next).Has(mail.FlagSeen) {
		t.Fatal("the tick did not mark the message")
	}
	// With timers, a message that is read gets no tick, a new one does.
	a.noTimers = false
	if cmd := s.readLater(a, s.pvSeq, next); cmd != nil {
		t.Error("a tick for a message that is read")
	}
	if cmd := s.readLater(a, s.pvSeq, uid); cmd == nil {
		t.Error("no tick for a new message")
	}
}

// TestPreviewWait: with timers the server is asked only after the cursor
// rested; a message NeoPine has shows at once.
func TestPreviewWait(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	a.noTimers = false
	f := a.folder
	// Not in the cache: a tick, no message yet.
	f.cur = f.Count() - 1
	delete(msgCache, msgKey{f.acct, f.name, f.UIDAt(f.cur)})
	cmd := s.syncPreview(a)
	if cmd == nil || s.pv == nil || s.pv.c != nil || s.pv.uid != f.UIDAt(f.cur) || !s.pv.preview {
		t.Fatalf("after a move: %+v", s.pv)
	}
	if text := strings.Join(ta.screen()[11:], "\n"); !strings.Contains(text, "[Fetching message...]") {
		t.Errorf("while it waits:\n%s", text)
	}
	seq, uid := s.pvSeq, s.pv.uid
	// The same message again: nothing new is asked.
	if cmd := s.syncPreview(a); cmd != nil || s.pvSeq != seq {
		t.Fatal("the same message was asked for again")
	}
	// The cursor went on before the tick: the old tick asks for nothing.
	f.cur = 0
	delete(msgCache, msgKey{f.acct, f.name, f.UIDAt(0)})
	s.syncPreview(a)
	if cmd := s.Update(a, previewTickMsg{seq: seq, uid: uid}); cmd != nil {
		t.Fatal("the tick of a message the cursor left asked the server")
	}
	// Its own tick does, and the message shows.
	a.noTimers = true // no tick for "read" in the helper
	ta.run(s.Update(a, previewTickMsg{seq: s.pvSeq, uid: s.pv.uid}))
	if s.pv.c == nil {
		t.Fatal("the message did not load after its tick")
	}
	a.View()
	if text := strings.Join(ta.screen()[11:], "\n"); !strings.Contains(text, "Welcome") {
		t.Errorf("the preview:\n%s", text)
	}
	// A second tick for it asks nothing.
	if cmd := s.Update(a, previewTickMsg{seq: s.pvSeq, uid: s.pv.uid}); cmd != nil {
		t.Error("a message that is here was asked for again")
	}
	// A message in the cache shows with no wait.
	a.noTimers = false
	f.cur = f.Count() - 1
	cachePut(msgKey{f.acct, f.name, f.UIDAt(f.cur)}, *s.pv.c)
	s.syncPreview(a)
	if s.pv.c == nil {
		t.Error("a message of the cache did not show at once")
	}
}

// TestPreviewKeys: Space and - page the preview; Space at its end goes to
// the next message; PgDn pages the list.
func TestPreviewKeys(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	ta.subjectAt("A very long message")
	cur := a.folder.cur
	if len(s.pv.lines) <= s.pvRows {
		t.Fatalf("the long message has %d lines", len(s.pv.lines))
	}
	ta.key("space")
	a.View()
	if s.pv.top != s.pvRows-1 || a.folder.cur != cur {
		t.Fatalf("Space: preview at line %d, cursor at %d", s.pv.top, a.folder.cur)
	}
	if rule := ta.screen()[11]; !strings.Contains(rule, "%") {
		t.Errorf("no position in the bar of the preview: %q", rule)
	}
	ta.key("-")
	if s.pv.top != 0 {
		t.Fatalf("-: preview at line %d", s.pv.top)
	}
	ta.key("-")
	if s.pv.top != 0 || a.folder.cur != cur {
		t.Fatal("- at the top moved something")
	}
	// To the end of the text, then Space goes to the next message.
	for i := 0; i < 200 && s.pv.top+s.pvRows < len(s.pv.lines); i++ {
		ta.key("space")
		a.View()
	}
	if a.folder.cur != cur {
		t.Fatal("Space left the message before the end of its text")
	}
	if cur == a.folder.Count()-1 {
		ta.key("space")
		if a.folder.cur != cur || !strings.Contains(a.status, "Already on last message") {
			t.Fatalf("Space at the end of the last message: cursor %d, %q", a.folder.cur, a.status)
		}
		ta.key("home")
		a.View()
		cur = 0
	}
	// A short message: Space goes on at once.
	ta.subjectAt("lunch?")
	cur = a.folder.cur
	ta.key("space")
	if a.folder.cur != cur+1 && cur != a.folder.Count()-1 {
		t.Fatalf("Space on a short message: cursor %d, was %d", a.folder.cur, cur)
	}
	// PgDn and PgUp page the list, not the preview.
	ta.key("home")
	ta.key("pgdown")
	if a.folder.cur != s.height-1 {
		t.Errorf("PgDn: cursor at %d, want %d", a.folder.cur, s.height-1)
	}
	ta.key("pgup")
	if a.folder.cur != 0 {
		t.Errorf("PgUp: cursor at %d", a.folder.cur)
	}
}

// TestPreviewMouse: the wheel scrolls the part it is over.
func TestPreviewMouse(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	ta.subjectAt("A very long message")
	cur, top := a.folder.cur, s.top
	ta.run(s.Mouse(a, MouseEvent{Y: s.height + 3, Kind: MouseWheelDown}))
	if s.pv.top != 3 || s.top != top || a.folder.cur != cur {
		t.Fatalf("wheel over the preview: preview %d, list %d, cursor %d", s.pv.top, s.top, a.folder.cur)
	}
	ta.run(s.Mouse(a, MouseEvent{Y: s.height + 3, Kind: MouseWheelUp}))
	if s.pv.top != 0 {
		t.Fatalf("wheel up: %d", s.pv.top)
	}
	// Over the list it moves the selected line, and the preview shows
	// that message.
	ta.run(s.Mouse(a, MouseEvent{Y: 1, Kind: MouseWheelUp}))
	ta.msg(nil)
	if a.folder.cur != cur-1 || s.pv == nil || s.pv.uid != a.folder.UIDAt(cur-1) {
		t.Fatalf("wheel over the list: cursor %d (was %d), preview of %v", a.folder.cur, cur, s.pv)
	}
	ta.run(s.Mouse(a, MouseEvent{Y: 1, Kind: MouseWheelDown}))
	ta.msg(nil)
	if a.folder.cur != cur {
		t.Fatalf("wheel down over the list: cursor %d, not %d", a.folder.cur, cur)
	}
	// The line between, and the bar of the preview, do nothing.
	for _, y := range []int{s.height, s.height + 1} {
		ta.run(s.Mouse(a, MouseEvent{Y: y, Kind: MouseClick}))
		if a.folder.cur != cur {
			t.Fatalf("a click on row %d (the line between, the bar) moved the cursor", y)
		}
	}
	// A click in the list selects.
	ta.run(s.Mouse(a, MouseEvent{Y: 2, Kind: MouseClick}))
	if a.folder.cur != s.top+2 {
		t.Fatalf("click on the third line: cursor %d", a.folder.cur)
	}
	// A click on a link in the preview opens it. The links of this
	// message are at its end.
	ta.subjectAt("Terminal Times")
	a.View()
	s.pv.top = max(0, len(s.pv.lines)-s.pvRows)
	a.View()
	opened := false
	for row, spans := range s.pv.links {
		if len(spans) > 0 && row >= s.pv.top && row < s.pv.top+s.pvRows {
			a.cfg.General.BrowserCommand = "true"
			cmd := s.Mouse(a, MouseEvent{X: spans[0].x0, Y: s.lay.py + row - s.pv.top, Kind: MouseClick})
			opened = cmd != nil && strings.Contains(a.status, "Opening ")
			break
		}
	}
	if !opened {
		t.Errorf("a click on a link in the preview did not open it (status %q)", a.status)
	}
}

// TestPreviewNotes: what the preview leaves out, it tells.
func TestPreviewNotes(t *testing.T) {
	ta, s := previewApp(t, "")
	ta.subjectAt("Photo from the coast")
	text := strings.Join(ta.screen()[11:], "\n")
	if !strings.Contains(text, "[ 2 attachments, 1 picture: Return opens the message ]") || strings.Contains(text, "Parts/Attachments") {
		t.Errorf("a message with attachments and a picture:\n%s", text)
	}
	// An HTML message with pictures: its text, a note, and no picture.
	raw := "From: Shop <shop@example.org>\r\nSubject: with pictures\r\nMIME-Version: 1.0\r\nContent-Type: text/html\r\n\r\n" +
		"<p>Text of the shop.</p><img src=\"https://img.example/a.png\" alt=\"A\"><img src=\"https://img.example/b.png\">"
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	ta.subjectAt("with pictures")
	text = strings.Join(ta.screen()[11:], "\n")
	if !strings.Contains(text, "[ 2 pictures: Return opens the message ]") || !strings.Contains(text, "Text of the shop.") {
		t.Errorf("a message with pictures:\n%s", text)
	}
	if s.pv.imgs != nil {
		t.Error("the preview loads pictures")
	}
	for _, l := range s.pv.lines {
		if l.kind == lkImage {
			t.Fatal("a picture line in the preview")
		}
	}
}

// TestPreviewError: a message that cannot be fetched says so, and the
// next one shows.
func TestPreviewError(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	f := a.folder
	uid := ta.subjectAt("COBOL code review") // a new message
	s.pv = newViewer(f, uid)
	s.pv.preview = true
	ta.msg(fetchedMsg{acct: f.acct, folder: f.name, uid: uid, err: errors.New("the server is gone")})
	if text := strings.Join(ta.screen()[11:], "\n"); !strings.Contains(text, "Cannot fetch message: the server is gone") {
		t.Errorf("the preview:\n%s", text)
	}
	if f.Flags(uid).Has(mail.FlagSeen) {
		t.Error("a message that did not load is marked as read")
	}
	ta.key("n")
	a.View()
	if s.pv.err != nil || s.pv.c == nil {
		t.Errorf("the next message: %v", s.pv.err)
	}
}

// TestPreviewSizes: the screen fits at every size; a small one has no
// preview; the option in Setup turns it on and off.
func TestPreviewSizes(t *testing.T) {
	ta, s := previewApp(t, "")
	a := ta.a
	for _, size := range [][2]int{{100, 30}, {80, 24}, {120, 50}, {40, 14}, {30, 13}, {80, 12}, {20, 8}, {200, 60}} {
		ta.msg(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, k := range []string{"home", "n", "n", "space", "-", "end", "p", "pgup", "home"} {
			ta.key(k)
			v := a.View()
			lines := strings.Split(v.Content, "\n")
			if len(lines) > a.h {
				t.Fatalf("%v %s: %d lines", size, k, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > a.w {
					t.Fatalf("%v %s: a line of %d columns: %q", size, k, w, ansi.Strip(l))
				}
			}
			body := a.h - 4
			if want := body >= previewMinRows; (s.pvRows > 0) != want {
				t.Fatalf("%v: %d rows for the body, preview rows %d", size, body, s.pvRows)
			}
			if s.pvRows > 0 && (s.height < 4 || s.height+2+s.pvRows != body) {
				t.Fatalf("%v: list %d + 2 + preview %d is not %d", size, s.height, s.pvRows, body)
			}
		}
	}
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	a.View()
	// Setup has the option.
	var opt *option
	for i := range options {
		if options[i].name == "preview" {
			opt = &options[i]
		}
	}
	if opt == nil || opt.get(a.cfg) != "true" {
		t.Fatalf("no option preview in Setup, or not true")
	}
	if err := opt.set(a.cfg, "false"); err != nil || config.Bool(a.cfg.General.Preview, true) {
		t.Fatal(err)
	}
	a.View()
	ta.msg(nil)
	if s.pvRows != 0 || s.pv != nil || len(ta.screen()) != 12 {
		t.Fatalf("after preview = false: %d rows, %d lines", s.pvRows, len(ta.screen()))
	}
	if err := opt.set(a.cfg, "maybe"); err == nil {
		t.Error("preview = maybe passed")
	}
	// An empty folder has no preview.
	opt.set(a.cfg, "true")
	ta.run(a.openCmd(ta.ac, "Drafts", true, false))
	a.View()
	if a.folder.name == "Drafts" && a.folder.Count() == 0 && s.pvRows != 0 {
		t.Error("a preview in an empty folder")
	}
}

// TestPreviewToggle: = in the index turns the preview on and off, the
// key menu has it, and the config keeps the choice.
func TestPreviewToggle(t *testing.T) {
	ta := newTestAppWith(t, "", "type = \"demo\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	a := ta.a
	s := a.top().(*IndexScreen)
	a.View()
	if s.pvRows != 0 {
		t.Fatal("the preview is on at the start")
	}
	found := false
	for _, k := range s.Keys(a) {
		if k.Label == "=" && k.Name == "Preview" {
			found = true
		}
	}
	if !found {
		t.Error("the key menu has no = Preview")
	}
	// The key alone shows the message: no other event is needed.
	ta.key("=")
	if s.pvRows == 0 || s.pv == nil || s.pv.c == nil || !strings.Contains(a.status, "Preview on") {
		t.Fatalf("after =: %d rows, preview %v, status %q", s.pvRows, s.pv, a.status)
	}
	if lines := ta.screen(); !strings.HasPrefix(lines[s.height], "────") || !strings.HasPrefix(lines[s.height+1], "  Terminal Times") {
		t.Errorf("no preview on the screen:\n%s", strings.Join(ta.screen(), "\n"))
	}
	if saved, err := config.Load(""); err != nil || !config.Bool(saved.General.Preview, false) {
		t.Fatalf("the config file does not have preview = true: %v", err)
	}
	ta.key("=")
	if s.pvRows != 0 || s.pv != nil || a.status != "Preview off" || len(ta.screen()) != 12 {
		t.Fatalf("after the second =: %d rows, status %q", s.pvRows, a.status)
	}
	if saved, _ := config.Load(""); config.Bool(saved.General.Preview, true) {
		t.Fatal("the config file still has preview = true")
	}
	// A screen that is too small says so.
	ta.msg(tea.WindowSizeMsg{Width: 80, Height: 12})
	ta.key("=")
	a.View()
	if s.pvRows != 0 || !strings.Contains(a.status, "too small") {
		t.Errorf("on a small screen: %d rows, status %q", s.pvRows, a.status)
	}
	// = in the full view of a message is not this command.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	ta.key("enter")
	was := config.Bool(a.cfg.General.Preview, false)
	ta.key("=")
	if config.Bool(a.cfg.General.Preview, false) != was {
		t.Error("= in the message text changed the preview")
	}
}
