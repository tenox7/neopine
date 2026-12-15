package term

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/text/unicode/norm"
)

// DEC Special Graphics: Unicode line drawing and symbols that the VT100
// character set has, and the byte that draws them once G1 is shifted in.
var decGraphics = map[rune]byte{
	'─': 'q', '━': 'q', '═': 'q', '╌': 'q', '┄': 'q', '╍': 'q',
	'│': 'x', '┃': 'x', '║': 'x', '╎': 'x', '┆': 'x',
	'┌': 'l', '┏': 'l', '╔': 'l', '╭': 'l', '╒': 'l', '╓': 'l',
	'┐': 'k', '┓': 'k', '╗': 'k', '╮': 'k', '╕': 'k', '╖': 'k',
	'└': 'm', '┗': 'm', '╚': 'm', '╰': 'm', '╘': 'm', '╙': 'm',
	'┘': 'j', '┛': 'j', '╝': 'j', '╯': 'j', '╛': 'j', '╜': 'j',
	'├': 't', '┣': 't', '╠': 't', '╞': 't', '╟': 't',
	'┤': 'u', '┫': 'u', '╣': 'u', '╡': 'u', '╢': 'u',
	'┬': 'w', '┳': 'w', '╦': 'w', '╤': 'w', '╥': 'w',
	'┴': 'v', '┻': 'v', '╩': 'v', '╧': 'v', '╨': 'v',
	'┼': 'n', '╋': 'n', '╬': 'n', '╪': 'n', '╫': 'n',
	'◆': '`', '♦': '`', '▒': 'a', '░': 'a', '▓': 'a', '█': 'a',
	'°': 'f', '±': 'g', '≤': 'y', '≥': 'z', 'π': '{', '≠': '|', '£': '}',
	'·': '~', '•': '~', '▔': 'o', '▁': 's', '⎺': 'o', '⎻': 'p', '⎼': 'r', '⎽': 's',
}

// asciiMap approximates common symbols with one ASCII character.
var asciiMap = map[rune]string{
	'“': `"`, '”': `"`, '„': `"`, '«': `"`, '»': `"`, '‘': "'", '’': "'", '‚': ",", '′': "'", '″': `"`,
	'–': "-", '—': "-", '―': "-", '‐': "-", '−': "-", '…': ".", ' ': " ", ' ': " ", ' ': " ",
	'→': ">", '⇒': ">", '←': "<", '⇐': "<", '↑': "^", '↓': "v", '↩': "<", '↪': ">", '▸': ">", '▶': ">", '◀': "<", '▾': "v", '▴': "^",
	'✓': "v", '✔': "v", '✗': "x", '✘': "x", '×': "x", '÷': "/", '★': "*", '☆': "*", '⭐': "*", '●': "*", '○': "o", '◉': "*", '◦': "o",
	'©': "c", '®': "R", '™': "T", '€': "E", '¢': "c", '¥': "Y", '§': "S", '¶': "P", '¿': "?", '¡': "!", '¦': "|",
	'ł': "l", 'Ł': "L", 'ø': "o", 'Ø': "O", 'đ': "d", 'Đ': "D", 'ß': "s", 'æ': "a", 'Æ': "A", 'œ': "o", 'Œ': "O",
	'þ': "p", 'Þ': "P", 'ð': "d", 'Ð': "D", 'ı': "i", 'ŋ': "n",
	'▌': "|", '▐': "|", '▀': "-", '▄': "_", '■': "#", '□': "#", '▪': "#", '▫': "#",
	'·': ".", '•': "*", '°': "o", '±': "+", '≤': "<", '≥': ">", '≠': "#", '£': "L", 'π': "p", '◆': "*", '♦': "*",
}

// ToASCII approximates s with printable ASCII, keeping its display width:
// accents are dropped, symbols approximated, other characters shown as '?'.
// Line drawing is kept (the VT filter draws it with DEC graphics) unless
// boxes is false.
func ToASCII(s string, boxes bool) string { return ASCII.Text(s, boxes) }

