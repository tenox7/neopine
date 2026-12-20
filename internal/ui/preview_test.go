package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/term"
	"github.com/tenox7/neopine/internal/webimage"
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
	ta, s := previewApp(t, "web_images = \"ask\"\n")
	// The picture of this message is a part of it: it comes by itself
	// (TestPreviewPictures). The attachments do not.
	ta.subjectAt("Photo from the coast")
	text := strings.Join(ta.screen()[11:], "\n")
	if !strings.Contains(text, "[ 2 attachments: Return opens the message ]") || strings.Contains(text, "Parts/Attachments") {
		t.Errorf("a message with attachments and a picture:\n%s", text)
	}
	// An HTML message with pictures on the web, which the preview does
	// not load with web_images = ask: its text, a note, and no picture.
	raw := "From: Shop <shop@example.org>\r\nSubject: with pictures\r\nMIME-Version: 1.0\r\nContent-Type: text/html\r\n\r\n" +
		"<p>Text of the shop.</p><img src=\"https://img.example/a.png\" alt=\"A\"><img src=\"https://img.example/b.png\">"
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	uid := ta.subjectAt("with pictures")
	check := func(when string) {
		t.Helper()
		text = strings.Join(ta.screen()[11:], "\n")
		if !strings.Contains(text, "[ 2 pictures: Return opens the message ]") || !strings.Contains(text, "Text of the shop.") {
			t.Errorf("%s, a message with pictures:\n%s", when, text)
		}
		if strings.Contains(text, "Y loads") {
			t.Errorf("%s: the preview names the Y key, which it does not have:\n%s", when, text)
		}
		for _, l := range s.pv.lines {
			if l.kind == lkImage {
				t.Fatalf("%s: a picture line in the preview", when)
			}
		}
	}
	check("at once")
	if s.pv.imgs != nil {
		t.Error("the preview has pictures before the message stayed")
	}
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	ta.a.View()
	check("after 2 seconds")
}

