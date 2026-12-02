package main

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func markerCanvas(b hlBand) *image.RGBA {
	c := image.NewRGBA(image.Rect(0, 0, 1264, 200))
	draw.Draw(c, c.Bounds(), image.White, image.Point{}, draw.Src)
	markerStroke(c, b, 1264)
	return c
}

// A stroke that is extended keeps every pixel it had, away from the end
// that moved: that is what lets a selection grow without being redrawn.
func TestMarkerStrokeGrowsInPlace(t *testing.T) {
	col := color.RGBA{255, 232, 110, 255}
	short := markerCanvas(hlBand{R: image.Rect(100, 70, 500, 130), Seed: 77, Col: col})
	long := markerCanvas(hlBand{R: image.Rect(100, 70, 900, 130), Seed: 77, Col: col})
	inked := 0
	for y := 0; y < 200; y++ {
		for x := 0; x < 500-markerOver; x++ {
			if short.RGBAAt(x, y) != long.RGBAAt(x, y) {
				t.Fatalf("pixel %d,%d changed when the stroke was extended", x, y)
			}
			if short.RGBAAt(x, y) != (color.RGBA{255, 255, 255, 255}) {
				inked++
			}
		}
	}
	if inked < 300*50 {
		t.Fatalf("stroke barely drew: %d pixels", inked)
	}
	// and it stays inside what a repaint allows for
	box := image.Rect(100, 70, 900, 130).Inset(-markerOver)
	for y := 0; y < 200; y++ {
		for x := 0; x < 1264; x++ {
			if !image.Pt(x, y).In(box) && long.RGBAAt(x, y) != (color.RGBA{255, 255, 255, 255}) {
				t.Fatalf("ink at %d,%d, outside the repaint allowance", x, y)
			}
		}
	}
	// different lines are different strokes
	other := markerCanvas(hlBand{R: image.Rect(100, 70, 900, 130), Seed: 78, Col: col})
	same := true
	for y := 50; y < 150 && same; y++ {
		for x := 80; x < 920; x++ {
			if other.RGBAAt(x, y) != long.RGBAAt(x, y) {
				same = false
				break
			}
		}
	}
	if same {
		t.Fatal("two seeds drew the same stroke")
	}
}

func TestBandsDifferOnlyTheStretchThatMoved(t *testing.T) {
	col := color.RGBA{1, 2, 3, 255}
	a := []hlBand{{R: image.Rect(100, 70, 500, 130), Seed: 5, Col: col}}
	b := []hlBand{{R: image.Rect(100, 70, 640, 130), Seed: 5, Col: col}}
	got := bandsDiffer(a, b)
	if got.Min.X != 500-markerOver || got.Max.X != 640+markerOver {
		t.Fatalf("repaint %v, want only the new stretch", got)
	}
	if !bandsDiffer(a, a).Empty() {
		t.Fatal("identical strokes need no repaint")
	}
}