func asciiCluster(cl string, w int, boxes bool) string {
	if isASCII(cl) {
		return cl // also CR LF, one cluster of width 0
	}
	r, size := utf8.DecodeRuneInString(cl)
	if w <= 0 {
		return ""
	}
	if _, ok := decGraphics[r]; ok && boxes && size == len(cl) {
		return cl
	}
	if a, ok := asciiMap[r]; ok {
		return padTo(a, w)
	}
	// Without line drawing, boxes become ASCII art.
	if d, ok := decGraphics[r]; ok {
		switch d {
		case 'l', 'k', 'm', 'j', 't', 'u', 'w', 'v', 'n':
			return padTo("+", w)
		case 'q':
			return padTo("-", w)
		case 'x':
			return padTo("|", w)
		}
		return padTo("#", w)
	}
	// Strip accents: decompose and keep the ASCII base letter.
	var base strings.Builder
	for _, x := range norm.NFD.String(cl) {
		if x < 0x80 && unicode.IsPrint(x) {
			base.WriteRune(x)
		}
	}
	if base.Len() > 0 {
		return padTo(base.String(), w)
	}
	return strings.Repeat("?", w)
}

func padTo(s string, w int) string {
	if len(s) >= w {
		return s[:w]
	}
	return s + strings.Repeat(" ", w-len(s))
}

// VTWriter filters the UI's output for a terminal without UTF-8.
//
// For a real DEC VT terminal (VT100 and later) it sends 7-bit ASCII (or
// the 8-bit Charset), DEC Special Graphics for line drawing (shifted in
// with SO/SI, G1 designated at start), only the SGR attributes a VT has
// (bold, underline, blink, reverse), and no sequences a VT does not know
// (OSC titles and hyperlinks, mouse and paste modes, synchronized output,
// kitty keyboard, color queries). Unknown sequences could print garbage on
// a VT100, so they are dropped rather than passed through.
//
// With Pass set it changes only the text, for a terminal emulator that
// knows the sequences but not UTF-8.
type VTWriter struct {
	mu    sync.Mutex
	w     io.Writer
	out   bytes.Buffer
	text  bytes.Buffer // printable run awaiting translation
	seq   bytes.Buffer // escape sequence being parsed
	st    int
	g1    bool    // SO is in effect
	attr  vtAttrs // current attributes
	saved vtAttrs // saved by DECSC (ESC 7)
	// Boxes false draws line drawing with ASCII (+-|) instead of DEC graphics.
	Boxes bool
	// Charset is the terminal's character set; nil is 7-bit ASCII here.
	Charset *Charset
	// Pass sends escape sequences unchanged.
	Pass bool
}

// vtAttrs are the SGR attributes a VT has.
type vtAttrs struct{ bold, under, blink, rev bool }

// Parser states. They follow the DEC parser (vt100.net/emu/dec_ansi_parser):
// ESC starts a new sequence in any state, CAN and SUB cancel any
// sequence, and C0 controls inside a sequence run at once.
const (
	stGround = iota
	stEsc
	stEscInter
	stCSI
	stCSIIgnore // a bad byte in a CSI: skip to its final byte
	stString    // OSC, DCS, APC, PM, SOS: skip until ST (or BEL)
)

// maxSeq is the longest control sequence kept; a longer one is dropped.
const maxSeq = 256

// NewVTWriter wraps w for a VT terminal.
func NewVTWriter(w io.Writer) *VTWriter { return &VTWriter{w: w, Boxes: true} }

// NewCharsetWriter wraps w for a terminal emulator whose character set is
// cs: only the text changes.
func NewCharsetWriter(w io.Writer, cs *Charset) *VTWriter {
	return &VTWriter{w: w, Charset: cs, Pass: true}
}

// Fd returns the descriptor of the wrapped terminal, so the UI library
// still sees a TTY (for its size and raw mode) behind the filter.
func (v *VTWriter) Fd() uintptr {
	if f, ok := v.w.(interface{ Fd() uintptr }); ok {
		return f.Fd()
	}
	return ^uintptr(0)
}

// Read is not used; it exists to make VTWriter a terminal file.
func (v *VTWriter) Read([]byte) (int, error) { return 0, io.EOF }

// Close does nothing: the terminal stays open.
func (v *VTWriter) Close() error { return nil }

// Init returns the bytes that set the terminal up: 7-bit controls, G1 =
// DEC Special Graphics, G0 = ASCII, SI.
func (v *VTWriter) Init() string { return "\x1b F\x1b(B\x1b)0\x0f" }

