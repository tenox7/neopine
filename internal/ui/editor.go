package ui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/rivo/uniseg"

	"github.com/tenox7/neopine/internal/msg"
)

// Editor is a small pico: a multi-line text editor that wraps as you type
// at the fill column, with pico's cut and uncut of whole lines, justify and
// search.
type Editor struct {
	lines   [][]rune
	row     int
	col     int // rune index in the line
	goalX   int // wanted display column for up/down
	top     int // first visual row shown
	fill    int
	width   int
	height  int
	cut     []string
	lastCut bool
}

// NewEditor makes an editor holding text.
func NewEditor(text string, fill int) *Editor {
	e := &Editor{fill: fill}
	e.SetValue(text)
	return e
}

// SetValue replaces the text; the cursor goes to the start.
func (e *Editor) SetValue(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	e.lines = nil
	for _, l := range strings.Split(text, "\n") {
		e.lines = append(e.lines, []rune(expandTabs(l)))
	}
	e.row, e.col, e.top = 0, 0, 0
}

func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		if r == '\t' {
			n := 8 - w%8
			b.WriteString(strings.Repeat(" ", n))
			w += n
			continue
		}
		b.WriteRune(r)
		w += uniseg.StringWidth(string(r))
	}
	return b.String()
}

// Value is the text.
func (e *Editor) Value() string {
	parts := make([]string, len(e.lines))
	for i, l := range e.lines {
		parts[i] = string(l)
	}
	return strings.Join(parts, "\n")
}

// Empty reports whether there is no text.
func (e *Editor) Empty() bool { return strings.TrimSpace(e.Value()) == "" }

func rw(r rune) int { return max(0, uniseg.StringWidth(string(r))) }

func runesWidth(rs []rune) int {
	w := 0
	for _, r := range rs {
		w += rw(r)
	}
	return w
}

// Insert types text at the cursor.
func (e *Editor) Insert(s string) {
	e.lastCut = false
	typing := utf8.RuneCountInString(s) == 1
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	for i, part := range strings.Split(s, "\n") {
		if i > 0 {
			e.newline()
		}
		for _, r := range expandTabs(part) {
			line := e.lines[e.row]
			line = append(line[:e.col], append([]rune{r}, line[e.col:]...)...)
			e.lines[e.row] = line
			e.col++
		}
		if typing { // wrap like pico while typing, not when pasting
			e.wrap()
		}
	}
	e.goalX = runesWidth(e.lines[e.row][:e.col])
}

func (e *Editor) newline() {
	line := e.lines[e.row]
	rest := append([]rune{}, line[e.col:]...)
	e.lines[e.row] = line[:e.col]
	e.lines = append(e.lines[:e.row+1], append([][]rune{rest}, e.lines[e.row+1:]...)...)
	e.row++
	e.col = 0
}

// wrap breaks the cursor line at the fill column, carrying the last word
// (and the cursor) to the next line.
func (e *Editor) wrap() {
	if e.fill <= 10 {
		return
	}
	line := e.lines[e.row]
	if runesWidth(line) <= e.fill {
		return
	}
	// last space before the fill column
	brk, w := -1, 0
	for i, r := range line {
		w += rw(r)
		if w > e.fill {
			break
		}
		if r == ' ' {
			brk = i
		}
	}
	if brk <= 0 {
		return
	}
	head := append([]rune{}, line[:brk]...)
	tail := append([]rune{}, line[brk+1:]...)
	e.lines[e.row] = head
	e.lines = append(e.lines[:e.row+1], append([][]rune{tail}, e.lines[e.row+1:]...)...)
	if e.col > brk {
		e.row++
		e.col -= brk + 1
	}
}

