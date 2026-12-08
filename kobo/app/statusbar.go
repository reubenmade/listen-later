package main

import (
	"fmt"
	"image"
	"time"
)

// StatusBarH is the height reserved at the top of every screen.
const StatusBarH = 56

// statusTapSlop extends the bar's tap target below its drawn edge.
const statusTapSlop = 30

// DrawStatusBar renders time / frontlight / battery across the top.
// Returns the bar's rect so callers can partial-refresh just this region.
func DrawStatusBar(a *App) image.Rectangle {
	c := a.D.Canvas()
	r := image.Rect(0, 0, a.W, StatusBarH)
	FillRect(c, r, 255)

	DrawStringTop(c, Body, time.Now().Format("Mon 2 Jan  15:04"), 24, 8, 0)

	if pct, charging := BatteryStatus(); pct >= 0 {
		// battery icon: outline + nub + fill level
		bx := a.W - 24 - 54
		br := image.Rect(bx, 16, bx+48, 40)
		StrokeRect(c, br, 2, 0)
		FillRect(c, image.Rect(br.Max.X, 22, br.Max.X+5, 34), 0)
		inner := br.Inset(4)
		FillRect(c, image.Rect(inner.Min.X, inner.Min.Y, inner.Min.X+inner.Dx()*pct/100, inner.Max.Y), 0)
		label := fmt.Sprintf("%d%%", pct)
		if charging {
			label = "+" + label
		}
		lx := bx - Measure(Small, label) - 10
		DrawStringTop(c, Small, label, lx, 14, 0)
		// radios, left of the battery: Wi-Fi (struck through when down) and
		// Bluetooth (always struck for now — it only works in Kobo mode)
		drawWifiIcon(c, lx-46, 40, 24, 0, WifiUp())
		drawBTIcon(c, lx-106, 28, 15, 0, false)
		if WifiKept() { // the dev setting that must not be forgotten
			DrawStringTop(c, Small, "wifi kept on", lx-140-Measure(Small, "wifi kept on"), 14, 0)
		}
	}

	HLine(c, 0, a.W, r.Max.Y-2, 2, 140)
	return r
}

func statusBarRect(a *App) image.Rectangle { return image.Rect(0, 0, a.W, StatusBarH) }

// HandleStatusBarTap: a tap anywhere on the bar opens the control center.
// Returns true if the tap was consumed.
func HandleStatusBarTap(a *App, t Touch) bool {
	// A finger aiming at a 56px bar lands below it as often as on it.
	if t.Y >= StatusBarH+statusTapSlop {
		return false
	}
	a.ShowModal(NewControlCenter(a))
	return true
}

// barPage is a full-screen modal that draws the status bar itself (the
// Battery page).
type barPage interface{ drawsStatusBar() bool }

// leaver is a modal with something to keep before the control centre
// replaces it (a note's unsaved words).
type leaver interface{ leave(a *App) }

// barUnderModal: the status bar is on screen while this modal is open, so a
// tap on it must work as it does everywhere else. That is a page that draws
// the bar itself, or one laid out just under it (the scratchpad, Claude)
// over a screen that is showing it.
func (a *App) barUnderModal() bool {
	switch m := a.modal.(type) {
	case nil, *ControlCenter:
		return false
	case barPage:
		return m.drawsStatusBar()
	case sizedModal:
		return m.Rect().Min.Y == StatusBarH && !a.immersive()
	}
	return false
}

// modalBarTouch opens the control centre from a tap on the status bar while
// a modal page is open. Only a touch that comes down on the bar itself counts
// (no slop below it: that is the page's own header), so a stroke or a drag
// that wanders up onto it is still the page's. Returns true if the touch was
// the bar's.
func (a *App) modalBarTouch(t Touch) bool {
	switch t.Kind {
	case TouchDown:
		a.barDown = a.modal != nil && t.Y < StatusBarH && a.barUnderModal()
		return a.barDown
	case TouchUp:
		if !a.barDown {
			return false
		}
		a.barDown = false
		if t.Y < StatusBarH+statusTapSlop && a.modal != nil {
			if l, ok := a.modal.(leaver); ok {
				l.leave(a)
			}
			a.ShowModal(NewControlCenter(a))
		}
		return true
	}
	return a.barDown
}
