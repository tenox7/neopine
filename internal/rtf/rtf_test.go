package rtf

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"unicode/utf8"
)

// compress is a simple compressor for the tests: literals, and references
// when the dictionary has the next bytes.
func compress(raw []byte) []byte {
	var dict [4096]byte
	w := copy(dict[:], preload)
	var body bytes.Buffer
	var ctl byte
	var items bytes.Buffer
	bit := 0
	emit := func() {
		body.WriteByte(ctl)
		body.Write(items.Bytes())
		items.Reset()
		ctl, bit = 0, 0
	}
	put := func(c byte) {
		dict[w] = c
		w = (w + 1) & 4095
	}
	for i := 0; i < len(raw); {
		best, at := 0, 0
		for off := 0; off < 4096; off++ {
			if off == w {
				continue
			}
			// The copy may run into what it writes: byte n is then one
			// of the bytes it wrote before.
			n := 0
			for n < 17 && i+n < len(raw) {
				c := dict[(off+n)&4095]
				if d := (off + n - w) & 4095; d < n {
					c = raw[i+d]
				}
				if c != raw[i+n] {
					break
				}
				n++
			}
			if n > best {
				best, at = n, off
			}
		}
		if best >= 2 {
			ctl |= 1 << bit
			items.WriteByte(byte(at >> 4))
			items.WriteByte(byte(at<<4) | byte(best-2))
			for k := 0; k < best; k++ {
				put(raw[i+k])
			}
			i += best
		} else {
			items.WriteByte(raw[i])
			put(raw[i])
			i++
		}
		if bit++; bit == 8 {
			emit()
		}
	}
	ctl |= 1 << bit
	items.WriteByte(byte(w >> 4))
	items.WriteByte(byte(w << 4))
	emit()
	out := make([]byte, 16, 16+body.Len())
	binary.LittleEndian.PutUint32(out[0:], uint32(body.Len()+12))
	binary.LittleEndian.PutUint32(out[4:], uint32(len(raw)))
	binary.LittleEndian.PutUint32(out[8:], typeLZFu)
	return append(out, body.Bytes()...)
}

func TestPreload(t *testing.T) {
	if len(preload) != 207 {
		t.Fatalf("the dictionary text has %d bytes, want 207", len(preload))
	}
}

// The example of MS-OXRTFCP 4.1.
func TestDecompressSpec(t *testing.T) {
	in, _ := hex.DecodeString("2d0000002b0000004c5a4675f1c5c7a703000a007263706731323542320af32068656c090020627705b06c647d0a800fa0")
	out, err := Decompress(in)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\\rtf1\\ansi\\ansicpg1252\\pard hello world}\r\n"; string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestDecompressRoundTrip(t *testing.T) {
	for _, s := range []string{
		"",
		"x",
		"{\\rtf1 WXYZWXYZWXYZWXYZWXYZ}",
		"{\\rtf1\\ansi\\ansicpg1252\\pard hello world}\r\n",
		strings.Repeat("abc", 3000),
		strings.Repeat("{\\rtf1\\ansi\\mac\\deff0", 500) + strings.Repeat("\x00\xff", 2000),
	} {
		out, err := Decompress(compress([]byte(s)))
		if err != nil || string(out) != s {
			t.Errorf("%.20q (%d bytes): got %d bytes, err %v", s, len(s), len(out), err)
		}
	}
}

func TestDecompressStored(t *testing.T) {
	raw := []byte(`{\rtf1 stored}`)
	in := make([]byte, 16)
	binary.LittleEndian.PutUint32(in[0:], uint32(len(raw)+12))
	binary.LittleEndian.PutUint32(in[4:], uint32(len(raw)))
	binary.LittleEndian.PutUint32(in[8:], typeMELA)
	out, err := Decompress(append(in, raw...))
	if err != nil || !bytes.Equal(out, raw) {
		t.Fatalf("got %q, %v", out, err)
	}
}

// A stream that says it is very large gives little: the output follows
// the input.
func TestDecompressBomb(t *testing.T) {
	in := compress([]byte(strings.Repeat("a", 5000)))
	binary.LittleEndian.PutUint32(in[4:], MaxSize+1)
	if out, err := Decompress(in); err == nil || out != nil {
		t.Errorf("over MaxSize: got %d bytes, err %v", len(out), err)
	}
	binary.LittleEndian.PutUint32(in[4:], MaxSize)
	out, err := Decompress(in)
	if err != nil || len(out) != 5000 {
		t.Errorf("a large raw size: got %d bytes, err %v", len(out), err)
	}
	// References only, with no end mark: 17 bytes for each 2.
	body := []byte{}
	for i := 0; i < 1000; i++ {
		body = append(body, 0xFF)
		for k := 0; k < 8; k++ {
			body = append(body, 0x00, 0x0F)
		}
	}
	in = make([]byte, 16)
	binary.LittleEndian.PutUint32(in[0:], uint32(len(body)+12))
	binary.LittleEndian.PutUint32(in[4:], MaxSize)
	binary.LittleEndian.PutUint32(in[8:], typeLZFu)
	out, _ = Decompress(append(in, body...))
	if len(out) > 8*len(body)+16 {
		t.Errorf("%d bytes in gave %d", len(body), len(out))
	}
	for _, bad := range [][]byte{nil, {1, 2, 3}, make([]byte, 16), in[:16]} {
		Decompress(bad)
	}
}

