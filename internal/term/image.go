package term

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // image decoders
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-sixel"
	xterm "golang.org/x/term"
)

// Renderer draws an image on the terminal with one graphics protocol.
// New protocols register themselves in Renderers.
type Renderer interface {
	// Draw writes img, already scaled to fit, at the cursor.
	Draw(w io.Writer, img image.Image, cols, rows int) error
	// Clear removes images the protocol keeps after the screen is cleared.
	Clear(w io.Writer)
}

// Renderers maps a protocol name to its renderer.
var Renderers = map[string]Renderer{
	"sixel": sixelRenderer{},
	"kitty": kittyRenderer{},
	"iterm": itermRenderer{},
}

type sixelRenderer struct{}

func (sixelRenderer) Draw(w io.Writer, img image.Image, _, _ int) error {
	enc := sixel.NewEncoder(w)
	enc.Dither = true
	return enc.Encode(img)
}
func (sixelRenderer) Clear(io.Writer) {}

type kittyRenderer struct{}

func (kittyRenderer) Draw(w io.Writer, img image.Image, cols, rows int) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	first := true
	for len(data) > 0 {
		n := min(4096, len(data))
		chunk := data[:n]
		data = data[n:]
		more := 0
		if len(data) > 0 {
			more = 1
		}
		if first {
			fmt.Fprintf(w, "\x1b_Ga=T,f=100,q=2,m=%d;%s\x1b\\", more, chunk)
			first = false
		} else {
			fmt.Fprintf(w, "\x1b_Gm=%d;%s\x1b\\", more, chunk)
		}
	}
	return nil
}
func (kittyRenderer) Clear(w io.Writer) { io.WriteString(w, "\x1b_Ga=d,d=A,q=2\x1b\\") }

type itermRenderer struct{}

func (itermRenderer) Draw(w io.Writer, img image.Image, _, _ int) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	b := img.Bounds()
	_, err := fmt.Fprintf(w, "\x1b]1337;File=inline=1;size=%d;width=%dpx;height=%dpx;preserveAspectRatio=1:%s\a",
		buf.Len(), b.Dx(), b.Dy(), base64.StdEncoding.EncodeToString(buf.Bytes()))
	return err
}
func (itermRenderer) Clear(io.Writer) {}

// maxImagePixels is the largest image DecodeImage takes (32 MP, such as
// 8192x4096). The decoders allocate the whole image from its header, so a
// tiny file that claims 65535x65535 would take gigabytes. A progressive
// JPEG also keeps its coefficients (about 12 bytes a pixel): half as many.
const maxImagePixels = 1 << 25

// DecodeImage decodes PNG, JPEG or GIF data. It refuses an image larger
// than maxImagePixels before it allocates it.
func DecodeImage(data []byte) (image.Image, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	limit := maxImagePixels
	if format == "jpeg" && jpegProgressive(data) {
		limit /= 2
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > limit/cfg.Height {
		return nil, format, fmt.Errorf("%s image too large: %dx%d", format, cfg.Width, cfg.Height)
	}
	return image.Decode(bytes.NewReader(data))
}

// jpegProgressive reports whether the first frame header of JPEG data is
// progressive (SOF2, SOF6, SOF10, SOF14).
func jpegProgressive(data []byte) bool {
	for i := 2; i+3 < len(data); {
		if data[i] != 0xff {
			return false
		}
		m := data[i+1]
		switch {
		case m == 0xff: // fill byte
			i++
			continue
		case m == 0x01 || m >= 0xd0 && m <= 0xd8: // no length
			i += 2
			continue
		case m >= 0xc0 && m <= 0xcf && m != 0xc4 && m != 0xc8 && m != 0xcc:
			return m&3 == 2
		}
		i += 2 + (int(data[i+2])<<8 | int(data[i+3]))
	}
	return false
}

// Fit scales img down (never up) to fit maxW x maxH pixels, keeping its
// aspect ratio, by averaging the source pixels under each target pixel.
func Fit(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || maxW <= 0 || maxH <= 0 || (w <= maxW && h <= maxH) {
		return img
	}
	scale := min(float64(maxW)/float64(w), float64(maxH)/float64(h))
	return shrink(img, max(1, min(maxW, int(float64(w)*scale))), max(1, min(maxH, int(float64(h)*scale))))
}

// maxScalePixels is the largest picture Scale makes (as a screen of
// 8192x4096 pixels).
const maxScalePixels = 1 << 25

// Scale returns img as a picture of w x h pixels: the aspect ratio is
// the caller's. Smaller: the source pixels under each target pixel are
// averaged. Larger: the pixels between are blended (bilinear). It
// returns img itself when it has that size already, and nil for a size
// that is not possible.
func Scale(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 || w <= 0 || h <= 0 || w > maxScalePixels/h {
		return nil
	}
	if sw == w && sh == h {
		return img
	}
	// First down, where a side gets smaller: the work after it is on a
	// picture that is not larger than the result.
	if dw, dh := min(w, sw), min(h, sh); dw != sw || dh != sh {
		img = shrink(img, dw, dh)
		if dw == w && dh == h {
			return img
		}
		b = img.Bounds()
		sw, sh = dw, dh
	}
	src, ok := img.(*image.RGBA)
	if !ok || b.Min != (image.Point{}) {
		src = image.NewRGBA(image.Rect(0, 0, sw, sh))
		draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	// The place in the source of the middle of each target pixel, in
	// 1/256 of a pixel.
	place := func(i, n, sn int) (int, int, uint32) {
		p := ((2*i+1)*sn*256/n - 256) / 2
		p = max(0, min(p, (sn-1)*256))
		return p >> 8, min(p>>8+1, sn-1), uint32(p & 255)
	}
	for y := 0; y < h; y++ {
		y0, y1, fy := place(y, h, sh)
		for x := 0; x < w; x++ {
			x0, x1, fx := place(x, w, sw)
			a, bb := src.Pix[src.PixOffset(x0, y0):], src.Pix[src.PixOffset(x1, y0):]
			c, d := src.Pix[src.PixOffset(x0, y1):], src.Pix[src.PixOffset(x1, y1):]
			o := dst.Pix[dst.PixOffset(x, y):]
			for k := 0; k < 4; k++ {
				top := uint32(a[k])*(256-fx) + uint32(bb[k])*fx
				bot := uint32(c[k])*(256-fx) + uint32(d[k])*fx
				o[k] = uint8((top*(256-fy) + bot*fy + 1<<15) >> 16)
			}
		}
	}
	return dst
}

// shrink makes img nw x nh pixels, neither side larger than it is, by
// averaging the source pixels under each target pixel.
func shrink(img image.Image, nw, nh int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	// Convert only the source rows of one target row at a time: a copy
	// of a big photo in RGBA would take hundreds of megabytes.
	strip := image.NewRGBA(image.Rect(0, 0, w, (h+nh-1)/nh+1))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		draw.Draw(strip, image.Rect(0, 0, w, y1-y0), img, image.Pt(b.Min.X, b.Min.Y+y0), draw.Src)
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			var r, g, bl, a, n uint32
			for sy := 0; sy < y1-y0; sy++ {
				for sx := x0; sx < x1; sx++ {
					o := strip.PixOffset(sx, sy)
					p := strip.Pix[o : o+4 : o+4]
					r += uint32(p[0])
					g += uint32(p[1])
					bl += uint32(p[2])
					a += uint32(p[3])
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), uint8(a / n)})
		}
	}
	return dst
}

