package main

import (
	"image"
	"image/color"
	"math"
)

// Drawing primitives on an RGBA canvas (the Libra Colour has a Kaleido 3
// colour panel). Grayscale helpers take g: 0 = black, 255 = white.

func FillRGB(c *image.RGBA, r image.Rectangle, col color.RGBA) {
	r = r.Intersect(c.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := c.PixOffset(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			c.Pix[i] = col.R
			c.Pix[i+1] = col.G
			c.Pix[i+2] = col.B
			c.Pix[i+3] = 255
			i += 4
		}
	}
}

func FillRect(c *image.RGBA, r image.Rectangle, g uint8) {
	FillRGB(c, r, color.RGBA{g, g, g, 255})
}

func StrokeRect(c *image.RGBA, r image.Rectangle, w int, g uint8) {
	FillRect(c, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+w), g)
	FillRect(c, image.Rect(r.Min.X, r.Max.Y-w, r.Max.X, r.Max.Y), g)
	FillRect(c, image.Rect(r.Min.X, r.Min.Y, r.Min.X+w, r.Max.Y), g)
	FillRect(c, image.Rect(r.Max.X-w, r.Min.Y, r.Max.X, r.Max.Y), g)
}

func InvertRect(c *image.RGBA, r image.Rectangle) {
	r = r.Intersect(c.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := c.PixOffset(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			c.Pix[i] = 255 - c.Pix[i]
			c.Pix[i+1] = 255 - c.Pix[i+1]
			c.Pix[i+2] = 255 - c.Pix[i+2]
			i += 4
		}
	}
}

func HLine(c *image.RGBA, x0, x1, y, w int, g uint8) {
	FillRect(c, image.Rect(x0, y, x1, y+w), g)
}

// Line draws a thick line segment (used for pen strokes).
func Line(c *image.RGBA, x0, y0, x1, y1, w int, g uint8) {
	dx := abs(x1 - x0)
	dy := abs(y1 - y0)
	sx, sy := 1, 1
	if x0 > x1 {
		sx = -1
	}
	if y0 > y1 {
		sy = -1
	}
	err := dx - dy
	for {
		FillRect(c, image.Rect(x0-w/2, y0-w/2, x0+w/2+1, y0+w/2+1), g)
		if x0 == x1 && y0 == y1 {
			return
		}
		e2 := 2 * err
		if e2 > -dy {
			err -= dy
			x0 += sx
		}
		if e2 < dx {
			err += dx
			y0 += sy
		}
	}
}

func CircleRGB(c *image.RGBA, cx, cy, r, w int, col color.RGBA) {
	set := func(px, py int) {
		if image.Pt(px, py).In(c.Bounds()) {
			i := c.PixOffset(px, py)
			c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = col.R, col.G, col.B, 255
		}
	}
	for t := -w / 2; t <= w/2; t++ {
		rr := r + t
		x, y, err := rr, 0, 0
		for x >= y {
			for _, p := range [][2]int{{x, y}, {y, x}, {-y, x}, {-x, y}, {-x, -y}, {-y, -x}, {y, -x}, {x, -y}} {
				set(cx+p[0], cy+p[1])
			}
			y++
			err += 1 + 2*y
			if 2*(err-x)+1 > 0 {
				x--
				err += 1 - 2*x
			}
		}
	}
}

func Circle(c *image.RGBA, cx, cy, r, w int, g uint8) {
	CircleRGB(c, cx, cy, r, w, color.RGBA{g, g, g, 255})
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ---- ink

// InkLine draws a round-ended, anti-aliased pen segment of the given width
// (in pixels, fractional), only darkening what is there and only inside
// clip. Hard-edged square stamps look ragged at this panel's resolution;
// this is what handwriting is drawn with.
func InkLine(c *image.RGBA, x0, y0, x1, y1, width float64, clip image.Rectangle) {
	r := width / 2
	clip = clip.Intersect(c.Bounds())
	minX, maxX := int(math.Floor(math.Min(x0, x1)-r-1)), int(math.Ceil(math.Max(x0, x1)+r+1))
	minY, maxY := int(math.Floor(math.Min(y0, y1)-r-1)), int(math.Ceil(math.Max(y0, y1)+r+1))
	minX, minY = max(minX, clip.Min.X), max(minY, clip.Min.Y)
	maxX, maxY = min(maxX, clip.Max.X-1), min(maxY, clip.Max.Y-1)
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px, py := float64(x)+0.5-x0, float64(y)+0.5-y0
			t := 0.0
			if l2 > 0 {
				t = math.Max(0, math.Min(1, (px*dx+py*dy)/l2))
			}
			d := math.Hypot(px-t*dx, py-t*dy)
			cov := r + 0.5 - d // 1 inside the stroke, falling to 0 across one pixel at its edge
			if cov <= 0 {
				continue
			}
			v := uint8(0)
			if cov < 1 {
				v = uint8(255 * (1 - cov))
			}
			i := c.PixOffset(x, y)
			if c.Pix[i] > v { // ink only ever darkens
				c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = v, v, v, 255
			}
		}
	}
}

// InkStroke draws a whole pen stroke through pts, rounding the corners
// between samples so that it reads as a curve and not a run of straight
// pieces. at maps a stored point to the canvas.
func InkStroke(c *image.RGBA, pts [][2]int, at func(p [2]int) (float64, float64), width float64, clip image.Rectangle) {
	if len(pts) == 0 {
		return
	}
	x0, y0 := at(pts[0])
	if len(pts) == 1 {
		InkLine(c, x0, y0, x0, y0, width, clip)
		return
	}
	px, py := x0, y0 // where the pen is
	for i := 1; i < len(pts); i++ {
		cx, cy := at(pts[i])
		if i == len(pts)-1 {
			InkLine(c, px, py, cx, cy, width, clip)
			break
		}
		nx, ny := at(pts[i+1])
		ex, ey := (cx+nx)/2, (cy+ny)/2 // curve to the midpoint, bending toward the sample
		const steps = 4
		for s := 1; s <= steps; s++ {
			t := float64(s) / steps
			qx := (1-t)*(1-t)*px + 2*(1-t)*t*cx + t*t*ex
			qy := (1-t)*(1-t)*py + 2*(1-t)*t*cy + t*t*ey
			InkLine(c, px, py, qx, qy, width, clip)
			px, py = qx, qy
		}
	}
}

// InkWidth is the pen's line width on this panel.
const InkWidth = 3.4
