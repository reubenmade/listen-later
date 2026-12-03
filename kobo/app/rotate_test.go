//go:build sim

package main

import (
	"path/filepath"
	"testing"
)

// Turning the device with the control centre open turns it: the panel is
// rebuilt for the new shape rather than holding the turn back. A keyboard
// (typing in progress) still holds it until it closes.
func TestRotateWithControlCentreOpen(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	d := NewSimDisplay(filepath.Join(dir, "out"), 1264, 1680)
	a := NewApp(d, OpenStore(filepath.Join(dir, "data")))
	a.stack = append(a.stack, NewPager())
	a.Render(RefreshFull)
	savedAuto, savedPending := AutoRotate, pendingTurn
	defer func() { AutoRotate, pendingTurn = savedAuto, savedPending; a.SetTurn(0) }()
	AutoRotate = true

	a.ShowModal(NewControlCenter(a))
	a.Orient(1)
	a.rotateTick()
	if a.D.Turn() != 1 || a.W <= a.H {
		t.Fatalf("control centre held the turn back: turn %d, %dx%d", a.D.Turn(), a.W, a.H)
	}
	cc, ok := a.modal.(*ControlCenter)
	if !ok {
		t.Fatalf("control centre closed by the turn: modal %T", a.modal)
	}
	if cc.Rect().Dx() != a.W || cc.Rect().Max.Y > a.H {
		t.Fatalf("control centre not laid out for landscape: %v in %dx%d", cc.Rect(), a.W, a.H)
	}
	for _, tl := range cc.tiles {
		if tl.r.Max.X > a.W {
			t.Fatalf("tile %q off the canvas: %v", tl.label, tl.r)
		}
	}
	d.Snap("cc-turned-landscape")

	// the sheets the control centre opens follow too, and back to portrait
	for _, m := range []Modal{NewWifiPanel(a), NewBTPanel(a),
		NewListSheet(a, "Wake to sync", []sheetItem{{Label: "Morning sync  off"}})} {
		a.ShowModal(m)
		turn := (a.D.Turn() + 1) % 4
		a.Orient(turn)
		a.rotateTick()
		if a.D.Turn() != turn || a.modal == nil {
			t.Fatalf("%T: turn %d (want %d), modal %v", m, a.D.Turn(), turn, a.modal)
		}
		if r := a.modal.(sizedModal).Rect(); r.Dx() != a.W || r.Min.Y < 0 || r.Max.Y > a.H {
			t.Fatalf("%T not laid out for %dx%d: %v", m, a.W, a.H, r)
		}
	}
	wifiPanelOpen = false

	a.ShowModal(NewKeyboard(a, "Search", func(string) {}))
	before := a.D.Turn()
	a.Orient((before + 1) % 4)
	a.rotateTick()
	if a.D.Turn() != before {
		t.Fatalf("keyboard torn away by a turn")
	}
	a.CloseModal()
	a.rotateTick()
	if a.D.Turn() != (before+1)%4 {
		t.Fatalf("turn not applied once the keyboard closed")
	}
}