// previewPictureApp opens the index with the preview on the picture mail
// (pictureMail: a logo in the mail, a data: picture, two pictures and a
// tracking pixel on the web, one image attachment).
func previewPictureApp(t *testing.T, general string, kitty bool) (*testApp, *IndexScreen, *pictureServer, mail.UID) {
	t.Helper()
	ta, s := previewApp(t, general)
	ps := newPictureServer(t)
	client := webimage.New()
	client.AllowLocal = true // the test server is on this computer
	ta.a.webimg = client
	ta.a.inlineKitty = kitty
	ta.a.cellW, ta.a.cellH = 10, 20
	if err := ta.ac.Store.Append(context.Background(), "INBOX", pictureMail(ps.URL, ""), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	uid := ta.subjectAt("pictures")
	if s.pv == nil || s.pv.c == nil || s.pv.uid != uid {
		t.Fatalf("the preview does not show the picture mail: %+v", s.pv)
	}
	return ta, s, ps, uid
}

// previewPictureLines counts the picture lines of the preview.
func previewPictureLines(s *IndexScreen) int {
	n := 0
	for _, l := range s.pv.lines {
		if l.kind == lkImage && strings.TrimSpace(l.text) != "" {
			n++
		}
	}
	return n
}

// TestPreviewPictures: the pictures of a message come when it has stayed
// in the preview for 2 seconds (the tick that marks it as read), not
// before: a message the cursor passes asks nothing from the web.
func TestPreviewPictures(t *testing.T) {
	ta, s, ps, uid := previewPictureApp(t, "", false)
	a := ta.a
	// At once: the text, no picture, nothing asked.
	if n := ps.total(); n != 0 {
		t.Fatalf("the web server got %d requests at once: %v", n, ps.hits)
	}
	if s.pv.imgs != nil || s.pv.pics || previewPictureLines(s) != 0 {
		t.Fatalf("the preview has pictures at once: imgs %v, %d lines", s.pv.imgs != nil, previewPictureLines(s))
	}
	text := strings.Join(ta.screen()[11:], "\n")
	if !strings.Contains(text, "[ 2 attachments: Return opens the message ]") || strings.Contains(text, "pictures:") {
		t.Errorf("the note of the preview:\n%s", text)
	}
	// A tick of an older message, and a tick with no "read": nothing.
	ta.msg(previewTickMsg{seq: s.pvSeq - 1, uid: uid, read: true})
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid})
	if ps.total() != 0 || s.pv.pics {
		t.Fatalf("a tick that is not for this message loaded pictures: %v", ps.hits)
	}
	// The message stayed 2 seconds: read, and its pictures load.
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	a.View()
	if !a.folder.Flags(uid).Has(mail.FlagSeen) {
		t.Error("the message is not marked as read")
	}
	if ps.count("/one.png") != 1 || ps.count("/two.png") != 1 {
		t.Errorf("web pictures asked: %v, want one.png and two.png once", ps.hits)
	}
	if ps.count("/track.gif") != 0 {
		t.Error("the tracking pixel was asked for")
	}
	set := s.pv.imgs
	if set == nil {
		t.Fatal("the preview has no pictures after the tick")
	}
	ready := 0
	for _, im := range set.imgs {
		switch {
		case im.attach && im.state != imgWait:
			t.Errorf("the attachment %q was loaded for the preview (state %d)", im.info.Alt, im.state)
		case im.state == imgReady:
			ready++
		}
	}
	if ready != 4 {
		t.Errorf("%d pictures ready, want 4 (logo, data, one, two)", ready)
	}
	for _, alt := range []string{"[Shop logo]", "[Data picture]", "[Image of One]", "[Image of Two]"} {
		if pictureRows(t, s.pv, alt) == 0 {
			t.Errorf("no picture at %q", alt)
		}
	}
	if text := viewerText(s.pv); strings.Contains(text, "photo.png  300x200") || strings.Contains(text, "V then Return") {
		t.Errorf("the preview shows the attachment:\n%s", text[:min(len(text), 500)])
	}
	lines := ta.screen()
	if got := strings.Join(lines[12:], "\n"); !strings.Contains(got, "▀") {
		t.Errorf("no picture on the screen:\n%s", got)
	}
	if strings.Contains(strings.Join(lines[:10], "\n"), "▀") {
		t.Error("a picture in the list of messages")
	}
	// The cursor leaves: the loads stop and the next message has none.
	hits := ps.total()
	ta.key("p")
	a.View()
	if s.pv.uid == uid || s.pv.pics || s.pv.imgs != nil {
		t.Fatalf("the preview of the next message: uid %d, pics %v", s.pv.uid, s.pv.pics)
	}
	// Back on it: the text at once, the pictures after the tick again,
	// and nothing is asked from the web a second time.
	ta.subjectAt("pictures")
	if s.pv.pics || previewPictureLines(s) != 0 {
		t.Fatal("back on the message: pictures before the tick")
	}
	// It is read now. With timers it still gets the tick: for its pictures.
	a.noTimers = false
	if s.readLater(a, s.pvSeq, uid) == nil {
		t.Error("no tick for a read message with pictures")
	}
	a.noTimers = true
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	a.View()
	if previewPictureLines(s) == 0 {
		t.Error("back on the message: no pictures after the tick")
	}
	if ps.total() != hits {
		t.Errorf("the pictures were asked from the web again: %v", ps.hits)
	}
}

// TestPreviewPicturesModes: web_images = ask and never load nothing from
// the web in the preview; images = off shows no picture at all.
func TestPreviewPicturesModes(t *testing.T) {
	for _, tt := range []struct {
		name, general string
		rows          bool   // the pictures of the mail itself show
		note          string // in the preview after the tick
	}{
		{"ask", "web_images = \"ask\"\n", true, "[ 2 attachments, 3 pictures: Return opens the message ]"},
		{"never", "web_images = \"never\"\n", true, "[ 2 attachments, 3 pictures: Return opens the message ]"},
		{"off", "images = \"off\"\n", false, "[ 2 attachments: Return opens the message ]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ta, s, ps, uid := previewPictureApp(t, tt.general, false)
			ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
			ta.a.View()
			if n := ps.total(); n != 0 {
				t.Errorf("the web server got %d requests: %v", n, ps.hits)
			}
			if got := previewPictureLines(s) > 0; got != tt.rows {
				t.Errorf("picture lines: %v, want %v", got, tt.rows)
			}
			if text := viewerText(s.pv); !strings.Contains(text, tt.note) || strings.Contains(text, "Y loads") {
				t.Errorf("no note %q:\n%s", tt.note, text[:min(len(text), 400)])
			}
			if !ta.a.folder.Flags(uid).Has(mail.FlagSeen) {
				t.Error("the message is not marked as read")
			}
		})
	}
}

