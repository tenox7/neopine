package term

import (
	"image"
	"image/color"
	"testing"
)

func TestScale(t *testing.T) {
	// 4x2: left half red, right half blue.
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 2 {
				c = color.RGBA{0, 0, 255, 255}
			}
			src.SetRGBA(x, y, c)
		}
	}
	if got := Scale(src, 4, 2); got != image.Image(src) {
		t.Errorf("the same size must give the picture itself")
	}
	at := func(img image.Image, x, y int) color.RGBA {
		return color.RGBAModel.Convert(img.At(img.Bounds().Min.X+x, img.Bounds().Min.Y+y)).(color.RGBA)
	}
	// Smaller: averages.
	down := Scale(src, 2, 1)
	if b := down.Bounds(); b.Dx() != 2 || b.Dy() != 1 {
		t.Fatalf("down: %v", b)
	}
	if at(down, 0, 0) != (color.RGBA{255, 0, 0, 255}) || at(down, 1, 0) != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("down: %v %v", at(down, 0, 0), at(down, 1, 0))
	}
	if one := Scale(src, 1, 1); at(one, 0, 0) != (color.RGBA{127, 0, 127, 255}) {
		t.Errorf("1x1: %v", at(one, 0, 0))
	}
	// Larger: the edges keep their colors, the middle is between.
	up := Scale(src, 16, 8)
	if b := up.Bounds(); b.Dx() != 16 || b.Dy() != 8 {
		t.Fatalf("up: %v", b)
	}
	if at(up, 0, 0) != (color.RGBA{255, 0, 0, 255}) || at(up, 15, 7) != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("up corners: %v %v", at(up, 0, 0), at(up, 15, 7))
	}
	if m := at(up, 8, 4); m.R == 0 || m.B == 0 || m.R == 255 || m.A != 255 {
		t.Errorf("up middle: %v", m)
	}
	for x := 1; x < 16; x++ {
		if at(up, x, 3).B < at(up, x-1, 3).B {
			t.Errorf("up: blue goes down at x=%d", x)
		}
	}
	// One side larger, one smaller.
	mix := Scale(src, 8, 1)
	if b := mix.Bounds(); b.Dx() != 8 || b.Dy() != 1 || at(mix, 0, 0).R != 255 || at(mix, 7, 0).B != 255 {
		t.Errorf("mix: %v", b)
	}
	// Another image type, and bounds that do not start at 0.
	gray := image.NewGray(image.Rect(10, 10, 12, 12))
	gray.SetGray(10, 10, color.Gray{200})
	if g := Scale(gray, 6, 6); at(g, 0, 0).R != 200 || at(g, 5, 5).R != 0 {
		t.Errorf("gray: %v %v", at(g, 0, 0), at(g, 5, 5))
	}
	// Sizes that are not possible.
	if Scale(src, 0, 5) != nil || Scale(src, 1<<20, 1<<20) != nil || Scale(image.NewRGBA(image.Rect(0, 0, 0, 0)), 5, 5) != nil {
		t.Errorf("a size that is not possible must give nil")
	}
	// Fit still keeps the aspect and never makes a picture larger.
	if f := Fit(src, 100, 100); f != image.Image(src) {
		t.Errorf("Fit made a picture larger")
	}
	if b := Fit(src, 2, 2).Bounds(); b.Dx() != 2 || b.Dy() != 1 {
		t.Errorf("Fit: %v", b)
	}
}
