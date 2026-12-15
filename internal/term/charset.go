package term

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	xterm "golang.org/x/term"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

// Charset is a terminal character set other than UTF-8: 7-bit ASCII or
// an 8-bit set such as ISO 8859-1. A nil *Charset means UTF-8.
type Charset struct {
	Name string
	cm   *charmap.Charmap // nil: 7-bit ASCII
}

// ASCII is 7-bit US-ASCII.
var ASCII = &Charset{Name: "ascii"}

var charsets = map[string]*Charset{}

func init() {
	for _, e := range charmap.All {
		cm, ok := e.(*charmap.Charmap)
		if !ok {
			continue
		}
		key := charsetKey(cm.String())
		switch key {
		case "cp037", "cp1047", "cp1140", "xuserdefined": // EBCDIC, not for terminals
			continue
		}
		charsets[key] = &Charset{Name: strings.ToLower(cm.String()), cm: cm}
	}
}

// charsetKey reduces a charset name to a lookup key: "ISO8859-2",
// "iso_8859-2" and "latin2" all give "iso88592".
func charsetKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	k := b.String()
	for _, p := range [][2]string{{"ibmcodepage", "cp"}, {"windowscodepage", "cp"}, {"windows", "cp"}, {"ibm", "cp"}} {
		if strings.HasPrefix(k, p[0]) {
			return p[1] + strings.TrimPrefix(k, p[0])
		}
	}
	latin := map[string]string{"1": "1", "2": "2", "3": "3", "4": "4", "5": "9", "6": "10", "7": "13", "8": "14", "9": "15", "10": "16"}
	if n, ok := strings.CutPrefix(k, "latin"); ok && latin[n] != "" {
		return "iso8859" + latin[n]
	}
	switch k {
	case "mac", "macroman":
		return "macintosh"
	case "c", "posix", "usascii", "ansix341968", "646", "iso646us":
		return "ascii"
	}
	return k
}

// LookupCharset finds a charset by name: utf-8 (nil), ascii, latin1,
// iso-8859-2, koi8-r, cp437, windows-1250 and so on.
func LookupCharset(name string) (*Charset, error) {
	switch k := charsetKey(name); k {
	case "", "utf8", "auto":
		return nil, nil
	case "ascii":
		return ASCII, nil
	default:
		if c := charsets[k]; c != nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("unknown charset %q (try ascii, latin1, iso-8859-2, koi8-r, cp437, utf-8)", name)
}

// LocaleCodeset returns the character set the locale (LC_ALL, LC_CTYPE,
// LANG) names: "UTF-8", "ISO8859-1", "ascii" for C and POSIX, or "" when
// no locale is set or it names no codeset.
func LocaleCodeset() string { return localeCodeset(os.Getenv) }

func localeCodeset(getenv func(string) string) string {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		v := getenv(k)
		if v == "" {
			continue
		}
		if v == "C" || v == "POSIX" {
			return "ascii"
		}
		if i := strings.IndexByte(v, '@'); i >= 0 {
			v = v[:i]
		}
		if i := strings.IndexByte(v, '.'); i >= 0 {
			return v[i+1:]
		}
		if k := charsetKey(v); k == "utf8" {
			return v // macOS sets LC_CTYPE=UTF-8
		}
		return ""
	}
	return ""
}

// EightBit reports whether the charset uses bytes above 127.
func (c *Charset) EightBit() bool { return c != nil && c.cm != nil }

// byteFor returns the byte that shows a grapheme cluster in the charset.
func (c *Charset) byteFor(cl string) (byte, bool) {
	if c == nil || c.cm == nil {
		return 0, false
	}
	s := norm.NFC.String(cl)
	r, size := utf8.DecodeRuneInString(s)
	if size != len(s) || r < 0xa0 {
		return 0, false
	}
	b, ok := c.cm.EncodeRune(r)
	return b, ok && b >= 0x80 // some code pages map symbols onto controls
}

// Text keeps the characters of s that the charset has and approximates
// the others with ASCII, keeping the display width. Line drawing stays
// when boxes is true: the VT filter draws it with DEC graphics.
func (c *Charset) Text(s string, boxes bool) string {
	if isASCII(s) {
		return s
	}
	var b strings.Builder
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cl, w := g.Str(), g.Width()
		if x, ok := c.byteFor(cl); ok && w > 0 {
			b.WriteRune(c.cm.DecodeByte(x))
			b.WriteString(strings.Repeat(" ", w-1))
			continue
		}
		b.WriteString(asciiCluster(cl, w, boxes))
	}
	return b.String()
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Input reads keys from a terminal that sends an 8-bit charset and turns
// them into UTF-8. It is a terminal file, so the UI still sets raw mode
// and can stop a read.
type Input struct {
	f   *os.File
	cs  *Charset
	buf []byte
}

// NewInput wraps a terminal.
func NewInput(f *os.File, cs *Charset) *Input { return &Input{f: f, cs: cs} }

// Read does one read of the terminal, so that it never holds bytes back
// (the reader waits for the terminal to be ready, not for this buffer).
// p must hold at least 3 bytes, the UTF-8 of one key byte; a smaller p
// gives io.ErrShortBuffer and reads nothing.
func (in *Input) Read(p []byte) (int, error) {
	if !in.cs.EightBit() {
		return in.f.Read(p)
	}
	if len(p) < 3 {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.ErrShortBuffer
	}
	n := len(p) / 3 // a byte gives at most 3 bytes of UTF-8
	if cap(in.buf) < n {
		in.buf = make([]byte, n)
	}
	m, err := in.f.Read(in.buf[:n])
	out := p[:0]
	for _, b := range in.buf[:m] {
		r := in.cs.cm.DecodeByte(b)
		if b < 0x80 || r >= 0x80 && r < 0xa0 { // ASCII, or a C1 control
			out = append(out, b)
			continue
		}
		out = utf8.AppendRune(out, r)
	}
	return len(out), err
}

func (in *Input) Write(p []byte) (int, error) { return in.f.Write(p) }
func (in *Input) Close() error                { return nil }
func (in *Input) Fd() uintptr                 { return in.f.Fd() }
func (in *Input) Name() string                { return in.f.Name() }

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool { return xterm.IsTerminal(int(f.Fd())) }
