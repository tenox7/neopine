package term

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func pngChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

// pngBomb is a tiny PNG whose header claims w x h pixels of color type ct.
func pngBomb(w, h uint32, ct byte) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, ct
	b.Write(pngChunk("IHDR", ihdr))
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write([]byte{0, 0, 0, 0})
	zw.Close()
	b.Write(pngChunk("IDAT", z.Bytes()))
	b.Write(pngChunk("IEND", nil))
	return b.Bytes()
}

// gifBomb is a tiny GIF with one frame of w x h pixels.
func gifBomb(w, h uint16) []byte {
	var b bytes.Buffer
	b.WriteString("GIF89a")
	binary.Write(&b, binary.LittleEndian, [2]uint16{w, h})
	b.Write([]byte{0x80, 0, 0, 0, 0, 0, 255, 255, 255})
	b.WriteByte(0x2c)
	binary.Write(&b, binary.LittleEndian, [4]uint16{0, 0, w, h})
	b.Write([]byte{0, 2, 2, 0x4c, 0x01, 0, 0x3b})
	return b.Bytes()
}

// jpegBomb is a tiny JPEG with a w x h frame and one scan header: the
// decoder allocates the image there.
func jpegBomb(w, h uint16, sof byte) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xff, 0xd8, 0xff, sof, 0, 17, 8})
	binary.Write(&b, binary.BigEndian, [2]uint16{h, w})
	b.Write([]byte{3, 1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0})
	b.Write([]byte{0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 0, 0})
	b.Write([]byte{0, 0, 0xff, 0xd9})
	return b.Bytes()
}

func bombs() map[string][]byte {
	return map[string][]byte{
		"png rgba 100000x100000": pngBomb(100000, 100000, 6),
		"png gray 65535x65535":   pngBomb(65535, 65535, 0),
		"png 1x2147483647":       pngBomb(1, math.MaxInt32, 0),
		"gif 65535x65535":        gifBomb(65535, 65535),
		"jpeg 65535x65535":       jpegBomb(65535, 65535, 0xc0),
		"jpeg prog 65535x65535":  jpegBomb(65535, 65535, 0xc2),
		"png 8000x8000":          pngBomb(8000, 8000, 6), // 64 MP: over the limit too
	}
}

