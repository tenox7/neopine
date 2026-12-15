package term

import (
	"fmt"
	"image"
	"strings"
)

// HalfBlocks draws an image as text: each cell is an upper half block
// with the top pixel as foreground and the bottom pixel as background, so
// a cell shows two pixels. It works in any terminal with 24-bit color (the
// UI downsamples for 256 colors) and needs no graphics protocol, so it
// can sit inside the normal screen like any other text.
func HalfBlocks(img image.Image, maxCols, maxRows int) []string {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 || maxCols <= 0 || maxRows <= 0 {
		return nil
	}
	// Never more cells than pixels (Fit does not scale up); this also
	// keeps the products below from overflowing.
	maxCols, maxRows = min(maxCols, b.Dx()), min(maxRows, (b.Dy()+1)/2)
	// Cells are about twice as tall as wide: one cell = 1x2 pixels here.
	cols := maxCols
	rows := cols * b.Dy() / b.Dx() / 2
	if rows > maxRows {
		rows = maxRows
		cols = rows * 2 * b.Dx() / b.Dy()
	}
	cols, rows = max(1, cols), max(1, rows)
	small := Fit(img, cols, rows*2)
	sb := small.Bounds()
	out := make([]string, 0, sb.Dy()/2+1)
	for y := sb.Min.Y; y < sb.Max.Y; y += 2 {
		var line strings.Builder
		for x := sb.Min.X; x < sb.Max.X; x++ {
			tr, tg, tb, _ := small.At(x, y).RGBA()
			br, bg, bb := tr, tg, tb
			if y+1 < sb.Max.Y {
				br, bg, bb, _ = small.At(x, y+1).RGBA()
			}
			fmt.Fprintf(&line, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀", tr>>8, tg>>8, tb>>8, br>>8, bg>>8, bb>>8)
		}
		line.WriteString("\x1b[0m")
		out = append(out, line.String())
	}
	return out
}
