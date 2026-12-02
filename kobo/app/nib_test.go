package main

import (
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// Harder pressure is a wider line, speed thins it, and a device with no
// pressure gets points with no width (drawn as ink always was).
func TestNibWidths(t *testing.T) {
	width := func(pressure int, stepPx int) int {
		var nb Nib
		var p [3]int
		for i := 0; i < 40; i++ {
			p = nb.Point(100+i*stepPx, 100, pressure, int64(i)*5000)
		}
		return p[2]
	}
	light, firm, heavy := width(300, 1), width(1500, 1), width(3500, 1)
	if !(light < firm && firm < heavy) {
		t.Errorf("widths do not grow with pressure: %d %d %d", light, firm, heavy)
	}
	if light < int(nibMin*10) || heavy > int(nibMax*10)+1 {
		t.Errorf("widths outside the nib's range: %d .. %d", light, heavy)
	}
	if fast := width(1500, 14); fast >= firm {
		t.Errorf("a fast line (%d) is not finer than a slow one (%d)", fast, firm)
	}
	if w := width(0, 1); w != 0 {
		t.Errorf("no pressure gave width %d, want 0", w)
	}
}

// Ink saved before points carried a width still loads, and is drawn.
func TestInkOldPoints(t *testing.T) {
	var n Note
	if err := json.Unmarshal([]byte(`{"type":"pen","strokes":[[[10,10],[60,40],[110,10]]]}`), &n); err != nil {
		t.Fatal(err)
	}
	if len(n.Strokes) != 1 || n.Strokes[0][1] != [3]int{60, 40, 0} {
		t.Fatalf("old stroke read as %v", n.Strokes)
	}
	c := image.NewRGBA(image.Rect(0, 0, 120, 50))
	draw.Draw(c, c.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	InkStroke(c, n.Strokes[0], func(p [3]int) (float64, float64) { return float64(p[0]), float64(p[1]) }, 1, c.Bounds())
	if c.RGBAAt(60, 32).R > 100 { // the corner is rounded: the line passes just inside it
		t.Errorf("the stroke was not drawn past its middle point")
	}
}

// A stroke drawn a point at a time (as it is written) and one drawn whole
// (as it is redrawn later) are the same pixels: lifting the pen changes
// nothing.
func TestInkLiveIsFinal(t *testing.T) {
	blank := func() *image.RGBA {
		c := image.NewRGBA(image.Rect(0, 0, 300, 120))
		draw.Draw(c, c.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		return c
	}
	var nb Nib
	var pts [][3]int
	live := blank()
	var pen inkPen
	for i := 0; i < 50; i++ {
		p := nb.Point(20+i*5, 60+(i%7)*6-18, 400+i*50, int64(i)*6000)
		pts = append(pts, p)
		pen.add(live, float64(p[0]), float64(p[1]), inkW(p[2]), live.Bounds())
	}
	pen.end(live, live.Bounds())
	whole := blank()
	InkStroke(whole, pts, func(p [3]int) (float64, float64) { return float64(p[0]), float64(p[1]) }, 1, whole.Bounds())
	for i := range live.Pix {
		if live.Pix[i] != whole.Pix[i] {
			t.Fatalf("live and redrawn ink differ at byte %d", i)
		}
	}
}
