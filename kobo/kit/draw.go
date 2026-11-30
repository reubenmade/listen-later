package kit

import (
	"image"
	"image/color"
	"image/draw"
)

// Mono drawing primitives on the RGBA canvas. Ink is grayscale: 0 = black,
// 255 = white. The Kaleido panel is colour-capable, but reading UIs are mono;
// use RGBA directly for colour figures.
const (
	BLACK uint8 = 0
	WHITE uint8 = 255
	GRAY  uint8 = 122
	LGRAY uint8 = 200
)

func PutPx(c *image.RGBA, x, y int, g uint8) {
	if !(image.Pt(x, y).In(c.Bounds())) {
		return
	}
	i := c.PixOffset(x, y)
	c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = g, g, g, 255
}

// PutRGB sets a colour pixel (for figures on the Kaleido panel).
func PutRGB(c *image.RGBA, x, y int, r, g, b uint8) {
	if !(image.Pt(x, y).In(c.Bounds())) {
		return
	}
	i := c.PixOffset(x, y)
	c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = r, g, b, 255
}

// Luma returns 0..255 brightness at (x, y); off-canvas reads as white.
func Luma(c *image.RGBA, x, y int) uint8 {
	if !(image.Pt(x, y).In(c.Bounds())) {
		return 255
	}
	return c.Pix[c.PixOffset(x, y)+1] // green approximates luma for mono ink
}

func FillRect(c *image.RGBA, r image.Rectangle, g uint8) {
	r = r.Intersect(c.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := c.PixOffset(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = g, g, g, 255
			i += 4
		}
	}
}

// FillRGB fills a rect with a colour (highlight tints, figure fills).
func FillRGB(c *image.RGBA, r image.Rectangle, col color.RGBA) {
	r = r.Intersect(c.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := c.PixOffset(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = col.R, col.G, col.B, 255
			i += 4
		}
	}
}

// InvertRect flips every pixel in r — selection feedback and button flashes.
func InvertRect(c *image.RGBA, r image.Rectangle) {
	r = r.Intersect(c.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := c.PixOffset(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x++ {
			c.Pix[i], c.Pix[i+1], c.Pix[i+2] = 255-c.Pix[i], 255-c.Pix[i+1], 255-c.Pix[i+2]
			i += 4
		}
	}
}

// HLine draws a horizontal rule of thickness w with its top at y.
func HLine(c *image.RGBA, x0, x1, y, w int, g uint8) {
	FillRect(c, image.Rect(x0, y, x1, y+w), g)
}

// ThickLine draws a w-px line (w=1 falls through to Line).
func ThickLine(c *image.RGBA, x0, y0, x1, y1, w int, g uint8) {
	if w <= 1 {
		Line(c, x0, y0, x1, y1, g)
		return
	}
	BrushLine(c, x0, y0, x1, y1, w/2, g)
}

// ThickLineRGB is ThickLine in colour.
func ThickLineRGB(c *image.RGBA, x0, y0, x1, y1, w int, col color.RGBA) {
	dx := iabs(x1 - x0)
	dy := iabs(y1 - y0)
	steps := imax(imax(dx, dy), 1)
	r := imax(w/2, 0)
	for i := 0; i <= steps; i++ {
		cx, cy := x0+(x1-x0)*i/steps, y0+(y1-y0)*i/steps
		for oy := -r; oy <= r; oy++ {
			for ox := -r; ox <= r; ox++ {
				if ox*ox+oy*oy <= r*r {
					PutRGB(c, cx+ox, cy+oy, col.R, col.G, col.B)
				}
			}
		}
	}
}

// Circle draws a ring of radius r and thickness w.
func Circle(c *image.RGBA, cx, cy, r, w int, g uint8) {
	ro, ri := r*r, (r-w)*(r-w)
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			d := dx*dx + dy*dy
			if d <= ro && d >= ri {
				PutPx(c, cx+dx, cy+dy, g)
			}
		}
	}
}

// DrawImage blits img with its top-left at (x, y), clipped to the canvas.
func DrawImage(c *image.RGBA, img image.Image, x, y int) {
	b := img.Bounds()
	draw.Draw(c, image.Rect(x, y, x+b.Dx(), y+b.Dy()), img, b.Min, draw.Src)
}

// Frame draws a rectangular outline of thickness t.
func Frame(c *image.RGBA, x, y, w, h, t int, g uint8) {
	FillRect(c, image.Rect(x, y, x+w, y+t), g)
	FillRect(c, image.Rect(x, y+h-t, x+w, y+h), g)
	FillRect(c, image.Rect(x, y, x+t, y+h), g)
	FillRect(c, image.Rect(x+w-t, y, x+w, y+h), g)
}

// Stamp draws a filled disc of radius r — one pen dab.
func Stamp(c *image.RGBA, cx, cy, r int, g uint8) {
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if dx*dx+dy*dy <= r*r {
				PutPx(c, cx+dx, cy+dy, g)
			}
		}
	}
}

// BrushLine stamps discs along the segment — how pen ink and traced hands are
// stroked.
func BrushLine(c *image.RGBA, x0, y0, x1, y1, r int, g uint8) {
	dx := iabs(x1 - x0)
	dy := iabs(y1 - y0)
	steps := imax(imax(dx, dy), 1)
	for i := 0; i <= steps; i++ {
		Stamp(c, x0+(x1-x0)*i/steps, y0+(y1-y0)*i/steps, r, g)
	}
}

// Line draws a 1px Bresenham line (for plots and rules).
func Line(c *image.RGBA, x0, y0, x1, y1 int, g uint8) {
	dx := iabs(x1 - x0)
	dy := -iabs(y1 - y0)
	sx, sy := 1, 1
	if x0 > x1 {
		sx = -1
	}
	if y0 > y1 {
		sy = -1
	}
	err := dx + dy
	for {
		PutPx(c, x0, y0, g)
		if x0 == x1 && y0 == y1 {
			return
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

// CopyRect snapshots a rect's raw canvas bytes (for save-under panels and the
// suspend save/restore).
func CopyRect(c *image.RGBA, r image.Rectangle) []byte {
	r = r.Intersect(c.Bounds())
	out := make([]byte, 0, r.Dx()*r.Dy()*4)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		s := c.PixOffset(r.Min.X, y)
		out = append(out, c.Pix[s:s+r.Dx()*4]...)
	}
	return out
}

// PasteRect puts back bytes captured by CopyRect with the same geometry.
func PasteRect(c *image.RGBA, r image.Rectangle, data []byte) {
	r = r.Intersect(c.Bounds())
	rowLen := r.Dx() * 4
	for i, y := 0, r.Min.Y; y < r.Max.Y; i, y = i+1, y+1 {
		s := c.PixOffset(r.Min.X, y)
		copy(c.Pix[s:s+rowLen], data[i*rowLen:(i+1)*rowLen])
	}
}

// ---- small int helpers (kept unexported/prefixed so they don't collide with
// an experiment's own min/max) ----

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func imax(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func imin(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Clamp constrains v to [lo, hi].
func Clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
