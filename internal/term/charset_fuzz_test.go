package term

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"time"
	"unicode/utf8"
)

var textSeeds = []string{
	"", "Café “x” 🚀 ł", "Zażółć ü ß", "e\u0301", "Café",
	"👨\u200d👩\u200d👧\u200d👦 👍🏽 🏳\ufe0f\u200d🌈 🇵🇱🇩🇪 1\ufe0f\u20e3 ☺\ufe0f ☺",
	"漢字かなｶﾅ ＡＢ", "עברית مرحبا \u202e\u200f", "กำ\u0e31 각",
	"┌─┬─┐│╔═╗║╚╝◆▒°±≤≥π≠£·•█", "─\u0301", "\u0301x", "\u200d\u200b\u00ad\ufeff",
	"\xc5", "\xff\xfe\x80", "\xc5\x9b\x9b", "a\x00b\x7fc\x1b[1m\t",
	"é\r\nb", "\r\n\u0301é\r\n", "ǅ ﬁ Å Å ẞ ŉ",
	"\U0010ffff \U000e0001 � ퟿",
}

// FuzzCharsetText: Charset.Text and ToASCII keep the display width and
// every control character, and give only characters the charset has.
func FuzzCharsetText(f *testing.F) {
	for i, s := range textSeeds {
		f.Add(s, uint8(i), i%2 == 0)
	}
	f.Fuzz(func(t *testing.T, s string, csi uint8, boxes bool) {
		cs := fuzzCS[int(csi)%len(fuzzCS)]
		out := cs.Text(s, boxes)
		if cs == ASCII {
			if a := ToASCII(s, boxes); a != out {
				t.Fatalf("ToASCII(%q) = %q, ASCII.Text = %q", s, a, out)
			}
		}
		if !utf8.ValidString(out) {
			t.Fatalf("%s: %q gives invalid UTF-8 %q", csName(cs), s, out)
		}
		if a, b := clusterWidth(s), clusterWidth(out); a != b {
			t.Fatalf("%s boxes %v: width %d -> %d: %q -> %q", csName(cs), boxes, a, b, s, out)
		}
		var cin, cout [0x80]int
		for i := 0; i < len(s); i++ {
			if s[i] < 0x20 || s[i] == 0x7f {
				cin[s[i]]++
			}
		}
		for i := 0; i < len(out); i++ {
			if out[i] < 0x20 || out[i] == 0x7f {
				cout[out[i]]++
			}
		}
		if cin != cout {
			t.Fatalf("%s: controls changed: %q -> %q", csName(cs), s, out)
		}
		for _, r := range out {
			if r < 0x80 {
				continue
			}
			if _, box := decGraphics[r]; box && boxes {
				continue
			}
			if cs.EightBit() {
				if b, ok := cs.cm.EncodeRune(r); ok && b >= 0x80 && r >= 0xa0 {
					continue
				}
			}
			t.Fatalf("%s boxes %v: %q gives %U, not in the charset: %q", csName(cs), boxes, s, r, out)
		}
	})
}

// readAll reads in from a pipe with buffers of size n until EOF; each
// Read must return within a second (one read, nothing held back).
func readAll(t *testing.T, in *Input, n int) ([]byte, []int) {
	t.Helper()
	var got []byte
	var sizes []int
	buf := make([]byte, n)
	for {
		type res struct {
			n   int
			err error
		}
		ch := make(chan res, 1)
		go func() {
			m, err := in.Read(buf)
			ch <- res{m, err}
		}()
		var r res
		select {
		case r = <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("Read(%d) hangs", n)
		}
		if r.n < 0 || r.n > n {
			t.Fatalf("Read(%d) = %d", n, r.n)
		}
		got = append(got, buf[:r.n]...)
		sizes = append(sizes, r.n)
		if r.err != nil {
			if r.err != io.EOF {
				t.Fatalf("Read: %v", r.err)
			}
			return got, sizes
		}
		if r.n == 0 {
			// A pipe gives 0 bytes only at EOF.
			return got, sizes
		}
	}
}

// inputWant is the UTF-8 that Input makes of raw terminal bytes.
func inputWant(cs *Charset, data []byte) []byte {
	if !cs.EightBit() {
		return data
	}
	var out []byte
	for _, b := range data {
		r := cs.cm.DecodeByte(b)
		if b < 0x80 || r >= 0x80 && r < 0xa0 {
			out = append(out, b)
			continue
		}
		out = utf8.AppendRune(out, r)
	}
	return out
}

// FuzzInput: keys from a terminal in an 8-bit charset become UTF-8; no
// byte is lost, added or held back, whatever the buffer size.
func FuzzInput(f *testing.F) {
	for i, s := range []string{"", "a\xe9\x1b[A\x9b", "\x80\x81\x9f\xa0\xff", "\x1b[200~p\xb3\xf3\x1b[201~", "\x00\x7f\xc5\x9b"} {
		f.Add([]byte(s), uint8(i), uint16(4096))
		f.Add([]byte(s), uint8(i+7), uint16(i))
	}
	f.Fuzz(func(t *testing.T, data []byte, csi uint8, size uint16) {
		cs := fuzzCS[int(csi)%len(fuzzCS)]
		n := int(size % 8200)
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		go func() {
			w.Write(data)
			w.Close()
		}()
		in := NewInput(r, cs)
		if n < 3 && cs.EightBit() {
			// Too small for one converted byte: refused, nothing read.
			if m, err := in.Read(make([]byte, n)); m != 0 || (n > 0 && !errors.Is(err, io.ErrShortBuffer)) {
				t.Fatalf("Read(%d) = %d, %v; want 0, ErrShortBuffer", n, m, err)
			}
			n = 3
		}
		if n == 0 {
			n = 1
		}
		got, _ := readAll(t, in, n)
		want := inputWant(cs, data)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s buf %d: %q\ngot  %q\nwant %q", csName(cs), n, data, got, want)
		}
		if cs.EightBit() {
			// Valid UTF-8 but for the C1 controls passed as raw bytes.
			var clean []byte
			for len(got) > 0 {
				r, sz := utf8.DecodeRune(got)
				if r == utf8.RuneError && sz == 1 && got[0] >= 0x80 && got[0] < 0xa0 {
					got = got[1:]
					continue
				}
				clean = append(clean, got[:sz]...)
				got = got[sz:]
			}
			if !utf8.Valid(clean) {
				t.Fatalf("%s: %q gives invalid UTF-8 %q", csName(cs), data, clean)
			}
		}
	})
}

// TestInputNoHold: a key typed alone comes back from one Read at once;
// the reader must not wait to fill its buffer.
func TestInputNoHold(t *testing.T) {
	l2, _ := LookupCharset("latin2")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	in := NewInput(r, l2)
	for _, key := range []string{"\xb3", "a", "\x1b[A", "\xe6\xea"} {
		w.Write([]byte(key))
		buf := make([]byte, 4096)
		done := make(chan string, 1)
		go func() {
			n, _ := in.Read(buf)
			done <- string(buf[:n])
		}()
		select {
		case got := <-done:
			if want := string(inputWant(l2, []byte(key))); got != want {
				t.Errorf("%q: got %q want %q", key, got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%q: Read waits for more", key)
		}
	}
}
