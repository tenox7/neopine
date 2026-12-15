package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/rivo/uniseg"

	"github.com/tenox7/neopine/internal/msg"
)

// LineEdit is a one-line text field with Emacs/pico keys.
type LineEdit struct {
	r      []rune
	pos    int
	scroll int // first visible rune
	Mask   bool
}

// NewLineEdit makes a field holding s, cursor at the end.
func NewLineEdit(s string) *LineEdit {
	e := &LineEdit{}
	e.Set(s)
	return e
}

// Value is the text.
func (e *LineEdit) Value() string { return string(e.r) }

// Set replaces the text and moves the cursor to the end.
func (e *LineEdit) Set(s string) {
	e.r = []rune(s)
	e.pos = len(e.r)
}

// Insert types s at the cursor.
// Line ends and tabs become spaces; other control characters (escape
// sequences in pasted text) are dropped, so they never reach the terminal.
func (e *LineEdit) Insert(s string) {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	ins := []rune(s)
	e.r = append(e.r[:e.pos], append(ins, e.r[e.pos:]...)...)
	e.pos += len(ins)
}

// HandleKey edits; it reports whether the key was an editing key.
func (e *LineEdit) HandleKey(msg tea.KeyPressMsg) bool {
	switch msg.String() {
	case "left", "ctrl+b":
		if e.pos > 0 {
			e.pos--
		}
	case "right", "ctrl+f":
		if e.pos < len(e.r) {
			e.pos++
		}
	case "home", "ctrl+a":
		e.pos = 0
	case "end", "ctrl+e":
		e.pos = len(e.r)
	case "backspace", "ctrl+h":
		if e.pos > 0 {
			e.r = append(e.r[:e.pos-1], e.r[e.pos:]...)
			e.pos--
		}
	case "delete", "ctrl+d":
		if e.pos < len(e.r) {
			e.r = append(e.r[:e.pos], e.r[e.pos+1:]...)
		}
	case "ctrl+k":
		e.r = e.r[:e.pos]
	case "ctrl+u":
		e.r = e.r[e.pos:]
		e.pos = 0
	case "ctrl+w", "alt+backspace":
		i := e.pos
		for i > 0 && e.r[i-1] == ' ' {
			i--
		}
		for i > 0 && e.r[i-1] != ' ' {
			i--
		}
		e.r = append(e.r[:i], e.r[e.pos:]...)
		e.pos = i
	case "space":
		e.Insert(" ")
	default:
		if msg.Text != "" && msg.Mod&^tea.ModShift == 0 {
			e.Insert(msg.Text)
			return true
		}
		return false
	}
	return true
}

// SetCursorX moves the cursor to a click at display column x of the
// last render.
func (e *LineEdit) SetCursorX(x int) {
	w := 0
	for i := e.scroll; i < len(e.r); i++ {
		cw := uniseg.StringWidth(string(e.r[i]))
		if w+cw > x {
			e.pos = i
			return
		}
		w += cw
	}
	e.pos = len(e.r)
}

// Render draws the field in width cells and returns the cursor column.
func (e *LineEdit) Render(th *Theme, width int) (string, int) {
	if width < 1 {
		return "", 0
	}
	shown := e.r
	if e.Mask {
		shown = []rune(strings.Repeat("*", len(e.r)))
	}
	if e.pos < e.scroll {
		e.scroll = e.pos
	}
	// Scroll so the cursor fits: walk back from it, once (a paste can be
	// very long).
	if msg.Width(string(shown[e.scroll:e.pos])) >= width {
		s, w := e.pos, 0
		for s > 0 {
			rw := msg.Width(string(shown[s-1]))
			if w+rw >= width {
				break
			}
			w += rw
			s--
		}
		e.scroll = s
	}
	vis := th.T(string(shown[e.scroll:]))
	cur := msg.Width(th.T(string(shown[e.scroll:e.pos])))
	return msg.Truncate(vis, width, ""), cur
}