// TestDecodeImageBomb: a few bytes that claim a huge image are refused
// before the decoder allocates it.
func TestDecodeImageBomb(t *testing.T) {
	for name, data := range bombs() {
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		start := time.Now()
		img, _, err := DecodeImage(data)
		runtime.ReadMemStats(&m1)
		if err == nil {
			t.Errorf("%s: decoded %v", name, img.Bounds())
		}
		if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 16<<20 {
			t.Errorf("%s: allocated %d MB", name, alloc>>20)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
	}
}

// tinyImages encodes a few small images in each format.
func tinyImages() [][]byte {
	var out [][]byte
	for _, sz := range []image.Point{{1, 1}, {1, 7}, {7, 1}, {3, 5}, {33, 17}} {
		img := image.NewRGBA(image.Rect(0, 0, sz.X, sz.Y))
		for i := range img.Pix {
			img.Pix[i] = byte(i * 37)
		}
		var b bytes.Buffer
		png.Encode(&b, img)
		out = append(out, b.Bytes())
		b = bytes.Buffer{}
		jpeg.Encode(&b, img, &jpeg.Options{Quality: 50})
		out = append(out, b.Bytes())
		b = bytes.Buffer{}
		gif.Encode(&b, img, nil)
		out = append(out, b.Bytes())
	}
	return out
}

// FuzzDecodeImage: any bytes decode or fail without a panic or a huge
// allocation; a decoded image draws as half blocks within the box.
func FuzzDecodeImage(f *testing.F) {
	for _, d := range tinyImages() {
		f.Add(d)
	}
	for _, d := range bombs() {
		f.Add(d)
	}
	f.Add([]byte("GIF89a"))
	f.Add([]byte("\x89PNG\r\n\x1a\n"))
	f.Add([]byte{0xff, 0xd8, 0xff})
	f.Fuzz(func(t *testing.T, data []byte) {
		img, _, err := DecodeImage(data)
		if err != nil {
			return
		}
		b := img.Bounds()
		if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx()*b.Dy() > maxImagePixels {
			t.Fatalf("decoded %v", b)
		}
		checkBlocks(t, img, 48, 14)
	})
}

// checkBlocks draws img as half blocks and checks the size of the text.
func checkBlocks(t *testing.T, img image.Image, cols, rows int) {
	t.Helper()
	lines := HalfBlocks(img, cols, rows)
	if cols <= 0 || rows <= 0 || img.Bounds().Empty() {
		if lines != nil {
			t.Fatalf("HalfBlocks(%v, %d, %d) = %d lines, want none", img.Bounds(), cols, rows, len(lines))
		}
		return
	}
	if len(lines) == 0 || len(lines) > rows {
		t.Fatalf("HalfBlocks(%v, %d, %d): %d lines", img.Bounds(), cols, rows, len(lines))
	}
	n := strings.Count(lines[0], "▀")
	for i, l := range lines {
		if c := strings.Count(l, "▀"); c != n || c == 0 || c > cols {
			t.Fatalf("HalfBlocks(%v, %d, %d): line %d has %d cells (first %d)", img.Bounds(), cols, rows, i, c, n)
		}
		if !strings.HasSuffix(l, "\x1b[0m") {
			t.Fatalf("line %d does not reset: %q", i, l)
		}
	}
}

// testImage makes a w x h image of one of several types, at an origin
// other than 0,0. Not a negative one: the standard library's YCbCr.At
// panics there (COffset rounds -1/2 to 0), and decoders never make one.
func testImage(kind uint8, w, h int, seed int64) image.Image {
	r := image.Rect(3, 5, w+3, h+5)
	rng := rand.New(rand.NewSource(seed))
	switch kind % 5 {
	case 0:
		m := image.NewRGBA(r)
		rng.Read(m.Pix)
		return m
	case 1:
		m := image.NewNRGBA(r)
		rng.Read(m.Pix)
		return m
	case 2:
		m := image.NewGray(r)
		rng.Read(m.Pix)
		return m
	case 3:
		m := image.NewPaletted(r, color.Palette{color.Black, color.White, color.RGBA{255, 0, 0, 128}})
		for i := range m.Pix {
			m.Pix[i] = uint8(rng.Intn(3))
		}
		return m
	default:
		m := image.NewYCbCr(r, image.YCbCrSubsampleRatio420)
		rng.Read(m.Y)
		rng.Read(m.Cb)
		rng.Read(m.Cr)
		return m
	}
}

// FuzzHalfBlocks: Fit and HalfBlocks with any image and box size, from
// 0 and 1 to huge.
func FuzzHalfBlocks(f *testing.F) {
	for _, tc := range [][4]int{{1, 1, 48, 14}, {1, 500, 48, 14}, {500, 1, 48, 14}, {7, 3, 1, 1}, {3, 7, 0, 5}, {9, 9, -1, -1}, {300, 200, math.MaxInt, math.MaxInt}, {2, 2, math.MaxInt, 1}, {64, 64, 2, math.MaxInt}} {
		f.Add(uint8(tc[0]%5), uint16(tc[0]), uint16(tc[1]), tc[2], tc[3], int64(tc[0]))
	}
	f.Fuzz(func(t *testing.T, kind uint8, w, h uint16, cols, rows int, seed int64) {
		iw, ih := int(w%400), int(h%400)
		img := testImage(kind, iw, ih, seed)
		checkBlocks(t, img, cols, rows)

		fw, fh := cols%1000, rows%1000
		fit := Fit(img, fw, fh)
		fb, ib := fit.Bounds(), img.Bounds()
		if fit == img {
			return // fits already, or nothing to do
		}
		if fb.Dx() < 1 || fb.Dy() < 1 || fb.Dx() > fw || fb.Dy() > fh || fb.Dx() > ib.Dx() || fb.Dy() > ib.Dy() {
			t.Fatalf("Fit(%v, %d, %d) = %v", ib, fw, fh, fb)
		}
	})
}

// TestFitStrip: Fit averages the source pixels under each target pixel,
// with the image at any origin.
func TestFitStrip(t *testing.T) {
	src := image.NewGray(image.Rect(10, 20, 14, 24))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 10) // rows: 0 10 20 30 / 40 50 60 70 / ...
	}
	got := Fit(src, 2, 2).(*image.RGBA)
	for _, tc := range []struct{ x, y, v int }{{0, 0, 25}, {1, 0, 45}, {0, 1, 105}, {1, 1, 125}} {
		if c := got.RGBAAt(tc.x, tc.y); int(c.R) != tc.v || c.A != 255 {
			t.Errorf("%d,%d: %v, want %d", tc.x, tc.y, c, tc.v)
		}
	}
}

