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