const wrapped = `{\rtf1\ansi\ansicpg1252\fromhtml1 \deff0{\fonttbl{\f0\fswiss\fcharset0 Arial;}{\f1\fnil\fcharset204 Arial CYR;}}
{\colortbl\red0\green0\blue0;}
{\*\generator Microsoft Exchange Server;}
{\*\htmltag64 <html>}{\*\htmltag64 <body>}
{\*\htmltag84 <p>}\htmlrtf {\htmlrtf0 Hello \'e9t\'e9 {\*\htmltag84 <b>}\htmlrtf {\b \htmlrtf0 bold{\*\htmltag92 </b>}\htmlrtf }\htmlrtf0 \htmlrtf\par}\htmlrtf0
{\*\htmltag72 </p>}{\*\htmltag84 &amp;}\htmlrtf &\htmlrtf0 \f1\'ef\'f0\f0 @u8364?@u-10179?@u-8704? a\{b\}c\\{\*\htmltag4 \par }{\*\mhtmltag84 x}{\*\htmltag64 </body></html>}}`

func TestHTML(t *testing.T) {
	got, ok := HTML(uni(wrapped))
	want := "<html><body><p>Hello été <b>bold</b></p>&amp;пр€😀 a{b}c\\\r\n</body></html>"
	if !ok || got != want {
		t.Fatalf("ok %v\n got %q\nwant %q", ok, got, want)
	}
	if _, ok := HTML([]byte(`{\rtf1\ansi plain}`)); ok {
		t.Error("plain RTF taken as an HTML wrapper")
	}
	if _, ok := HTML([]byte(`{\rtf1\ansi \fromhtml0 x}`)); ok {
		t.Error(`\fromhtml0 taken as an HTML wrapper`)
	}
}

func TestText(t *testing.T) {
	doc := `{\rtf1\ansi\ansicpg1250\deff0{\fonttbl{\f0\fswiss Arial;}{\f1\fcharset161 Greek;}}
{\colortbl ;\red255\green0\blue0;}{\stylesheet{\s0 Normal;}}{\info{\title Secret title}}
\pard\plain Za\'bf\'f3\'b3\'e6 one\par
{\b two}\tab three\line
\f1\'e1\'e2\f0  @u261?\'b9 {\*\unknown hidden}{\pict\picw1 0102}four\
five\~six\bin3 {}}seven}`
	want := "Zażółć one\ntwo\tthree\nαβ ąą four\nfive\u00a0sixseven\n"
	if got := Text(uni(doc)); got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
	if !Is([]byte(" \r\n{\\rtf1 x}")) || Is([]byte("{rtf")) {
		t.Error("Is")
	}
}

// Deep groups and a missing end do no harm.
func TestHostile(t *testing.T) {
	deep := strings.Repeat("{", 100000) + "x" + strings.Repeat("}", 100000) + "y"
	if got := Text([]byte(deep)); got != "y\n" {
		t.Errorf("deep groups: %.40q", got)
	}
	for _, s := range []string{`\`, `\'`, `\'4`, `{\u`, `\bin999999999 x`, `{\*`, `}}}}x`, `\u-99999999999?`, `{\fonttbl\f99999999\fcharset204}`} {
		Text([]byte(s))
		HTML([]byte(`\fromhtml1 ` + s))
	}
}

func FuzzDecompress(f *testing.F) {
	f.Add(compress([]byte("{\\rtf1 WXYZWXYZWXYZWXYZWXYZ}")))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, in []byte) {
		out, _ := Decompress(in)
		if len(out) > MaxSize || len(out) > 8*len(in)+16 {
			t.Fatalf("%d bytes in gave %d", len(in), len(out))
		}
	})
}

func FuzzRTF(f *testing.F) {
	f.Add(uni(wrapped))
	f.Add(uni(`{\rtf1\ansi{\fonttbl{\f0\fcharset128 x;}}\f0\'82\'a0@u-10179?@u-8704?\par}`))
	f.Fuzz(func(t *testing.T, in []byte) {
		for _, s := range []string{Text(in), first(HTML(in))} {
			if !utf8.ValidString(s) {
				t.Fatalf("not UTF-8: %q", s)
			}
			if len(s) > 4*len(in)+16 {
				t.Fatalf("%d bytes in gave %d", len(in), len(s))
			}
		}
		// Each round trip through the compressor gives the same bytes.
		if len(in) < 400 {
			out, err := Decompress(compress(in))
			if err != nil || !bytes.Equal(out, in) {
				t.Fatalf("round trip: %v", err)
			}
		}
	})
}

func first(s string, _ bool) string { return s }

// uni makes the Unicode escapes of a test document: they are written
// "@u" here.
func uni(s string) []byte { return []byte(strings.ReplaceAll(s, "@u", `\`+"u")) }
