package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// The preview pane (preview = true in the config): the index shows the
// text of the selected message below the list. It is a ViewerScreen in
// preview mode: the text only, no pictures (a picture on the web would
// tell its sender that the mail was read, for each line the cursor
// passes).

const (
	// previewFetchDelay: the cursor must rest this long on a message
	// before NeoPine asks the server for it. A message NeoPine has shows
	// at once.
	previewFetchDelay = 200 * time.Millisecond
	// previewReadDelay: a message shown this long is marked as read, as
	// one that was opened.
	previewReadDelay = 2 * time.Second
	// previewMinRows: a screen with fewer rows has no preview.
	previewMinRows = 10
)

// previewTickMsg: the cursor rested on a message (fetch), or the message
// was on the screen long enough (read).
type previewTickMsg struct {
	seq  int
	uid  mail.UID
	read bool
}

// split divides the rows of the screen: the list, one line between, and
// the preview. pane = 0: no preview.
func (s *IndexScreen) split(a *App, h int) (list, pane int) {
	f := a.folder
	if !config.Bool(a.cfg.General.Preview, false) || h < previewMinRows || f == nil || f.Count() == 0 {
		return h, 0
	}
	list = max(4, h*4/10)
	return list, h - list - 1
}

// togglePreview turns the preview pane on or off (the = key), and keeps
// the choice in the config.
func (s *IndexScreen) togglePreview(a *App) {
	on := !config.Bool(a.cfg.General.Preview, false)
	a.cfg.General.Preview = &on
	if err := a.cfg.Save(); err != nil {
		a.Error("Cannot save the config: %v", err)
		return
	}
	switch {
	case !on:
		a.Status("Preview off")
	case a.h-4 < previewMinRows:
		a.Status("Preview on. This screen is too small for it: it needs %d lines", previewMinRows+4)
	default:
		a.Status("Preview on: Space and - page its text, = turns it off")
	}
}

// syncPreview makes the preview show the message under the cursor.
func (s *IndexScreen) syncPreview(a *App) tea.Cmd {
	f := a.folder
	if s.pvRows == 0 || f == nil || f.Count() == 0 {
		s.pv = nil
		return nil
	}
	uid := f.UIDAt(f.cur)
	if s.pv != nil && s.pv.f == f && s.pv.uid == uid {
		return nil
	}
	s.pv = newViewer(f, uid)
	s.pv.preview = true
	s.pvSeq++
	seq := s.pvSeq
	if _, ok := msgCache[msgKey{f.acct, f.name, uid}]; ok {
		return tea.Batch(s.pv.load(a), s.readLater(a, seq, uid))
	}
	if a.noTimers {
		return s.pv.load(a)
	}
	return tea.Tick(previewFetchDelay, func(time.Time) tea.Msg { return previewTickMsg{seq: seq, uid: uid} })
}

// readLater marks the message as read when it stays in the preview.
func (s *IndexScreen) readLater(a *App, seq int, uid mail.UID) tea.Cmd {
	if a.noTimers || a.folder == nil || a.folder.Flags(uid).Has(mail.FlagSeen) {
		return nil
	}
	return tea.Tick(previewReadDelay, func(time.Time) tea.Msg { return previewTickMsg{seq: seq, uid: uid, read: true} })
}

// Update gets the message the preview asked for, and the ticks.
func (s *IndexScreen) Update(a *App, m tea.Msg) tea.Cmd {
	if s.pv == nil {
		return nil
	}
	switch m := m.(type) {
	case fetchedMsg:
		had := s.pv.c != nil
		cmd := s.pv.Update(a, m)
		if !had && s.pv.c != nil {
			return tea.Batch(cmd, s.readLater(a, s.pvSeq, s.pv.uid))
		}
		return cmd
	case previewTickMsg:
		// A tick of a message the cursor left does nothing.
		if m.seq != s.pvSeq || m.uid != s.pv.uid || a.top() != Screen(s) || a.folder != s.pv.f {
			return nil
		}
		if m.read {
			if s.pv.c != nil && s.pvRows > 0 {
				return a.markSeen(s.pv.f, m.uid)
			}
			return nil
		}
		if s.pv.c == nil && s.pv.err == nil {
			return s.pv.load(a)
		}
	}
	return nil
}

// previewKey handles the keys that go to the preview: Space and - page
// its text. Space at the end of the text goes to the next message.
func (s *IndexScreen) previewKey(a *App, k string) bool {
	if s.pvRows == 0 || s.pv == nil {
		return false
	}
	page := max(1, s.pvRows-1)
	switch k {
	case "space":
		if s.pv.c != nil && s.pv.top+s.pvRows < len(s.pv.lines) {
			s.pv.top += page
			return true
		}
		f := a.folder
		if f.cur+1 >= f.Count() {
			a.Status("Already on last message")
			return true
		}
		s.move(a, f.cur+1)
	case "-":
		s.pv.top = max(0, s.pv.top-page)
	default:
		return false
	}
	return true
}

// previewRule is the line between the list and the preview. It looks as
// the title bar (Theme.Divider; the user can give it other colors in
// Kolor): the subject of the message at the left, and how far its text
// is scrolled at the right.
func (s *IndexScreen) previewRule(a *App, w int) string {
	th := a.th
	label := ""
	if f := a.folder; f != nil {
		if e := f.EnvAt(f.cur); e != nil {
			label = e.Subject
			if label == "" {
				label = "(no subject)"
			}
		}
	}
	right := ""
	if pv := s.pv; pv != nil && pv.c != nil && len(pv.lines) > s.pvRows {
		right = fmt.Sprintf("%d%% ", min(100, (pv.top+s.pvRows)*100/len(pv.lines)))
	}
	left := "  " + msg.Truncate(th.T(label), max(0, w-msg.Width(right)-4), th.Icons.More)
	space := max(1, w-msg.Width(left)-msg.Width(right))
	return th.Divider.Render(msg.Pad(left+strings.Repeat(" ", space)+right, w))
}

// previewLines draws the preview in rows lines.
func (s *IndexScreen) previewLines(a *App, w, rows int) []string {
	var out []string
	if s.pv != nil {
		out = s.pv.View(a, w, rows)
	}
	for len(out) < rows {
		out = append(out, "")
	}
	return out[:rows]
}
