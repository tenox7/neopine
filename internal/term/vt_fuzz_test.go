package term

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// fuzzCharsets lists every charset the filters can get: nil (UTF-8 for
// Text, 7-bit for the VT filter), ASCII, then each 8-bit set by name.
func fuzzCharsets() []*Charset {
	keys := make([]string, 0, len(charsets))
	for k := range charsets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []*Charset{nil, ASCII}
	for _, k := range keys {
		out = append(out, charsets[k])
	}
	return out
}

var fuzzCS = fuzzCharsets()

// vtSeeds are the start of every writer corpus.
var vtSeeds = []string{
	"",
	"plain ASCII text\r\n",
	"gęśla", "ś─", "Zażółć gęślą jaźń", "\xc5", "\xc5\x9b\x9b", "\x9b31m", "\xff\xfe\x80",
	"\x1b]0;title\x07\x1b[?1049h\x1b[?25l\x1b[1;38;2;1;2;3m┌─┐\x1b[22mé漢\x1b[7mok\x1b[27m\x1b[3b\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\",
	"\x1b[38;2;1;2;3mCaf\xc3\xa9 ─\x1b]0;tytuł\x07🚀",
	"\x1b]2;NeoPine - Мусор\x07", // 0x9c inside a title
	"\x1b[99999999999999999999m", "\x1b[-1m", "\x1b[;;m", "\x1b[38;5m", "\x1b[38:2:1:2:3m", "\x1b[4:3m",
	"\x1b[1x;2mX", "\x1b[?25;1049;7h", "\x1b[>4;2m", "\x1b[ q", "\x1b[4h", "\x1b[=5h", "\x1b[?2026$p",
	"\x1bP1;2q#0;2;0;0;0~~\x1b\\", "\x1b_Ga=T,f=100;AAAA\x1b\\", "\x1b^pm\x1b\\", "\x1bXsos\x1b\\",
	"\x1b", "\x1b[", "\x1b]", "\x1b]0;unterminated", "\x1b(", "\x1b[1;",
	"\x1b\x1b[1mX", "\x1b[1\x1b[7mX", "\x1b]0;t\x1b[7mX", "\x1b(\x1b[7mX", "\x1bP\x1b[7mX",
	"\x1b[1\nA", "\x1b[\xc3\xa9A", "\x1b\xc3\xa9", "\x1b(\xc3\xa9", "\x1b[1\x7fA",
	"\x1b[1\x18X", "\x1b]0;t\x18X", "\x1b[1\x1aX", "\x18\x1a",
	"─\x1b7x\x1b8y", "\x1b7─\x1b8y", "\x1b[7m\x1b7\x1b[0m\x1b8\x1b[1mX", "─\x1bc─x",
	"\x1b#8", "\x1b F", "\x1b(B\x1b)0\x0e\x0f", "\x1b7\x1b8\x1bM\x1bD\x1bE\x1b=\x1b>\x1bc",
	"👨\u200d👩\u200d👧 e\u0301 🇵🇱 1\ufe0f\u20e3 ☺\ufe0f 漢字 עברית مرحبا กำ",
	"┌─┬─┐│╔═╗║╚╝◆▒°±≤≥π≠£·•", "─\u0301", "\u0301", "\u200d\u200b\u00ad",
	"a\x00b\x7fc\x0e\x0f\x07\b\t\r\n",
	"\r\n\u0301é\r\n",
}

// vtShow turns VT output into what the screen shows, so two outputs
// that differ only in where SO and SI are compare equal. SO and SI go,
// bytes drawn from G1 become U+E000+byte, sequences stay as they are.
// DECSC (ESC 7) saves the shift state, DECRC (ESC 8) brings it back,
// RIS (ESC c) resets it.
func vtShow(b []byte) string {
	var sb strings.Builder
	g1, saved := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == 0x0e:
			g1 = true
		case c == 0x0f:
			g1 = false
		case c == 0x1b:
			j := i + 1
			if j < len(b) && b[j] == '[' {
				for j++; j < len(b) && (b[j] < 0x40 || b[j] > 0x7e); j++ {
				}
			} else {
				for ; j < len(b) && b[j] >= 0x20 && b[j] <= 0x2f; j++ {
				}
			}
			j = min(j+1, len(b))
			switch string(b[i:j]) {
			case "\x1b7":
				saved = g1
			case "\x1b8":
				g1 = saved
			case "\x1bc":
				g1, saved = false, false
			}
			sb.Write(b[i:j])
			i = j - 1
		case g1 && c >= 0x5f && c <= 0x7e:
			sb.WriteRune(0xe000 + rune(c))
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// cutsOK marks where a write may be cut: anywhere but inside a grapheme
// cluster after its first rune. A cut there splits the cluster in two
// on screen too; the writer cannot wait for the rest (it would hold the
// last character of a frame).
func cutsOK(data []byte) []bool {
	ok := make([]bool, len(data)+1)
	for i := range ok {
		ok[i] = true
	}
	s := string(data)
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		from, to := g.Positions()
		_, size := utf8.DecodeRuneInString(s[from:to])
		for i := from + size; i < to; i++ {
			ok[i] = false
		}
	}
	return ok
}

