package main

import (
	"image"
	"time"
)

// The screen left showing while the device is asleep: the day's overview
// (the home feed, as it stood at the last sync), under a band that says it
// is asleep. E-ink holds an image for free, so the sleeping device is a
// page worth glancing at — today's agenda and to-dos, not a logo.
func drawSleepScreen(a *App, c *image.RGBA) {
	b := c.Bounds()
	FillRect(c, b, 255)
	var dash *Dashboard
	if len(a.stack) > 0 {
		if p, ok := a.stack[0].(*Pager); ok {
			dash = p.dash
		}
	}
	if dash != nil && c == a.D.Canvas() {
		dash.Render(a)
		dash.hits = nil // nothing here is tappable
	} else {
		DrawStringTop(c, H1, "reubenOS", 80, b.Dy()/2-90, 0)
	}
	// the status bar's place: asleep, since when, and how to wake
	FillRect(c, image.Rect(0, 0, b.Dx(), StatusBarH), 0)
	left := "ASLEEP  ·  since " + time.Now().Format("Mon 2 Jan 15:04")
	DrawTracked(c, Small, left, 30, (StatusBarH-Small.Line)/2, 255, 2)
	right := "power button or cover to wake"
	DrawStringTop(c, Small, right, b.Dx()-30-Measure(Small, right), (StatusBarH-Small.Line)/2, 255)
}