// TestRenderersOdd: each protocol draws tiny, thin and empty images
// without a panic, and frames its data.
func TestRenderersOdd(t *testing.T) {
	for name, r := range Renderers {
		for _, sz := range []image.Point{{0, 0}, {1, 1}, {1, 9}, {9, 1}, {5, 0}, {7, 13}} {
			img := testImage(uint8(sz.X+sz.Y), sz.X, sz.Y, 1)
			var b bytes.Buffer
			err := r.Draw(&b, img, 1, 1)
			out := b.String()
			if sz.X == 0 || sz.Y == 0 {
				continue // an error or nothing: both fine
			}
			if err != nil {
				t.Errorf("%s %v: %v", name, sz, err)
				continue
			}
			ok := false
			switch name {
			case "sixel":
				ok = strings.HasPrefix(out, "\x1bP") && strings.HasSuffix(out, "\x1b\\")
			case "kitty":
				ok = strings.HasPrefix(out, "\x1b_G") && strings.HasSuffix(out, "\x1b\\") && strings.Contains(out, "m=0;")
			case "iterm":
				ok = strings.HasPrefix(out, "\x1b]1337;File=") && strings.HasSuffix(out, "\a")
			}
			if !ok {
				t.Errorf("%s %v: bad frame %q", name, sz, out[:min(len(out), 60)])
			}
		}
		r.Clear(&bytes.Buffer{})
	}
}

// TestKittyChunks: a big image goes in chunks of at most 4096 bytes, all
// but the last with m=1.
func TestKittyChunks(t *testing.T) {
	var b bytes.Buffer
	if err := (kittyRenderer{}).Draw(&b, testImage(0, 120, 90, 3), 1, 1); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(strings.TrimSuffix(b.String(), "\x1b\\"), "\x1b\\")
	if len(parts) < 2 {
		t.Fatalf("%d chunks", len(parts))
	}
	for i, p := range parts {
		data := p[strings.IndexByte(p, ';')+1:]
		last := i == len(parts)-1
		if len(data) > 4096 || len(data) == 0 || strings.Contains(p, "m=0;") != last || strings.Contains(p, "m=1;") == last {
			t.Fatalf("chunk %d of %d: %q...", i, len(parts), p[:min(len(p), 40)])
		}
	}
}

// TestNoControls: a file name from a mail cannot put sequences on the
// terminal through the image caption.
func TestNoControls(t *testing.T) {
	in := "a\x1b]52;c;eA==\x07b\x9b2J\xc2\x9bc\x7fé"
	if got, want := noControls(in), "a?]52;c;eA==?b?2J?c?é"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

// TestImageViewVT: in VT mode the UI's output is the VT filter, which
// drops DCS; the sixel image must still reach the terminal. The caption
// (a file name from a mail) must not carry sequences.
func TestImageViewVT(t *testing.T) {
	var png4 bytes.Buffer
	png.Encode(&png4, testImage(0, 4, 4, 1))
	for _, pass := range []bool{false, true} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("q"))
		var term bytes.Buffer
		out := newFuzzVT(&term, ASCII, true, pass)
		v := &ImageView{Data: png4.Bytes(), Title: "x\x1b]52;c;AA\x07.png", Protocol: "sixel", Cols: 80, Rows: 24, VT: !pass}
		v.SetStdin(r)
		v.SetStdout(out)
		if err := v.Run(); err != nil {
			t.Fatal(err)
		}
		r.Close()
		w.Close()
		got := term.String()
		if !strings.Contains(got, "\x1bP") || !strings.Contains(got, "\x1b\\") {
			t.Errorf("pass %v: no sixel: %q", pass, got[:min(len(got), 80)])
		}
		if strings.Contains(got, "]52") && !strings.Contains(got, "?]52") {
			t.Errorf("pass %v: caption carries OSC 52: %q", pass, got)
		}
	}
}

// TestJPEGProgressive: the frame header is found past other segments.
func TestJPEGProgressive(t *testing.T) {
	var base bytes.Buffer
	jpeg.Encode(&base, testImage(0, 9, 9, 1), nil) // has DQT and APP segments
	for name, tc := range map[string]struct {
		data []byte
		want bool
	}{
		"baseline": {base.Bytes(), false},
		"bomb":     {jpegBomb(9, 9, 0xc0), false},
		"prog":     {jpegBomb(9, 9, 0xc2), true},
		"app+prog": {append([]byte{0xff, 0xd8, 0xff, 0xe0, 0x01, 0x02}, append(make([]byte, 256), jpegBomb(9, 9, 0xc2)[2:]...)...), true},
		"short":    {[]byte{0xff, 0xd8, 0xff}, false},
	} {
		if got := jpegProgressive(tc.data); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if _, _, err := DecodeImage(jpegBomb(5000, 5000, 0xc2)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("progressive 25 MP: %v", err)
	}
}
