package rtf

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/codepage"
)

// Limits against hostile RTF.
const (
	maxDepth = 256 // groups inside groups; deeper ones are not text
	maxFonts = 1024
)

// HTML returns the HTML document that Outlook wrapped in RTF (the
// \fromhtml1 form of MS-OXRTFEX), as UTF-8. ok is false when the RTF is
// not such a wrapper.
func HTML(doc []byte) (html string, ok bool) {
	if !bytes.Contains(doc[:min(len(doc), 8192)], []byte(`\fromhtml`)) {
		return "", false
	}
	r := reader{src: doc, html: true}
	r.run()
	if !r.fromHTML {
		return "", false
	}
	return r.out.String(), true
}

// Text returns the text of an RTF document, without its formatting, as
// UTF-8 with LF line ends.
func Text(doc []byte) string {
	r := reader{src: doc}
	r.run()
	return strings.TrimRight(r.out.String(), "\n") + "\n"
}

// Is reports whether b starts as an RTF document.
func Is(b []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(b, " \t\r\n"), []byte(`{\rtf`))
}

// group is the state that a { saves and a } gives back.
type group struct {
	skip    bool // a destination that is not text (font table, picture, ...)
	fonttbl bool // in the font table
	tag     bool // in \*\htmltag: a piece of the HTML document
	hidden  bool // after \htmlrtf: RTF for readers that do not know the wrapper
	star    bool // \* came: the next control word names a destination
	uc      int  // bytes that stand in for a \u character
	cp      int  // code page of 8-bit text
}

type reader struct {
	src  []byte
	pos  int
	html bool // take the HTML out of the wrapper

	out      strings.Builder
	pend     []byte // 8-bit text that waits for its code page
	pendCP   int
	skipN    int  // stand-in bytes to drop after \u
	hi       rune // a high surrogate that waits for its low half
	fromHTML bool

	cur   group
	stack []group
	deep  int // groups past maxDepth

	defCP int
	deff  int
	font  int // the font the font table defines now
	fonts map[int]int
}

func (r *reader) run() {
	r.defCP = 1252
	r.cur = group{uc: 1, cp: 0}
	for r.pos < len(r.src) {
		switch c := r.src[r.pos]; c {
		case '{':
			r.pos++
			r.flush()
			r.skipN = 0
			r.cur.star = false
			if len(r.stack) >= maxDepth {
				r.deep++
				continue
			}
			r.stack = append(r.stack, r.cur)
		case '}':
			r.pos++
			r.flush()
			r.skipN = 0
			switch {
			case r.deep > 0:
				r.deep--
			case len(r.stack) > 0:
				r.cur = r.stack[len(r.stack)-1]
				r.stack = r.stack[:len(r.stack)-1]
			}
		case '\\':
			r.control()
		case '\r', '\n':
			r.pos++
		default:
			j := r.pos
			for j < len(r.src) && !special(r.src[j]) {
				j++
			}
			r.text(r.src[r.pos:j])
			r.pos = j
		}
	}
	r.flush()
}

func special(c byte) bool {
	return c == '{' || c == '}' || c == '\\' || c == '\r' || c == '\n'
}

// shown reports whether text at this place is a part of the result.
func (r *reader) shown() bool {
	switch {
	case r.cur.skip || r.deep > 0:
		return false
	case r.html:
		return r.cur.tag || !r.cur.hidden
	}
	return true
}

func (r *reader) cp() int {
	if r.cur.cp != 0 {
		return r.cur.cp
	}
	return r.defCP
}

// text takes bytes of text as they are in the document.
func (r *reader) text(b []byte) {
	r.cur.star = false
	if r.skipN > 0 {
		n := min(r.skipN, len(b))
		b = b[n:]
		r.skipN -= n
	}
	if len(b) == 0 || !r.shown() {
		return
	}
	r.hi = 0
	if cp := r.cp(); len(r.pend) > 0 && cp != r.pendCP {
		r.flush()
	}
	r.pendCP = r.cp()
	r.pend = append(r.pend, b...)
}

// char adds one character.
func (r *reader) char(c rune) {
	r.flush()
	if !r.shown() {
		return
	}
	if !utf8.ValidRune(c) {
		c = utf8.RuneError
	}
	r.out.WriteRune(c)
}

func (r *reader) str(s string) {
	r.flush()
	if r.shown() {
		r.out.WriteString(s)
	}
}

func (r *reader) flush() {
	if len(r.pend) == 0 {
		return
	}
	r.out.WriteString(codepage.Decode(r.pendCP, r.pend))
	r.pend = r.pend[:0]
}

