package msg

import (
	"strings"

	"github.com/rivo/uniseg"
)

// Width is the display width of s in terminal cells.
func Width(s string) int { return uniseg.StringWidth(s) }

// WrapLine soft-wraps one line to width cells, breaking at spaces when it
// can. Quote prefixes are repeated on continuation lines. A style (see
// StyleRuns) open at a break goes on after the quote prefix.
func WrapLine(line string, width int) []string {
	out := wrapLine(line, width)
	if len(out) < 2 || !strings.ContainsFunc(line, func(r rune) bool { return r < 0x80 && isMark(byte(r)) }) {
		return out
	}
	var st Style
	for i, l := range out {
		next := StyleAfter(st, l)
		if st != 0 {
			p := quotePrefix(l)
			out[i] = p + StyleOpen(st) + l[len(p):]
		}
		st = next
	}
	return out
}

func wrapLine(line string, width int) []string {
	if width < 8 || Width(line) <= width {
		return []string{line}
	}
	prefix := quotePrefix(line)
	if Width(prefix) > width/3 {
		prefix = "" // a deep quote: no room to repeat it
	}
	var out []string
	rest := line
	for Width(rest) > width {
		// breakAt cuts after the prefix: it breaks at a space past width/3.
		cut := breakAt(rest, width)
		out = append(out, strings.TrimRight(rest[:cut], " "))
		rest = strings.TrimLeft(rest[cut:], " ")
		if rest == "" {
			break
		}
		rest = prefix + rest
	}
	if rest != "" && rest != prefix {
		out = append(out, rest)
	}
	return out
}

// breakAt returns a byte offset to break s so that s[:off] fits width.
func breakAt(s string, width int) int {
	w, lastSpace, off := 0, -1, 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cw := g.Width()
		if w+cw > width {
			if g.Str() == " " {
				lastSpace = off // a word that ends at width fits
			}
			break
		}
		if g.Str() == " " {
			lastSpace = off
		}
		w += cw
		_, off = g.Positions()
	}
	if lastSpace > width/3 {
		return lastSpace + 1
	}
	if off == 0 {
		_, off = g.Positions()
	}
	return off
}

func quotePrefix(line string) string {
	i := 0
	for i < len(line) && (line[i] == '>' || line[i] == ' ') {
		i++
	}
	p := line[:i]
	if !strings.Contains(p, ">") {
		return ""
	}
	return p
}

// Wrap soft-wraps every line of text.
func Wrap(text string, width int) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		out = append(out, WrapLine(strings.ReplaceAll(l, "\t", "        "), width)...)
	}
	return out
}

// Fill joins words into lines no wider than width, keeping prefix on each
// line. It is the core of the composer's ^J justify.
func Fill(words []string, prefix string, width int) []string {
	var out []string
	var b strings.Builder
	w := 0
	pw := Width(prefix)
	for _, word := range words {
		ww := Width(word)
		if b.Len() > 0 && pw+w+1+ww > width {
			out = append(out, prefix+b.String())
			b.Reset()
			w = 0
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
			w++
		}
		b.WriteString(word)
		w += ww
	}
	if b.Len() > 0 {
		out = append(out, prefix+b.String())
	}
	return out
}

// QuoteDepth counts leading '>' characters (ignoring spaces).
func QuoteDepth(line string) int {
	d := 0
	for _, r := range line {
		switch r {
		case '>':
			d++
		case ' ':
		default:
			return d
		}
	}
	return d
}

// Truncate cuts s to width cells, adding an ellipsis when cut.
func Truncate(s string, width int, ellipsis string) string {
	if width <= 0 {
		return ""
	}
	if Width(s) <= width {
		return s
	}
	ew := Width(ellipsis)
	if ew >= width {
		ellipsis, ew = "", 0
	}
	var b strings.Builder
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cw := g.Width()
		if w+cw > width-ew {
			break
		}
		b.WriteString(g.Str())
		w += cw
	}
	b.WriteString(ellipsis)
	return b.String()
}

// Pad cuts or pads s to exactly width cells.
func Pad(s string, width int) string {
	s = Truncate(s, width, "")
	if w := Width(s); w < width {
		s += strings.Repeat(" ", width-w)
	}
	return s
}

// PadLeft right-aligns s in width cells.
func PadLeft(s string, width int) string {
	s = Truncate(s, width, "")
	if w := Width(s); w < width {
		s = strings.Repeat(" ", width-w) + s
	}
	return s
}

// SanitizeLine removes control characters that would break the screen.
func SanitizeLine(s string) string {
	if !strings.ContainsFunc(s, isCtl) {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case isCtl(r):
			return -1
		}
		return r
	}, s)
}

func isCtl(r rune) bool {
	return r < 0x20 && r != '\t' || r == 0x7f || (r >= 0x80 && r < 0xa0) ||
		r == 0x200b || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}
