package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"

	"github.com/abbyssoul/q-cast/internal/app"
)

const size = 44

// shape says whether the point belongs to the drawing. Each state has a
// different outline or content, so that colour isn't needed to tell them apart.
func shape(s app.State, x, y float64) bool {
	in := func(x0, y0, x1, y1 float64) bool { return x >= x0 && x < x1 && y >= y0 && y < y1 }
	tablet := in(8, 2, 36, 42) && !in(12, 6, 32, 38)
	slash := math.Abs((x - 22) + (y-22)*0.72)
	switch s {
	case app.Absent: // crossed out
		return (tablet && slash > 5) || (slash < 2.2 && in(4, 0, 40, 44))
	case app.Connecting: // three dots
		return tablet || in(14, 20, 18, 24) || in(20, 20, 24, 24) || in(26, 20, 30, 24)
	case app.Connected: // lines of writing
		return tablet || in(15, 12, 29, 15) || in(15, 19, 29, 22) || in(15, 26, 24, 29)
	case app.Casting: // filled, with a play sign cut out
		play := x >= 17 && x <= 29 && math.Abs(y-22) <= (29-x)*0.75
		return in(8, 2, 36, 42) && !play
	case app.Problem: // exclamation mark
		return tablet || in(20, 11, 24, 25) || in(20, 29, 24, 33)
	default: // plain tablet
		return tablet
	}
}

// icon draws the state in white with a dark edge, to be visible on any top bar.
func icon(s app.State) []byte {
	m := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			px, py := float64(x)+.5, float64(y)+.5
			if shape(s, px, py) {
				m.Set(x, y, color.NRGBA{242, 242, 242, 255})
				continue
			}
			for _, d := range [][2]float64{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				if shape(s, px+d[0], py+d[1]) {
					m.Set(x, y, color.NRGBA{0, 0, 0, 110})
					break
				}
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		panic(err) // can't happen: the image is valid and the buffer takes it all
	}
	return b.Bytes()
}
