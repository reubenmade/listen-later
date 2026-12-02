package main

import (
	"image"
	"image/draw"
	"log"
	"math"
	"os"

	xdraw "golang.org/x/image/draw"
)

// Figures. Two things make a picture look right on this panel: scaling it
// with a proper filter (the cheap one aliases badly at 300 ppi), and using
// the full tonal range — web images that sit in the middle greys come out
// muddy behind the colour filter, so the levels are stretched to fit.

// loadFigure decodes an image file.
func loadFigure(path string) image.Image {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	src, _, err := image.Decode(file)
	if err != nil {
		log.Printf("figure %s: %v", path, err)
		return nil
	}
	return src
}

// scaleFigure renders src at w×h, levels stretched.
func scaleFigure(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	stretchLevels(dst)
	return dst
}

// stretchLevels maps the darkest and lightest half-percent of the picture to
// black and white. Pictures that already span the range are left alone.
func stretchLevels(m *image.RGBA) {
	var hist [256]int
	n := 0
	for i := 0; i+3 < len(m.Pix); i += 4 {
		y := (299*int(m.Pix[i]) + 587*int(m.Pix[i+1]) + 114*int(m.Pix[i+2])) / 1000
		hist[y]++
		n++
	}
	if n == 0 {
		return
	}
	cut := n / 200
	lo, hi := 0, 255
	for acc := 0; lo < 255; lo++ {
		if acc += hist[lo]; acc > cut {
			break
		}
	}
	for acc := 0; hi > 0; hi-- {
		if acc += hist[hi]; acc > cut {
			break
		}
	}
	if hi-lo < 48 || (lo < 6 && hi > 249) { // near-flat art, or nothing to gain
		return
	}
	var lut [256]uint8
	for v := range lut {
		lut[v] = uint8(clamp((v-lo)*255/(hi-lo), 0, 255))
	}
	for i := 0; i+3 < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2] = lut[m.Pix[i]], lut[m.Pix[i+1]], lut[m.Pix[i+2]]
	}
}

// ImageView shows one figure as large as the screen allows — turned on its
// side when that is bigger. Any tap closes it.
type ImageView struct {
	img *image.RGBA
}

// NewImageView returns nil if the file can't be shown.
func NewImageView(a *App, path string) *ImageView {
	src := loadFigure(path)
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil
	}
	fit := func(w, h int) float64 { return math.Min(float64(a.W)/float64(w), float64(a.H)/float64(h)) }
	if fit(h, w) > fit(w, h)*1.15 { // clearly bigger sideways: turn it clockwise
		flat := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(flat, flat.Bounds(), src, b.Min, draw.Src)
		rot := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				s, d := flat.PixOffset(x, y), rot.PixOffset(h-1-y, x)
				copy(rot.Pix[d:d+4], flat.Pix[s:s+4])
			}
		}
		src, w, h = rot, h, w
	}
	k := math.Min(fit(w, h), 3) // a thumbnail blown up further is only blur
	return &ImageView{img: scaleFigure(src, max(int(float64(w)*k), 1), max(int(float64(h)*k), 1))}
}

func (v *ImageView) Render(a *App) {
	c := a.D.Canvas()
	FillRect(c, a.D.Bounds(), 255)
	b := v.img.Bounds()
	at := image.Pt((a.W-b.Dx())/2, (a.H-b.Dy())/2)
	draw.Draw(c, b.Add(at), v.img, image.Point{}, draw.Src)
}

func (v *ImageView) Touch(a *App, t Touch) {
	if t.Kind == TouchUp {
		a.modal = nil
		a.Render(RefreshColorFull) // back to a page that has the figure on it
	}
}

// showFigure opens the viewer on a figure file.
func showFigure(a *App, path string) {
	if v := NewImageView(a, path); v != nil {
		a.modal = v
		a.Render(RefreshColorFull)
	}
}