// ImageView shows one image full screen and waits for a key. It implements
// Bubble Tea's ExecCommand, so the UI hands it the terminal for a moment.
type ImageView struct {
	Data       []byte
	Title      string
	Protocol   string
	Cols, Rows int // terminal size in cells
	VT         bool

	stdin  io.Reader
	stdout io.Writer
}

func (v *ImageView) SetStdin(r io.Reader)  { v.stdin = r }
func (v *ImageView) SetStdout(w io.Writer) { v.stdout = w }
func (v *ImageView) SetStderr(io.Writer)   {}

// Run draws the image and waits for a key.
func (v *ImageView) Run() error {
	out := v.stdout
	if out == nil {
		out = os.Stdout
	}
	if vw, ok := out.(*VTWriter); ok && !vw.Pass {
		// The UI's output in VT mode is the VT filter, which drops DCS:
		// sixel goes to the terminal itself (the caption is ASCII).
		out = vw.w
	}
	r := Renderers[v.Protocol]
	if r == nil {
		return fmt.Errorf("no image protocol %q", v.Protocol)
	}
	img, format, err := DecodeImage(v.Data)
	if err != nil {
		return fmt.Errorf("cannot decode image: %w", err)
	}
	cw, ch := CellSize()
	if cw == 0 {
		cw, ch = 10, 20
		if v.VT {
			cw, ch = 10, 20 // VT340: 800x480 in 80x24
		}
	}
	rows := max(1, v.Rows-2)
	fitted := Fit(img, max(1, v.Cols)*cw, rows*ch)

	var buf bytes.Buffer
	buf.WriteString("\x1b[H\x1b[2J")
	if err := r.Draw(&buf, fitted, v.Cols, rows); err != nil {
		return err
	}
	b := img.Bounds()
	caption := fmt.Sprintf("%s  %dx%d %s  -  press any key", noControls(v.Title), b.Dx(), b.Dy(), strings.ToUpper(format))
	if v.VT {
		caption = ToASCII(caption, false)
	}
	fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[7m %s \x1b[0m", max(1, v.Rows), caption)
	if _, err := out.Write(buf.Bytes()); err != nil {
		return err
	}
	waitKey(v.stdin)
	r.Clear(out)
	io.WriteString(out, "\x1b[H\x1b[2J")
	return nil
}

// noControls replaces control characters (C0, DEL, C1) with '?': the
// title is a file name from a mail and goes straight to the terminal.
func noControls(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
}

// waitKey reads one key press in raw mode.
func waitKey(in io.Reader) {
	f, ok := in.(*os.File)
	if !ok || in == nil {
		f = os.Stdin
	}
	fd := int(f.Fd())
	if xterm.IsTerminal(fd) {
		if old, err := xterm.MakeRaw(fd); err == nil {
			defer xterm.Restore(fd, old)
		}
	}
	b := make([]byte, 64)
	_, _ = f.Read(b)
}