// cutWrites writes data in pieces cut at places seed picks.
func cutWrites(t *testing.T, w io.Writer, data []byte, seed int64) {
	t.Helper()
	ok := cutsOK(data)
	rng := rand.New(rand.NewSource(seed))
	for len(data) > 0 {
		n := 1 + rng.Intn(len(data))
		if rng.Intn(4) == 0 {
			n = 1 // byte by byte now and then
		}
		for n < len(data) && !ok[n] {
			n++
		}
		if m, err := w.Write(data[:n]); m != n || err != nil {
			t.Fatalf("Write(%q) = %d, %v", data[:n], m, err)
		}
		data = data[n:]
		ok = ok[n:]
	}
}

func newFuzzVT(out io.Writer, cs *Charset, boxes, pass bool) *VTWriter {
	if pass {
		return NewCharsetWriter(out, cs)
	}
	v := NewVTWriter(out)
	v.Charset = cs
	v.Boxes = boxes
	return v
}

// checkBytes fails when the writer sent a byte the terminal's charset
// does not have. Only text is checked when text is true (pass mode keeps
// the bytes of sequences).
func checkBytes(t *testing.T, cs *Charset, out []byte) {
	t.Helper()
	for i, b := range out {
		if b < 0x80 {
			continue
		}
		if !cs.EightBit() {
			t.Fatalf("8-bit byte %#x at %d for %v: %q", b, i, csName(cs), out)
		}
		if r := cs.cm.DecodeByte(b); r < 0xa0 || r == utf8.RuneError {
			t.Fatalf("byte %#x (%U) at %d is not a character of %s: %q", b, r, i, cs.Name, out)
		}
	}
}

func csName(cs *Charset) string {
	if cs == nil {
		return "nil"
	}
	return cs.Name
}

// textOnly reports whether data has no byte that starts or ends a
// sequence (ESC, CAN, SUB).
func textOnly(data []byte) bool {
	return bytes.IndexAny(data, "\x1b\x18\x1a") < 0
}

// textWant is what a writer sends for text-only data: each run between
// controls as cs.Text gives it, in the charset's bytes; keep says which
// controls stay.
func textWant(cs *Charset, data []byte, keep func(c byte) bool) []byte {
	conv := cs
	if conv == nil {
		conv = ASCII
	}
	var out []byte
	run := 0
	flush := func(end int) {
		if end > run {
			for _, r := range conv.Text(string(data[run:end]), false) {
				if r < 0x80 {
					out = append(out, byte(r))
				} else if b, ok := conv.cm.EncodeRune(r); ok {
					out = append(out, b)
				} else {
					out = append(out, '!') // not in the charset: fails the compare
				}
			}
		}
	}
	for i, c := range data {
		if c < 0x20 || c == 0x7f {
			flush(i)
			run = i + 1
			if keep(c) {
				out = append(out, c)
			}
		}
	}
	flush(len(data))
	return out
}

// clusterWidth sums the widths of the grapheme clusters of s, as the
// filters see them. uniseg.StringWidth can differ: for "0", U+1FC8F,
// U+11A5F, "0" it counts 3, its own Graphemes 4 (as x/ansi does).
func clusterWidth(s string) int {
	n := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		n += g.Width()
	}
	return n
}

// columns counts the cells VT output fills: printable bytes, not SO, SI
// or sequences.
func columns(b []byte) int {
	n := 0
	for _, r := range vtShow(b) {
		if r >= 0x20 && r != 0x7f {
			n++
		}
	}
	return n
}

// checkResync: after any data, ESC starts a new sequence and CAN ends
// the one going on; the text after them comes out translated.
func checkResync(t *testing.T, data []byte, mk func(io.Writer) io.Writer, cs *Charset, pass bool) {
	t.Helper()
	text := textWant(cs, []byte("oké"), func(byte) bool { return true })
	for _, tail := range []string{"\x1b[0m", "\x18"} {
		var out bytes.Buffer
		w := mk(&out)
		w.Write(data)
		out.Reset()
		w.Write([]byte(tail + "oké"))
		want := tail + string(text)
		if !pass && tail == "\x18" {
			want = string(text) // the VT filter drops CAN
		}
		got := out.String()
		if !pass {
			got = strings.NewReplacer("\x0e", "", "\x0f", "").Replace(got)
		}
		if !strings.HasSuffix(got, want) {
			t.Fatalf("%q after %q: got %q, want ...%q", tail, data, got, want)
		}
	}
}

