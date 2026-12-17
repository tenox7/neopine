package demo

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"sync"
)

// The pictures of the sample mail are drawn here: the demo needs no files
// and no network. Each one is made once for a process.

// sunsetImage is the photo of the sample mail "Photo from the coast": a
// sunset over the sea, as a PNG.
var sunsetImage = sync.OnceValue(func() []byte { return render(560, 300, sunsetAt) })

// mastheadImage is the head of the sample newsletter.
var mastheadImage = sync.OnceValue(func() []byte { return render(mastW, mastH, mastheadAt) })

// terminalImage is a VT100, for the sample newsletter.
var terminalImage = sync.OnceValue(func() []byte { return render(360, 250, terminalAt) })

type rgb struct{ r, g, b float64 }

func hex(v uint32) rgb {
	return rgb{float64(v>>16&255) / 255, float64(v>>8&255) / 255, float64(v&255) / 255}
}

func mix(a, b rgb, t float64) rgb {
	t = math.Max(0, math.Min(1, t))
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

// smooth goes from 0 at a to 1 at b (a may be above b).
func smooth(a, b, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-a)/(b-a)))
	return t * t * (3 - 2*t)
}

// noise is a number from 0 to 1 that is always the same for n.
func noise(n float64) float64 {
	v := math.Sin(n*127.1+31.7) * 43758.5453
	return v - math.Floor(v)
}

// render draws a picture of w x h pixels. at gives the color of a point;
// each pixel is the mean of four points, so edges are smooth. The rows are
// shared between the processors: the demo must not start slowly.
func render(w, h int, at func(x, y float64) rgb) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	to8 := func(v float64) uint8 { return uint8(math.Max(0, math.Min(255, v*255/4+0.5))) }
	var wg sync.WaitGroup
	n := max(1, runtime.NumCPU())
	for part := range n {
		wg.Go(func() {
			for y := part; y < h; y += n {
				for x := 0; x < w; x++ {
					var c rgb
					for _, o := range [4][2]float64{{.25, .25}, {.75, .25}, {.25, .75}, {.75, .75}} {
						s := at(float64(x)+o[0], float64(y)+o[1])
						c.r, c.g, c.b = c.r+s.r, c.g+s.g, c.b+s.b
					}
					img.SetRGBA(x, y, color.RGBA{to8(c.r), to8(c.g), to8(c.b), 255})
				}
			}
		})
	}
	wg.Wait()
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// inBox: the point is in a box with round corners.
func inBox(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || x > x1 || y < y0 || y > y1 {
		return false
	}
	dx := math.Max(0, math.Max(x0+r-x, x-(x1-r)))
	dy := math.Max(0, math.Max(y0+r-y, y-(y1-r)))
	return dx*dx+dy*dy <= r*r
}