// Resume sets the terminal up again after another program used it (an
// editor, a shell command), and the filter's state to match: that program
// may have left SO, attributes or G1 changed.
func (v *VTWriter) Resume() error {
	if v.Pass {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.g1, v.attr, v.saved, v.st = false, vtAttrs{}, vtAttrs{}, stGround
	v.seq.Reset()
	_, err := io.WriteString(v.w, v.Init()+"\x1b[0m")
	return err
}

// Reset returns the bytes that leave the terminal clean on exit.
func (v *VTWriter) Reset() string { return "\x0f\x1b[0m\x1b[?25h" }

// Write implements io.Writer.
func (v *VTWriter) Write(p []byte) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range p {
		v.step(c)
	}
	// A character cut by the end of this write waits for the next one.
	t := v.text.Bytes()
	cut := len(t)
	for i := len(t) - 1; i >= 0 && i >= len(t)-utf8.UTFMax; i-- {
		if utf8.RuneStart(t[i]) {
			if !utf8.FullRune(t[i:]) {
				cut = i
			}
			break
		}
	}
	held := append([]byte(nil), t[cut:]...)
	v.text.Truncate(cut)
	v.flushText()
	v.text.Write(held)
	if v.g1 {
		v.out.WriteByte(0x0f) // always end a write in G0
		v.g1 = false
	}
	n, err := v.w.Write(v.out.Bytes())
	if err == nil && n < v.out.Len() {
		err = io.ErrShortWrite
	}
	v.out.Reset()
	return len(p), err
}

// step runs one byte through the parser. In VT mode it keeps only what a
// VT knows; with Pass it sends every byte of a sequence as it is.
func (v *VTWriter) step(c byte) {
	switch c {
	case 0x1b: // a new sequence, in any state
		v.flushText()
		v.raw(c)
		v.seq.Reset()
		v.st = stEsc
		return
	case 0x18, 0x1a: // CAN, SUB: cancel the sequence
		v.flushText()
		v.raw(c)
		v.st = stGround
		return
	}
	printable := c >= 0x20 && c != 0x7f
	switch v.st {
	case stGround:
		if printable {
			v.text.WriteByte(c)
			return
		}
		v.flushText()
		v.control(c)
	case stString:
		switch {
		case c == 0x07:
			v.flushText()
			v.raw(c)
			v.st = stGround
		case printable && v.Pass:
			// A title is text too: in the charset, and a UTF-8 byte
			// such as 0x9c (ST on 8-bit terminals) cannot end it early.
			v.text.WriteByte(c)
		default:
			v.flushText()
			v.raw(c)
		}
	default:
		switch {
		case c < 0x20:
			v.control(c)
		case c == 0x7f:
			v.raw(c)
		default:
			v.seqByte(c)
		}
	}
}

// raw sends a byte of a sequence in pass mode; the VT filter drops it.
func (v *VTWriter) raw(c byte) {
	if v.Pass {
		v.out.WriteByte(c)
	}
}

// control runs a C0 control. The VT filter keeps the ones that move the
// cursor or ring.
func (v *VTWriter) control(c byte) {
	if v.Pass {
		v.out.WriteByte(c)
		return
	}
	switch c {
	case '\r', '\n', '\b', '\t', '\a':
		v.shiftIn()
		v.out.WriteByte(c)
	}
}

// seqByte takes a byte (0x20 and up, not DEL) of an escape or control
// sequence.
func (v *VTWriter) seqByte(c byte) {
	switch v.st {
	case stEsc, stEscInter:
		if c >= 0x80 { // not a sequence: the byte is text
			v.st = stGround
			v.text.WriteByte(c)
			return
		}
		v.raw(c)
		v.seq.WriteByte(c)
		switch {
		case c <= 0x2f:
			v.st = stEscInter
		case v.st == stEscInter:
			// Charset designations are ours to manage; drop the rest too
			// except S7C1T.
			if !v.Pass && v.seq.String() == " F" {
				v.out.WriteString("\x1b F")
			}
			v.st = stGround
		case c == '[':
			v.st = stCSI
		case c == ']' || c == 'P' || c == '_' || c == '^' || c == 'X':
			v.st = stString
		default:
			if !v.Pass {
				v.escFinal(c)
			}
			v.st = stGround
		}
	case stCSI:
		v.raw(c)
		switch {
		case c >= 0x80 || v.seq.Len() >= maxSeq:
			v.st = stCSIIgnore
		case c >= 0x40:
			v.seq.WriteByte(c)
			if !v.Pass {
				v.csi(v.seq.String()[1:]) // without the '['
			}
			v.st = stGround
		default:
			v.seq.WriteByte(c)
		}
	case stCSIIgnore:
		v.raw(c)
		if c >= 0x40 && c < 0x80 {
			v.st = stGround
		}
	}
}