// HandleKey edits; it reports whether the key was used.
func (e *Editor) HandleKey(m tea.KeyPressMsg) bool {
	k := m.String()
	if k != "ctrl+k" {
		e.lastCut = false
	}
	switch k {
	case "left", "ctrl+b":
		if e.col > 0 {
			e.col--
		} else if e.row > 0 {
			e.row--
			e.col = len(e.lines[e.row])
		}
	case "right", "ctrl+f":
		if e.col < len(e.lines[e.row]) {
			e.col++
		} else if e.row < len(e.lines)-1 {
			e.row++
			e.col = 0
		}
	case "up", "ctrl+p":
		e.vmove(-1)
		return true
	case "down", "ctrl+n":
		e.vmove(1)
		return true
	case "home", "ctrl+a":
		e.col = 0
	case "end", "ctrl+e":
		e.col = len(e.lines[e.row])
	case "pgup", "ctrl+y":
		e.vmove(-max(1, e.height-2))
		return true
	case "pgdown", "ctrl+v":
		e.vmove(max(1, e.height-2))
		return true
	case "ctrl+home":
		e.row, e.col = 0, 0
	case "ctrl+end":
		e.row = len(e.lines) - 1
		e.col = len(e.lines[e.row])
	case "enter":
		e.newline()
	case "backspace", "ctrl+h":
		switch {
		case e.col > 0:
			l := e.lines[e.row]
			e.lines[e.row] = append(l[:e.col-1], l[e.col:]...)
			e.col--
		case e.row > 0:
			prev := e.lines[e.row-1]
			e.col = len(prev)
			e.lines[e.row-1] = append(prev, e.lines[e.row]...)
			e.lines = append(e.lines[:e.row], e.lines[e.row+1:]...)
			e.row--
		}
	case "delete", "ctrl+d":
		l := e.lines[e.row]
		switch {
		case e.col < len(l):
			e.lines[e.row] = append(l[:e.col], l[e.col+1:]...)
		case e.row < len(e.lines)-1:
			e.lines[e.row] = append(l, e.lines[e.row+1]...)
			e.lines = append(e.lines[:e.row+1], e.lines[e.row+2:]...)
		}
	case "ctrl+k":
		e.cutLine()
	case "ctrl+u":
		e.uncut()
	case "ctrl+j":
		e.Justify()
	case "tab":
		e.Insert(strings.Repeat(" ", 8-runesWidth(e.lines[e.row][:e.col])%8))
	case "space":
		e.Insert(" ")
	default:
		if m.Text != "" && m.Mod&^tea.ModShift == 0 {
			e.Insert(m.Text)
			return true
		}
		return false
	}
	e.goalX = runesWidth(e.lines[e.row][:e.col])
	return true
}

// cutLine is pico's ^K: cut the whole line; consecutive cuts collect.
func (e *Editor) cutLine() {
	if !e.lastCut {
		e.cut = nil
	}
	e.lastCut = true
	e.cut = append(e.cut, string(e.lines[e.row]))
	if len(e.lines) == 1 {
		e.lines[0] = nil
		e.col = 0
		return
	}
	e.lines = append(e.lines[:e.row], e.lines[e.row+1:]...)
	if e.row >= len(e.lines) {
		e.row = len(e.lines) - 1
	}
	e.col = 0
}

// uncut is pico's ^U: paste the cut lines above the cursor line.
func (e *Editor) uncut() {
	if len(e.cut) == 0 {
		return
	}
	ins := make([][]rune, len(e.cut))
	for i, l := range e.cut {
		ins[i] = []rune(l)
	}
	e.lines = append(e.lines[:e.row], append(ins, e.lines[e.row:]...)...)
	e.row += len(ins)
	e.col = 0
}

// Justify refills the paragraph around the cursor (pico's ^J). Quoted
// paragraphs keep their "> " prefix.
func (e *Editor) Justify() {
	if e.fill <= 10 {
		return
	}
	blank := func(i int) bool {
		s := strings.TrimSpace(string(e.lines[i]))
		return strings.Trim(s, "> ") == ""
	}
	if blank(e.row) {
		return
	}
	start, end := e.row, e.row
	for start > 0 && !blank(start-1) {
		start--
	}
	for end < len(e.lines)-1 && !blank(end+1) {
		end++
	}
	first := string(e.lines[start])
	prefix := ""
	if d := msg.QuoteDepth(first); d > 0 {
		prefix = strings.Repeat(">", d) + " "
	} else if lead := len(first) - len(strings.TrimLeft(first, " ")); lead > 0 {
		prefix = strings.Repeat(" ", lead)
	}
	var words []string
	for i := start; i <= end; i++ {
		l := string(e.lines[i])
		if d := msg.QuoteDepth(l); d > 0 {
			l = strings.TrimLeft(l, "> ")
		}
		words = append(words, strings.Fields(l)...)
	}
	filled := msg.Fill(words, prefix, e.fill)
	newLines := make([][]rune, len(filled))
	for i, l := range filled {
		newLines[i] = []rune(l)
	}
	e.lines = append(e.lines[:start], append(newLines, e.lines[end+1:]...)...)
	e.row = start + len(newLines) - 1
	e.col = len(e.lines[e.row])
}

