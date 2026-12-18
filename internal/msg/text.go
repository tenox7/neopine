package msg

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/text/encoding/charmap"
)

// Width is the display width of s in terminal cells.
func Width(s string) int { return uniseg.StringWidth(s) }

// WrapLine soft-wraps one line to width cells, breaking at spaces when it
// can. Quote prefixes are repeated on continuation lines. A style (see
// StyleRuns) or a link open at a break goes on after the quote prefix.
func WrapLine(line string, width int) []string {
	out := wrapLine(line, width)
	if len(out) < 2 || !strings.ContainsFunc(line, func(r rune) bool { return r < 0x80 && isMark(byte(r)) }) {
		return out
	}
	var st Style
	link := 0
	for i, l := range out {
		next, nextLink := StyleAfter(st, l), LinkAfter(link, l)
		if st != 0 || link != 0 {
			p := quotePrefix(l)
			out[i] = p + StyleOpen(st) + LinkOpen(link) + l[len(p):]
		}
		st, link = next, nextLink
	}
	return out
}

func wrapLine(line string, width int) []string {
	if width < 8 || fits("", line, width) {
		return []string{line}
	}
	prefix := quotePrefix(line)
	if Width(prefix) > width/3 {
		prefix = "" // a deep quote: no room to repeat it
	}
	// pre goes before rest on screen. They stay apart: joining them for
	// each line made a long line cost its length squared.
	var out []string
	pre, rest := "", line
	for !fits(pre, rest, width) {
		cut := breakAt(pre, rest, width)
		out = append(out, pre+strings.TrimRight(rest[:cut], " "))
		rest = strings.TrimLeft(rest[cut:], " ")
		if rest == "" {
			break
		}
		pre = prefix
	}
	if rest != "" {
		out = append(out, pre+rest)
	}
	return out
}

// fits reports whether pre+s is at most width cells. It stops at width:
// a long s costs no more than a short one.
func fits(pre, s string, width int) bool {
	w := Width(pre)
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		if w += g.Width(); w > width {
			return false
		}
	}
	return w <= width
}

// breakAt returns a byte offset to break s so that pre+s[:off] fits
// width. It breaks at a space past width/3 when it can, else in a word;
// it takes at least one grapheme.
func breakAt(pre, s string, width int) int {
	w, lastSpace, off := Width(pre), -1, 0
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
	if lastSpace >= 0 && len(pre)+lastSpace > width/3 {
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
	if fits("", s, width) {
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
// A tab becomes a space. Bytes that are not UTF-8 are read as
// Windows-1252: a raw 0x9B is CSI on an 8-bit terminal.
func SanitizeLine(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return r == '\t' || isCtl(r) }) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			r = charmap.Windows1252.DecodeByte(s[i])
		}
		i += n
		switch {
		case r == '\t':
			b.WriteByte(' ')
		case isCtl(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isCtl(r rune) bool {
	return r < 0x20 && r != '\t' || r == 0x7f || (r >= 0x80 && r < 0xa0) ||
		r == 0x200b || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}
