package msg

import "strings"

// Style is a set of text attributes in styled text (Parsed.Styled).
type Style uint8

const (
	Bold Style = 1 << iota
	Italic
	Underline
	Strike // struck through: an old price, a cancelled item
)

// Styled text marks attribute changes with control characters. They have
// no width, so Width and WrapLine work on styled text unchanged.
// HTMLToStyled removes control characters from the mail first.
var (
	styleOn  = map[Style]byte{Bold: '\x01', Italic: '\x03', Underline: '\x05', Strike: '\x07'}
	styleOff = map[Style]byte{Bold: '\x02', Italic: '\x04', Underline: '\x06', Strike: '\x08'}
	styles   = []Style{Bold, Italic, Underline, Strike}
)

func isMark(c byte) bool { return c >= '\x01' && c <= '\x08' }

// StripStyle removes the style marks.
func StripStyle(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r < 0x80 && isMark(byte(r)) }) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if !isMark(s[i]) {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// StyleOpen returns the marks that turn on st.
func StyleOpen(st Style) string { return marks(st, styleOn) }

// StyleClose returns the marks that turn off st.
func StyleClose(st Style) string { return marks(st, styleOff) }

func marks(st Style, m map[Style]byte) string {
	var b []byte
	for _, s := range styles {
		if st&s != 0 {
			b = append(b, m[s])
		}
	}
	return string(b)
}

// StyleAfter returns the style in effect after s, starting with st.
func StyleAfter(st Style, s string) Style {
	for i := 0; i < len(s); i++ {
		st = apply(st, s[i])
	}
	return st
}

func apply(st Style, c byte) Style {
	for _, s := range styles {
		switch c {
		case styleOn[s]:
			return st | s
		case styleOff[s]:
			return st &^ s
		}
	}
	return st
}

// Run is text in one style.
type Run struct {
	Text  string
	Style Style
}

// StyleRuns splits a styled line into runs. A line starts unstyled.
func StyleRuns(s string) []Run {
	var out []Run
	var st Style
	start := 0
	for i := 0; i < len(s); i++ {
		if !isMark(s[i]) {
			continue
		}
		if i > start {
			out = append(out, Run{s[start:i], st})
		}
		st = apply(st, s[i])
		start = i + 1
	}
	if start < len(s) || len(out) == 0 {
		out = append(out, Run{s[start:], st})
	}
	return out
}
