package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// The preview pane (preview = true in the config): the index shows the
// text of the selected message below the list, or at its right
// (panes.go has the places of the panes). It is a ViewerScreen in
// preview mode: the text, without the header and the attachments.
//
// The pictures in the text come when the message has stayed in the
// preview for previewReadDelay, the time after which it is marked as
// read (the user chose this on 2026-12-19). A picture on the web tells
// its sender that the mail was read: a message the cursor only passes
// loads none.

const (
	// previewFetchDelay: the cursor must rest this long on a message
	// before NeoPine asks the server for it. A message NeoPine has shows
	// at once.
	previewFetchDelay = 200 * time.Millisecond
	// previewReadDelay: a message shown this long is marked as read, as
	// one that was opened, and its pictures load.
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

// syncPreview makes the preview show the message under the cursor.
func (s *IndexScreen) syncPreview(a *App) tea.Cmd {
	f := a.folder
	if s.pvRows == 0 || f == nil || f.Count() == 0 {
		s.pv = nil
		return nil
	}
	uid := f.UIDAt(f.cur)
	if f.keepNew != uid {
		f.keepNew = 0 // the cursor left the message the user marked unread
	}
	if s.pv != nil && s.pv.f == f && s.pv.uid == uid {
		if s.pvMissed {
			// Its tick came while another screen was on top: the wait
			// starts again.
			s.pvMissed = false
			return s.readLater(a, s.pvSeq, uid)
		}
		return nil
	}
	s.pv = newViewer(f, uid)
	s.pv.preview = true
	s.pvMissed = false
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

// readLater marks the message as read when it stays in the preview, and
// shows its pictures then.
func (s *IndexScreen) readLater(a *App, seq int, uid mail.UID) tea.Cmd {
	if a.noTimers || a.folder == nil {
		return nil
	}
	if a.folder.Flags(uid).Has(mail.FlagSeen) && !s.previewHasPictures(a) {
		return nil // nothing to do later
	}
	return tea.Tick(previewReadDelay, func(time.Time) tea.Msg { return previewTickMsg{seq: seq, uid: uid, read: true} })
}

// previewHasPictures reports whether the message in the preview has
// pictures in its text that can show.
func (s *IndexScreen) previewHasPictures(a *App) bool {
	pv := s.pv
	return pv != nil && pv.c != nil && a.picturesOn() && len(pv.c.parsed.Images) > 0
}

// previewPictures loads the pictures of the preview and gives them to
// the terminal, once they are on (ViewerScreen.pics).
func (s *IndexScreen) previewPictures(a *App) tea.Cmd {
	if s.pv == nil || s.pvRows == 0 {
		return nil
	}
	s.pv.setPicSpace(s.lay.pw, s.lay.ph)
	return s.pv.Fetch(a)
}

// Update gets the message the preview asked for, and the ticks.
func (s *IndexScreen) Update(a *App, m tea.Msg) tea.Cmd {
	if s.fl != nil {
		switch m.(type) {
		case foldersMsg, checkTickMsg:
			s.fl.stale = true // new mail, or mail that moved: the counts
		}
		s.fl.Update(a, m)
	}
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
		if m.seq != s.pvSeq || m.uid != s.pv.uid || a.folder != s.pv.f {
			return nil
		}
		if a.top() != Screen(s) {
			s.pvMissed = s.pvMissed || m.read // another screen is on top: later (syncPreview)
			return nil
		}
		if m.read {
			if s.pv.c != nil && s.pvRows > 0 {
				// The message stayed: its pictures may load now
				// (Fetch starts them, right after this).
				s.pv.pics = s.previewHasPictures(a)
				if s.pv.f.keepNew == m.uid {
					return nil // the user marked it unread: it stays so
				}
				return a.markSeen(s.pv.f, m.uid)
			}
			return nil
		}
		if s.pv.c == nil && s.pv.err == nil {
			return s.pv.load(a)
		}
	case imageMsg, imagesSentMsg:
		return s.pv.Update(a, m) // a picture of the preview is here: draw it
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