func (v *VTWriter) escFinal(c byte) {
	switch c {
	case '7': // DECSC saves the shift state and attributes too
		v.shiftIn()
		v.saved = v.attr
	case '8': // DECRC: G0 again (saved above), the saved attributes
		v.g1 = false
		v.attr = v.saved
	case 'c': // RIS resets all: set the terminal up again after it
		v.g1, v.attr, v.saved = false, vtAttrs{}, vtAttrs{}
	case 'M', 'D', 'E', '=', '>':
	default:
		return
	}
	v.out.WriteByte(0x1b)
	v.out.WriteByte(c)
	if c == 'c' {
		v.out.WriteString(v.Init())
	}
}

// csi handles a complete control sequence (body is params + final).
func (v *VTWriter) csi(body string) {
	final := body[len(body)-1]
	params := body[:len(body)-1]
	if params != "" && (params[0] == '?' || params[0] == '>' || params[0] == '=' || params[0] == '<') {
		if params[0] != '?' || (final != 'h' && final != 'l') {
			return
		}
		var keep []string
		for _, p := range strings.Split(params[1:], ";") {
			if p == "25" || p == "7" || p == "6" {
				keep = append(keep, p)
			}
		}
		if len(keep) > 0 {
			v.out.WriteString("\x1b[?" + strings.Join(keep, ";") + string(final))
		}
		return
	}
	if strings.ContainsAny(params, " !\"#$%&'()*+,-./") {
		return // intermediates: DECSCUSR, DECRQM... not for a VT100
	}
	switch final {
	case 'm':
		v.sgr(params)
	case 'A', 'B', 'C', 'D', 'H', 'f', 'J', 'K', 'r', 'L', 'M', 'P', '@':
		v.out.WriteString("\x1b[" + body)
	case 'h', 'l':
		if params == "4" || params == "20" {
			v.out.WriteString("\x1b[" + body)
		}
	}
}

// sgr keeps the VT attributes and always sends an absolute state, because
// the VT100 has no "attribute off" codes.
func (v *VTWriter) sgr(params string) {
	if params == "" {
		params = "0"
	}
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		n, _ := strconv.Atoi(strings.SplitN(ps[i], ":", 2)[0])
		switch n {
		case 0:
			v.attr = vtAttrs{}
		case 1:
			v.attr.bold = true
		case 4:
			v.attr.under = true
		case 5, 6:
			v.attr.blink = true
		case 7:
			v.attr.rev = true
		case 21, 22:
			v.attr.bold = false
		case 24:
			v.attr.under = false
		case 25:
			v.attr.blink = false
		case 27:
			v.attr.rev = false
		case 38, 48, 58: // extended colors: skip their arguments
			if i+1 < len(ps) {
				switch ps[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		}
	}
	s := "\x1b[0"
	if v.attr.bold {
		s += ";1"
	}
	if v.attr.under {
		s += ";4"
	}
	if v.attr.blink {
		s += ";5"
	}
	if v.attr.rev {
		s += ";7"
	}
	v.out.WriteString(s + "m")
}

func (v *VTWriter) shiftIn() {
	if v.g1 {
		v.out.WriteByte(0x0f)
		v.g1 = false
	}
}

// flushText translates the pending printable run.
func (v *VTWriter) flushText() {
	if v.text.Len() == 0 {
		return
	}
	s := v.text.String()
	v.text.Reset()
	if isASCII(s) { // the text holds no controls
		v.shiftIn()
		v.out.WriteString(s)
		return
	}
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cl := g.Str()
		r, size := utf8.DecodeRuneInString(cl)
		if size == len(cl) && r >= 0x20 && r < 0x7f {
			v.shiftIn()
			v.out.WriteByte(byte(r))
			continue
		}
		if b, ok := v.Charset.byteFor(cl); ok && g.Width() > 0 {
			v.shiftIn()
			v.out.WriteByte(b)
			v.out.WriteString(strings.Repeat(" ", g.Width()-1))
			continue
		}
		if d, ok := decGraphics[r]; ok && size == len(cl) && v.Boxes {
			if !v.g1 {
				v.out.WriteByte(0x0e)
				v.g1 = true
			}
			v.out.WriteByte(d)
			continue
		}
		v.shiftIn()
		v.out.WriteString(asciiCluster(cl, g.Width(), false))
	}
}