// inTriangle: the point is in the triangle a, b, c.
func inTriangle(x, y, ax, ay, bx, by, cx, cy float64) bool {
	d1 := (x-bx)*(ay-by) - (ax-bx)*(y-by)
	d2 := (x-cx)*(by-cy) - (bx-cx)*(y-cy)
	d3 := (x-ax)*(cy-ay) - (cx-ax)*(y-ay)
	neg, pos := d1 < 0 || d2 < 0 || d3 < 0, d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

// nearLine: the point is closer than r to the line from a to b.
func nearLine(x, y, ax, ay, bx, by, r float64) bool {
	dx, dy := bx-ax, by-ay
	t := math.Max(0, math.Min(1, ((x-ax)*dx+(y-ay)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(x-ax-t*dx, y-ay-t*dy) <= r
}

// sky is the colors of the sky of the photo, from its top (0) to the sea (1).
var sky = []struct {
	at float64
	c  rgb
}{{0, hex(0x15173f)}, {0.30, hex(0x44286b)}, {0.55, hex(0x9c3f72)}, {0.78, hex(0xe9694f)}, {1, hex(0xffc46b)}}

// sunsetAt is the photo: 560 x 300.
func sunsetAt(x, y float64) rgb {
	const (
		w, h    = 560.0, 300.0
		horizon = 188.0
		cx, cy  = 280.0, 172.0 // the sun
		rad     = 56.0
	)
	ink := hex(0x191430)
	// A boat, on the sea and in front of the sky.
	const bx, by = 404.0, 203.0
	if math.Abs(x-bx) < 24 && math.Abs(y-by+17) < 22 {
		if inTriangle(x, y, bx+1.5, by-36, bx+1.5, by-5, bx+20, by-5) || inTriangle(x, y, bx-1.5, by-29, bx-1.5, by-5, bx-14, by-5) ||
			(x > bx-0.8 && x < bx+0.8 && y > by-38 && y < by) ||
			(y > by-2.5 && y < by+3.5 && x > bx-18+(y-by+2.5)*0.9 && x < bx+22-(y-by+2.5)*1.1) {
			return ink
		}
	}
	d := math.Hypot(x-cx, y-cy)
	if y < horizon {
		// The sky, from night at the top to gold at the sea.
		t := y / horizon
		c := sky[len(sky)-1].c
		for i := 1; i < len(sky); i++ {
			if t <= sky[i].at {
				c = mix(sky[i-1].c, sky[i].c, (t-sky[i-1].at)/(sky[i].at-sky[i-1].at))
				break
			}
		}
		c = mix(c, hex(0xffdf9a), 0.6*math.Exp(-math.Max(0, d-rad)/60))
		// Stars: one in some cells of a grid, at the top only.
		if y < 80 {
			i, j := math.Floor(x/28), math.Floor(y/20)
			n := i*57 + j*131
			if noise(n) > 0.45 {
				sx, sy := (i+0.2+0.6*noise(n+1))*28, (j+0.2+0.6*noise(n+2))*20
				if math.Hypot(x-sx, y-sy) < 0.6+0.7*noise(n+3) {
					c = mix(c, hex(0xfff4dc), (0.35+0.6*noise(n+4))*(1-y/90))
				}
			}
		}
		// The sun, with bands of cloud across its lower half.
		if d < rad {
			c = mix(hex(0xfff7d6), hex(0xffc85e), (y-cy+rad)/(2*rad))
		}
		for _, b := range [][5]float64{ // x, y, half width, half height, light
			{292, 150, 92, 3.2, 0.2}, {258, 164, 120, 4.2, 0.55}, {310, 177, 150, 3.4, 0.9},
			{118, 96, 74, 5, 0}, {150, 104, 46, 3.5, 0}, {438, 70, 60, 4, 0}, {470, 77, 34, 2.8, 0},
			{452, 128, 52, 3, 0.25}, {92, 142, 44, 2.6, 0.3},
		} {
			ex, ey := (x-b[0])/b[2], (y-b[1])/b[3]
			if ex*ex+ey*ey < 1 {
				c = mix(mix(hex(0x4a2c66), hex(0xc4506b), b[4]), c, 0.12)
			}
		}
		// Birds.
		for _, b := range [][3]float64{{372, 58, 7}, {396, 46, 5.5}, {352, 76, 5}} {
			if nearLine(x, y, b[0], b[1], b[0]-b[2], b[1]-b[2]*0.55, 0.9) || nearLine(x, y, b[0], b[1], b[0]+b[2], b[1]-b[2]*0.55, 0.9) {
				c = mix(c, ink, 0.85)
			}
		}
		// Hills at the two sides.
		if y > horizon-32 {
			sl, sr := math.Sin(x/41+0.5), math.Sin(x/47+2.2)
			left := horizon - (9+15*sl*sl+3*math.Sin(x/9))*smooth(215, 70, x)
			right := horizon - (7+19*sr*sr+3*math.Sin(x/8+1))*smooth(372, 520, x)
			if y > left+0.5 || y > right+0.5 {
				c = hex(0x3a2457)
			}
		}
		// A lighthouse on the hill at the right.
		if inTriangle(x, y, 497, 128, 490, 176, 504, 176) || inBox(x, y, 493.5, 126, 500.5, 131, 1) {
			c = hex(0x2a1a44)
		}
		if math.Hypot(x-497, y-128.5) < 1.8 {
			c = hex(0xfff2b8)
		}
		return c
	}

	// The sea, with the light of the sun in strokes that get wider.
	t := (y - horizon) / (h - horizon)
	c := mix(hex(0x7a4472), hex(0x10173a), math.Pow(t, 0.55))
	c = mix(c, hex(0xf0875c), 0.45*math.Pow(1-t, 4))
	p := math.Pow(t, 0.72) * 15
	k, f := math.Floor(p), p-math.Floor(p)
	half := (rad + 10 - 34*t) * (0.42 + 0.58*noise(k))
	off := (noise(k+9) - 0.5) * 46 * t
	if f < 0.5 && math.Abs(x-cx-off) < half {
		c = mix(hex(0xffe9a6), hex(0xf79a5c), t*1.2)
	} else if f > 0.55 && f < 0.85 {
		// Small lights of the waves, away from the sun.
		cell := math.Floor(x / (30 + 30*t))
		n := cell*13 + k*71
		if noise(n) > 0.62 {
			mid := (cell + 0.25 + 0.5*noise(n+1)) * (30 + 30*t)
			if math.Abs(x-mid) < (5+9*t)*(0.5+noise(n+2)) {
				c = mix(c, hex(0xd9788a), 0.5*math.Exp(-math.Abs(x-cx)/260))
			}
		}
	}
	// The shore in front.
	shore := 268 - 34*math.Exp(-math.Pow((x-36)/96, 2)) - 4*math.Sin(x/17) + 22*smooth(180, 520, x)
	if y > shore {
		return hex(0x0f0b20)
	}
	return c
}

// The letters of the masthead: 5 x 7 dots each.
var dotFont = map[byte][7]string{
	'T': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'R': {"####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"},
	'M': {"#...#", "##.##", "#.#.#", "#.#.#", "#...#", "#...#", "#...#"},
	'I': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "#####"},
	'N': {"#...#", "##..#", "#.#.#", "#..##", "#...#", "#...#", "#...#"},
	'A': {".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'L': {"#....", "#....", "#....", "#....", "#....", "#....", "#####"},
	'S': {".####", "#....", "#....", ".###.", "....#", "....#", "####."},
	'_': {"#####", "#####", "#####", "#####", "#####", "#####", "#####"}, // the cursor
}

const (
	mastW, mastH = 600, 92
	mastText     = "TERMINAL TIMES_"
	mastDot      = 6.0 // pixels for one dot of a letter
)

// mastheadAt is the head of the newsletter: its name in the dots of a
// green screen.
func mastheadAt(x, y float64) rgb {
	c := mix(hex(0x0b1711), hex(0x10241a), y/mastH)
	if y < 3 || y > mastH-3 {
		return hex(0x2fbf71)
	}
	x0, y0 := (mastW-float64(len(mastText))*6*mastDot+mastDot)/2, (mastH-7*mastDot)/2
	col, row := math.Floor((x-x0)/mastDot), math.Floor((y-y0)/mastDot)
	if col >= 0 && row >= 0 && row < 7 && int(col)/6 < len(mastText) && int(col)%6 < 5 {
		if g, ok := dotFont[mastText[int(col)/6]]; ok && g[int(row)][int(col)%6] == '#' {
			// A dot: bright in the middle, with a dark line around it.
			dx, dy := math.Mod(x-x0, mastDot)-mastDot/2, math.Mod(y-y0, mastDot)-mastDot/2
			if math.Max(math.Abs(dx), math.Abs(dy)) < mastDot/2-0.6 {
				c = mix(hex(0x8dffb3), hex(0x35d07c), math.Hypot(dx, dy)/(mastDot/2))
			} else {
				c = hex(0x16553a)
			}
		}
	}
	if math.Mod(y, 3) < 1 {
		c = mix(c, hex(0x000000), 0.22) // the lines of the tube
	}
	return c
}

// terminalAt is a VT100 that shows a mail program: 360 x 250.
func terminalAt(x, y float64) rgb {
	c := mix(hex(0x2c3357), hex(0x1d2140), y/250)
	beige, shade, dark := hex(0xdcd2b8), hex(0xb7ab8e), hex(0x7f7458)
	// The shadow on the desk.
	if ex, ey := (x-180)/150, (y-232)/14; ex*ex+ey*ey < 1 {
		c = mix(c, hex(0x0c0e22), 0.55)
	}
	// The foot and the case.
	if y > 168 && y < 184 && x > 128-(y-168)*0.5 && x < 232+(y-168)*0.5 {
		c = shade
	}
	if inBox(x, y, 62, 16, 298, 172, 12) {
		c = beige
		if y > 160 {
			c = shade
		}
		// The slots at the right, and the name plate.
		if x > 262 && x < 286 && y > 36 && y < 96 && math.Mod(y-36, 8) < 3 {
			c = dark
		}
		if inBox(x, y, 262, 138, 286, 146, 1.5) {
			c = hex(0xa5372f)
		}
	}
	// The screen.
	if inBox(x, y, 78, 30, 250, 156, 14) {
		c = hex(0x8f8468)
	}
	if inBox(x, y, 84, 36, 244, 150, 10) {
		green, glass := hex(0x57f58c), mix(hex(0x0a1a12), hex(0x06100b), math.Hypot(x-164, y-93)/110)
		c = glass
		// 13 lines of 6 pixels: a title bar, a list with one line
		// selected, and the keys at the bottom.
		row, in := math.Floor((y-43)/8), math.Mod(y-43, 8)
		if y >= 43 && row < 13 && in < 5 && x > 92 && x < 236 {
			u := x - 92
			word := func(from, to float64) bool { return u >= from && u < to }
			switch {
			case row == 0:
				// A bar: its text is dark and less high than the bar.
				c = green
				if (word(8, 30) || word(38, 64) || word(112, 136)) && in >= 1 && in < 4 {
					c = mix(green, glass, 0.8)
				}
			case row >= 2 && row <= 8:
				n := row * 17
				lit := word(4, 8) || word(14, 30) || word(36, 36+34*(0.5+0.5*noise(n))) || word(80, 80+60*(0.35+0.65*noise(n+1)))
				if row == 4 {
					c = green
					if lit && in >= 1 && in < 4 {
						c = mix(green, glass, 0.8)
					}
				} else if lit {
					c = green
				}
			case row >= 11:
				for i := 0.0; i < 4; i++ {
					if word(i*36, i*36+6) {
						c = green
					} else if word(i*36+9, i*36+9+18*(0.6+0.4*noise(i+row*5))) {
						c = mix(green, glass, 0.35)
					}
				}
			}
		}
		if math.Mod(y, 2) < 1 {
			c = mix(c, hex(0x000000), 0.18)
		}
	}
	// The keyboard: four rows of keys.
	if inBox(x, y, 44, 196, 316, 236, 6) {
		c = beige
		if y > 229 {
			c = shade
		}
		row, in := math.Floor((y-201)/7), math.Mod(y-201, 7)
		if y >= 201 && row < 4 && in < 5 {
			x0, x1 := 52+row*3, 252-row*2
			if row == 3 {
				x0, x1 = 96, 220 // the space bar
			}
			if x >= x0 && x < x1 && (row == 3 || math.Mod(x-x0, 10) < 8) {
				c = hex(0x4a4538)
			}
			// The number keys at the right.
			if row < 4 && x >= 268 && x < 308 && math.Mod(x-268, 10) < 8 {
				c = hex(0x4a4538)
			}
		}
	}
	return c
}