// TestPreviewPicturesKitty: on kitty the pictures of the preview go to
// the terminal in a size that fits the pane, and leave it when the
// cursor moves on or another screen covers the index. The full view of
// the same message gets them in its own size.
func TestPreviewPicturesKitty(t *testing.T) {
	ta, s, _, uid := previewPictureApp(t, "", true)
	a := ta.a
	if sent := strings.Join(ta.raw, ""); strings.Contains(sent, "\x1b_G") {
		t.Fatal("a picture went to the terminal before the message stayed")
	}
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	a.View()
	set := s.pv.imgs
	shown := func() (n int, ids []int) {
		for _, im := range set.imgs {
			if im.shown && im.id != 0 {
				n++
				ids = append(ids, im.id)
			}
		}
		return n, ids
	}
	if n, _ := shown(); n != 4 || a.imgShown != set {
		t.Fatalf("%d pictures on the terminal, want 4; imgShown is this set: %v", n, a.imgShown == set)
	}
	sent := strings.Join(ta.raw, "")
	for _, im := range set.imgs {
		if im.attach {
			continue
		}
		if im.state != imgReady {
			continue
		}
		// The box fits the pane: its rows less 2, its columns less 4.
		if im.box.rows > s.pvRows-2 || im.box.cols > s.lay.pw-4 {
			t.Errorf("picture %q: box %dx%d in a pane of %dx%d", im.info.Alt, im.box.cols, im.box.rows, s.lay.pw, s.pvRows)
		}
		head := fmt.Sprintf("\x1b_Ga=T,U=1,f=100,q=2,i=%d,c=%d,r=%d,", im.id, im.box.cols, im.box.rows)
		if strings.Count(sent, head) != 1 {
			t.Errorf("picture %q was sent %d times", im.info.Alt, strings.Count(sent, head))
		}
	}
	logo := set.imgs[0]
	want := term.KittyRows(logo.id, logo.box.cols, logo.box.rows)
	if row := firstPicture(t, s.pv, "[Shop logo]"); s.pv.lines[row].text != "  "+want[0] {
		t.Errorf("the logo line is %q, want the cells of picture %d", s.pv.lines[row].text, logo.id)
	}
	// Return: the full view has the same pictures, also the attachment,
	// and the terminal has each once.
	ta.key("enter")
	v, ok := a.top().(*ViewerScreen)
	if !ok || v.preview {
		t.Fatalf("Return: %T", a.top())
	}
	a.View()
	if v.imgs != set || a.imgShown != set {
		t.Fatal("the full view has another set of pictures")
	}
	if n, _ := shown(); n != 5 {
		t.Errorf("%d pictures on the terminal in the full view, want 5", n)
	}
	// Back: the preview draws the pictures the terminal has now.
	ta.key("<")
	a.View()
	ta.msg(nil)
	a.View()
	if _, ok := a.top().(*IndexScreen); !ok {
		t.Fatalf("back: %T", a.top())
	}
	for _, im := range set.imgs {
		if im.attach || im.state != imgReady {
			continue
		}
		if !im.shown || im.id == 0 {
			t.Errorf("back in the index: picture %q is not on the terminal", im.info.Alt)
			continue
		}
		want := term.KittyRows(im.id, im.box.cols, im.box.rows)
		found := false
		for _, l := range s.pv.lines {
			if l.kind == lkImage && strings.Contains(l.text, want[0]) {
				found = true
			}
		}
		if !found {
			t.Errorf("back in the index: the preview does not draw picture %q with its ID %d", im.info.Alt, im.id)
		}
	}
	// Another screen on top: the terminal lets the pictures go.
	ta.raw = nil
	ta.key("f2")
	ta.msg(nil)
	if a.imgShown != nil {
		t.Error("the pictures stay on the terminal under the main menu")
	}
	if n, _ := shown(); n != 0 {
		t.Errorf("%d pictures still marked as shown", n)
	}
	if !strings.Contains(strings.Join(ta.raw, ""), "\x1b_Ga=d") {
		t.Errorf("no delete went to the terminal: %q", ta.raw)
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
