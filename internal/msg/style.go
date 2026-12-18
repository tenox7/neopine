package msg

import "strings"

// Style is a set of text attributes in styled text (Parsed.Styled).
type Style uint8

const (
	Bold Style = 1 << iota
	Italic
	Underline
	Strike // struck through: an old price, a cancelled item
	Button // a link the mail draws as a button ("Sign in")
)

// Styled text marks attribute changes with control characters. They have
// no width, so Width and WrapLine work on styled text unchanged.
// HTMLToStyled removes control characters from the mail first.
var (
	styleOn  = map[Style]byte{Bold: '\x01', Italic: '\x03', Underline: '\x05', Strike: '\x07', Button: '\x18'}
	styleOff = map[Style]byte{Bold: '\x02', Italic: '\x04', Underline: '\x06', Strike: '\x08', Button: '\x19'}
	styles   = []Style{Bold, Italic, Underline, Strike, Button}
)

// A link (the text of an <a>) is between linkOn and linkOff. The number
// of the link follows linkOn, in octal digits that are control characters
// too (linkDigit + 0..7): link n is Parsed.Links[n-1]. The marks must not
// be white space (\t to \r) or ESC.
const (
	linkOn    = '\x0e'
	linkOff   = '\x0f'
	linkDigit = '\x10' // to \x17
	maxLink   = 1 << 20
)

func isLinkDigit(c byte) bool { return c >= linkDigit && c < linkDigit+8 }

func isMark(c byte) bool { return (c >= '\x01' && c <= '\x08') || (c >= linkOn && c <= '\x19') }

// LinkOpen returns the mark that starts link n (from 1); "" for 0.
func LinkOpen(n int) string {
	if n <= 0 || n >= maxLink {
		return ""
	}
	var d []byte
	for ; n > 0; n /= 8 {
		d = append(d, linkDigit+byte(n%8))
	}
	b := []byte{linkOn}
	for i := len(d) - 1; i >= 0; i-- {
		b = append(b, d[i])
	}
	return string(b)
}

// HasLink reports whether styled text has the mark of a link.
func HasLink(s string) bool { return strings.IndexByte(s, linkOn) >= 0 }

// LinkClose returns the mark that ends a link; "" when none is open (n = 0).
func LinkClose(n int) string {
	if n == 0 {
		return ""
	}
	return string(rune(linkOff))
}

// linkAt reads the number after a linkOn at s[i]. It returns the number
// and the place of its last byte.
func linkAt(s string, i int) (n, last int) {
	for i+1 < len(s) && isLinkDigit(s[i+1]) {
		i++
		if n < maxLink {
			n = n*8 + int(s[i]-linkDigit)
		}
	}
	if n >= maxLink {
		n = 0
	}
	return n, i
}

// LinkAfter returns the link open after s, starting with link n (0 = none).
func LinkAfter(n int, s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case linkOn:
			n, i = linkAt(s, i)
		case linkOff:
			n = 0
		}
	}
	return n
}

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
	Link  int // the text is a link: its number, from 1 (Parsed.Links[Link-1]); 0 = no link
}

// StyleRuns splits a styled line into runs. A line starts unstyled and
// with no link.
func StyleRuns(s string) []Run {
	var out []Run
	var st Style
	link, start := 0, 0
	for i := 0; i < len(s); i++ {
		if !isMark(s[i]) {
			continue
		}
		if i > start {
			out = append(out, Run{s[start:i], st, link})
		}
		switch s[i] {
		case linkOn:
			link, i = linkAt(s, i)
		case linkOff:
			link = 0
		default:
			st = apply(st, s[i])
		}
		start = i + 1
	}
	if start < len(s) || len(out) == 0 {
		out = append(out, Run{s[start:], st, link})
	}
	return out
}