func letter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func digit(c byte) bool  { return c >= '0' && c <= '9' }

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// control reads what a backslash starts: a control word (\par, \uc1)
// or a control symbol (\', \~, \{).
func (r *reader) control() {
	r.pos++
	if r.pos >= len(r.src) {
		return
	}
	c := r.src[r.pos]
	if letter(c) {
		j := r.pos
		for j < len(r.src) && letter(r.src[j]) && j-r.pos < 32 {
			j++
		}
		word := string(r.src[r.pos:j])
		n, has, neg := 0, false, false
		if j+1 < len(r.src) && r.src[j] == '-' && digit(r.src[j+1]) {
			neg = true
			j++
		}
		for k := 0; j < len(r.src) && digit(r.src[j]) && k < 9; k++ {
			n = n*10 + int(r.src[j]-'0')
			has = true
			j++
		}
		if neg {
			n = -n
		}
		if j < len(r.src) && r.src[j] == ' ' {
			j++
		}
		r.pos = j
		r.word(word, n, has)
		return
	}
	r.pos++
	switch c {
	case '\'':
		if r.pos+2 > len(r.src) {
			r.pos = len(r.src)
			return
		}
		h, ok1 := unhex(r.src[r.pos])
		l, ok2 := unhex(r.src[r.pos+1])
		if !ok1 || !ok2 {
			return
		}
		r.pos += 2
		r.text([]byte{h<<4 | l})
	case '*':
		r.cur.star = true
	case '{', '}', '\\':
		r.text([]byte{c})
	case '~':
		r.char(0xA0)
	case '_':
		r.char(0x2011)
	case '-':
		r.char(0xAD)
	case '\r', '\n':
		r.newline()
	}
}

func (r *reader) newline() {
	if r.html {
		r.str("\r\n")
		return
	}
	r.str("\n")
}

// notText are the destinations of RTF whose content is not text of the
// document.
var notText = map[string]bool{
	"colortbl": true, "stylesheet": true, "info": true, "pict": true, "object": true,
	"header": true, "headerl": true, "headerr": true, "headerf": true,
	"footer": true, "footerl": true, "footerr": true, "footerf": true,
	"footnote": true, "annotation": true, "themedata": true, "colorschememapping": true,
	"datastore": true, "latentstyles": true, "listtable": true, "listoverridetable": true,
	"rsidtbl": true, "generator": true, "xmlnstbl": true, "fldinst": true, "filetbl": true,
	"revtbl": true, "template": true, "nonshppict": true, "shpinst": true,
	"bkmkstart": true, "bkmkend": true, "mhtmltag": true, "pgdsctbl": true,
}

// marks are the control words that stand for one character.
var marks = map[string]rune{
	"tab": '\t', "lquote": 0x2018, "rquote": 0x2019, "ldblquote": 0x201C, "rdblquote": 0x201D,
	"bullet": 0x2022, "endash": 0x2013, "emdash": 0x2014,
	"emspace": ' ', "enspace": ' ', "qmspace": ' ', "cell": '\t',
}

func (r *reader) word(w string, n int, has bool) {
	star := r.cur.star
	r.cur.star = false
	if c, ok := marks[w]; ok {
		r.char(c)
		return
	}
	switch w {
	case "fromhtml":
		if !has || n != 0 {
			r.fromHTML = true
		}
	case "htmltag":
		r.flush()
		if r.html && star {
			r.cur.tag = true
			return
		}
		r.cur.skip = true
	case "htmlrtf":
		r.flush()
		r.cur.hidden = !has || n != 0
	case "ansicpg":
		if n > 0 {
			r.defCP = n
		}
	case "fonttbl":
		r.flush()
		r.cur.skip, r.cur.fonttbl = true, true
	case "f":
		if r.cur.fonttbl {
			r.font = n
			return
		}
		r.flush()
		r.cur.cp = r.fonts[n]
	case "fcharset":
		// Charset 1 is "default" and 2 is "symbol": the document's own page.
		if cp := codepage.OfCharset(n); r.cur.fonttbl && cp != 0 {
			r.setFont(cp)
		}
	case "cpg":
		if r.cur.fonttbl && n > 0 {
			r.setFont(n)
		}
	case "deff":
		r.deff = n
	case "plain":
		r.flush()
		r.cur.cp = r.fonts[r.deff]
	case "uc":
		r.cur.uc = max(0, min(n, 16))
	case "u":
		r.unicode(n)
		r.skipN = r.cur.uc
	case "bin":
		if n > 0 {
			r.pos = min(len(r.src), r.pos+n)
		}
	case "par", "line", "sect", "page", "row":
		r.newline()
	default:
		if star || notText[w] {
			r.flush()
			r.cur.skip = true
		}
	}
}

func (r *reader) setFont(cp int) {
	if r.fonts == nil {
		r.fonts = map[int]int{}
	}
	if _, ok := r.fonts[r.font]; !ok && len(r.fonts) >= maxFonts {
		return
	}
	r.fonts[r.font] = cp
}

// unicode takes the number of \uN: a UTF-16 unit, negative when it is
// over 32767.
func (r *reader) unicode(n int) {
	if n < 0 {
		n += 65536
	}
	c := rune(n)
	switch {
	case c >= 0xD800 && c < 0xDC00:
		r.flush()
		r.hi = c
		return
	case c >= 0xDC00 && c < 0xE000:
		if r.hi == 0 {
			r.char(utf8.RuneError)
			return
		}
		c = 0x10000 + (r.hi-0xD800)<<10 + (c - 0xDC00)
	}
	r.hi = 0
	r.char(c)
}
