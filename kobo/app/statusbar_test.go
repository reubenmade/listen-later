//go:build sim

package main

import (
	"os"
	"testing"
)

// A tap on the status bar opens the control centre on every page that shows
// the bar, the pages opened from the control centre included.
func TestStatusBarOverModalPages(t *testing.T) {
	InitFonts()
	d := NewSimDisplay(t.TempDir(), 1264, 1680)
	a := NewApp(d, OpenStore(t.TempDir()))
	a.Push(NewPager())
	tap := func(x, y int) {
		a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
		a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	}
	pages := map[string]func(){
		"battery":    func() { a.ShowModal(NewBatteryPage(a)) },
		"scratchpad": func() { openScratchpad(a) },
		"claude":     func() { openBuilder(a) },
	}
	for name, open := range pages {
		open()
		tap(a.W/2, StatusBarH/2)
		if _, ok := a.modal.(*ControlCenter); !ok {
			t.Errorf("%s: a tap on the status bar left %T open, not the control centre", name, a.modal)
		}
		a.CloseModal()
	}

	// a stroke that wanders up onto the bar is still the page's
	openScratchpad(a)
	a.Dispatch(Touch{Kind: TouchDown, X: 600, Y: 400, Pen: true, Pressure: 2000})
	a.Dispatch(Touch{Kind: TouchMove, X: 600, Y: 200, Pen: true, Pressure: 2000})
	a.Dispatch(Touch{Kind: TouchMove, X: 600, Y: 20, Pen: true, Pressure: 2000})
	a.Dispatch(Touch{Kind: TouchUp, X: 600, Y: 20, Pen: true})
	if _, ok := a.modal.(*NoteView); !ok {
		t.Fatalf("a stroke ending on the bar left %T open", a.modal)
	}
	// and leaving for the control centre keeps it
	tap(a.W/2, StatusBarH/2)
	if _, err := os.Stat(scratchPath(a.Store)); err != nil {
		t.Errorf("the scratchpad was not saved on the way to the control centre: %v", err)
	}
}