// Search moves the cursor to the next occurrence of word.
func (e *Editor) Search(word string) bool {
	word = strings.ToLower(word)
	if word == "" {
		return false
	}
	n := len(e.lines)
	for k := 0; k <= n; k++ {
		r := (e.row + k) % n
		line := strings.ToLower(string(e.lines[r]))
		from := 0
		if k == 0 {
			from = len(string(e.lines[r][:min(e.col+1, len(e.lines[r]))]))
		}
		if from > len(line) {
			continue
		}
		if i := strings.Index(line[from:], word); i >= 0 {
			e.row = r
			e.col = len([]rune(line[:from+i]))
			return true
		}
	}
	return false
}

// visual layout: each logical line is cut into rows of e.width cells.

type vpos struct{ row, start, end int } // logical row, rune range

func (e *Editor) layout() []vpos {
	w := max(1, e.width)
	var out []vpos
	for i, l := range e.lines {
		if len(l) == 0 {
			out = append(out, vpos{i, 0, 0})
			continue
		}
		start, cw := 0, 0
		for j, r := range l {
			x := rw(r)
			if cw+x > w {
				out = append(out, vpos{i, start, j})
				start, cw = j, 0
			}
			cw += x
		}
		out = append(out, vpos{i, start, len(l)})
	}
	return out
}

// cursorVisual returns the visual row and column of the cursor.
func (e *Editor) cursorVisual(lay []vpos) (int, int) {
	for vi, v := range lay {
		if v.row != e.row {
			continue
		}
		last := vi+1 >= len(lay) || lay[vi+1].row != e.row
		if e.col >= v.start && (e.col < v.end || last) {
			return vi, runesWidth(e.lines[e.row][v.start:e.col])
		}
	}
	return 0, 0
}

func (e *Editor) vmove(d int) {
	lay := e.layout()
	vr, _ := e.cursorVisual(lay)
	vr = min(max(0, vr+d), len(lay)-1)
	v := lay[vr]
	e.row = v.row
	line := e.lines[v.row]
	col, w := v.start, 0
	for col < v.end && w+rw(line[col]) <= e.goalX%max(1, e.width) {
		w += rw(line[col])
		col++
	}
	e.col = col
}

// Click moves the cursor to visual position (x, y) of the last render.
func (e *Editor) Click(x, y int) {
	lay := e.layout()
	vr := min(e.top+y, len(lay)-1)
	if vr < 0 {
		return
	}
	v := lay[vr]
	e.row = v.row
	line := e.lines[v.row]
	col, w := v.start, 0
	for col < v.end && w+rw(line[col]) <= x {
		w += rw(line[col])
		col++
	}
	e.col = col
	e.goalX = runesWidth(line[:col])
}

// Scroll moves the view by d rows.
func (e *Editor) Scroll(d int) {
	e.vmove(d)
}

// Render draws h rows of w cells and returns the cursor position.
func (e *Editor) Render(th *Theme, w, h int) ([]string, int, int) {
	e.width, e.height = w, h
	lay := e.layout()
	vr, vc := e.cursorVisual(lay)
	if vr < e.top {
		e.top = vr
	}
	if vr >= e.top+h {
		e.top = vr - h + 1
	}
	e.top = max(0, min(e.top, max(0, len(lay)-1)))
	out := make([]string, 0, h)
	for i := e.top; i < min(len(lay), e.top+h); i++ {
		v := lay[i]
		text := th.T(string(e.lines[v.row][v.start:v.end]))
		if q := msg.QuoteDepth(string(e.lines[v.row])); q > 0 {
			text = th.QuoteStyle(q).Render(text)
		}
		out = append(out, text)
	}
	return out, vc, vr - e.top
}

// Position returns the cursor line and column (1-based) for ^C-style info.
func (e *Editor) Position() (int, int, int) { return e.row + 1, e.col + 1, len(e.lines) }