// FuzzVTWriter: the VT filter on any byte stream, cut into writes at
// random places, for every charset.
func FuzzVTWriter(f *testing.F) {
	for i, s := range vtSeeds {
		f.Add([]byte(s), int64(i), uint8(i), i%2 == 0)
	}
	f.Fuzz(func(t *testing.T, data []byte, seed int64, csi uint8, boxes bool) {
		cs := fuzzCS[int(csi)%len(fuzzCS)]
		var one bytes.Buffer
		v := newFuzzVT(&one, cs, boxes, false)
		if n, err := v.Write(data); n != len(data) || err != nil {
			t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(data))
		}
		checkBytes(t, cs, one.Bytes())

		// Cut into many writes: the same screen.
		var cut bytes.Buffer
		cutWrites(t, newFuzzVT(&cut, cs, boxes, false), data, seed)
		if a, b := vtShow(one.Bytes()), vtShow(cut.Bytes()); a != b {
			t.Fatalf("cut writes differ (%s, boxes %v)\nin   %q\none  %q\ncut  %q", csName(cs), boxes, data, a, b)
		}

		// A new sequence always starts clean, whatever came before, and
		// CAN cancels any sequence.
		checkResync(t, data, func(w io.Writer) io.Writer { return newFuzzVT(w, cs, boxes, false) }, cs, false)

		if !textOnly(data) {
			return
		}
		// Text: the same as Charset.Text, and the same width.
		in := append(append([]byte(nil), data...), '\r') // the CR sends what waits
		var txt bytes.Buffer
		v = newFuzzVT(&txt, cs, boxes, false)
		v.Write(in)
		wantCols := 0
		for _, run := range bytes.FieldsFunc(in, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			wantCols += clusterWidth(string(run))
		}
		if got := columns(txt.Bytes()); got != wantCols {
			t.Fatalf("%s boxes %v: %q fills %d columns, want %d: %q", csName(cs), boxes, data, got, wantCols, txt.Bytes())
		}
		if !boxes {
			want := textWant(cs, in, func(c byte) bool { return strings.IndexByte("\r\n\b\t\a", c) >= 0 })
			if !bytes.Equal(txt.Bytes(), want) {
				t.Fatalf("%s: %q\ngot  %q\nwant %q", csName(cs), data, txt.Bytes(), want)
			}
		}
	})
}

// FuzzCharsetWriter: the pass-through filter for a terminal emulator
// without UTF-8.
func FuzzCharsetWriter(f *testing.F) {
	for i, s := range vtSeeds {
		f.Add([]byte(s), int64(i), uint8(i))
	}
	f.Fuzz(func(t *testing.T, data []byte, seed int64, csi uint8) {
		cs := fuzzCS[int(csi)%len(fuzzCS)]
		var one bytes.Buffer
		v := NewCharsetWriter(&one, cs)
		if n, err := v.Write(data); n != len(data) || err != nil {
			t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(data))
		}

		var cut bytes.Buffer
		cutWrites(t, NewCharsetWriter(&cut, cs), data, seed)
		if !bytes.Equal(one.Bytes(), cut.Bytes()) {
			t.Fatalf("cut writes differ (%s)\nin   %q\none  %q\ncut  %q", csName(cs), data, one.Bytes(), cut.Bytes())
		}

		// ASCII passes unchanged: sequences, controls and text.
		if isASCII(string(data)) && !bytes.Equal(one.Bytes(), data) {
			t.Fatalf("%s: ASCII changed\nin  %q\nout %q", csName(cs), data, one.Bytes())
		}

		checkResync(t, data, func(w io.Writer) io.Writer { return NewCharsetWriter(w, cs) }, cs, true)

		if !textOnly(data) {
			return
		}
		// Without sequences every byte is in the charset.
		checkBytes(t, cs, one.Bytes())
		in := append(append([]byte(nil), data...), '\r')
		var txt bytes.Buffer
		NewCharsetWriter(&txt, cs).Write(in)
		want := textWant(cs, in, func(byte) bool { return true })
		if !bytes.Equal(txt.Bytes(), want) {
			t.Fatalf("%s: %q\ngot  %q\nwant %q", csName(cs), data, txt.Bytes(), want)
		}
	})
}

// failWriter fails after ok bytes; short sends fewer bytes without error.
type failWriter struct {
	ok    int
	short bool
	got   bytes.Buffer
}

var errFail = errors.New("fail")

func (w *failWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.ok)
	w.ok -= n
	w.got.Write(p[:n])
	if n < len(p) {
		if w.short {
			return n, nil
		}
		return n, errFail
	}
	return n, nil
}

// TestVTWriterInnerFails: a failing terminal gives an error, no panic,
// and the filter goes on after it.
func TestVTWriterInnerFails(t *testing.T) {
	for _, pass := range []bool{false, true} {
		for _, short := range []bool{false, true} {
			fw := &failWriter{ok: 3, short: short}
			v := newFuzzVT(fw, ASCII, true, pass)
			n, err := v.Write([]byte("hello ─ world"))
			if n != len("hello ─ world") || err == nil {
				t.Errorf("pass %v short %v: Write = %d, %v; want all and an error", pass, short, n, err)
			}
			fw.ok = 100
			fw.got.Reset()
			if n, err := v.Write([]byte("ok")); n != 2 || err != nil || fw.got.String() != "ok" {
				t.Errorf("pass %v short %v: after the error: %d, %v, %q", pass, short, n, err, fw.got.String())
			}
		}
	}
}
