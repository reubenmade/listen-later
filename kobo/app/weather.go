package main

import (
	"fmt"
	"image"
	"math"
	"strings"
)

// The weather card: now (large), the rest of today, then the next hours and
// days as strips of small icons. An agent sends numbers and one of a closed
// set of conditions; the icons are drawn here, in line, the way the rest of
// the screen is.

type wxNow struct {
	Temp      float64  `json:"temp"`
	Condition string   `json:"condition"`
	FeelsLike *float64 `json:"feels_like"`
}

type wxToday struct {
	High       *float64 `json:"high"`
	Low        *float64 `json:"low"`
	RainChance *int     `json:"rain_chance"`
	Summary    string   `json:"summary"`
}

type wxHour struct {
	Time       string  `json:"time"`
	Temp       float64 `json:"temp"`
	Condition  string  `json:"condition"`
	RainChance *int    `json:"rain_chance"`
}

type wxDay struct {
	Day        string  `json:"day"`
	High       float64 `json:"high"`
	Low        float64 `json:"low"`
	Condition  string  `json:"condition"`
	RainChance *int    `json:"rain_chance"`
}

func deg(v float64) string { return fmt.Sprintf("%d°", int(math.Round(v))) }

// drawWeather paints the body of a weather card from y down; returns the y
// below it. Compact: the card says a lot in little room, so it should take
// little — now and the day's range on one row, the summary in small type,
// then the next hours and the next days side by side in one strip (on two
// rows only when the card is too narrow for both). "as of" is in the card's
// label row (drawCard).
//
// At half width (narrow) the place moves to the small line, and the strip
// keeps only the next hours that fit: the next days are left out, so the
// card stays short enough to share its row.
func drawWeather(c *image.RGBA, b *cardBody, x0, x1, y int) int {
	if b.Now == nil {
		return y
	}
	// now: icon, temperature, what it is like
	const big = 72
	drawWxIcon(c, b.Now.Condition, x0+big/2, y+big/2+4, big)
	tx := x0 + big + 20
	DrawStringTop(c, H1, deg(b.Now.Temp), tx, y, 0)
	lx := tx + Measure(H1, deg(b.Now.Temp)) + 24
	narrow := x1-x0 < 760
	line := strings.ReplaceAll(b.Now.Condition, "_", " ")
	if b.Place != "" && (!narrow || Measure(Body, line+"  ·  "+b.Place) <= x1-lx) {
		line += "  ·  " + b.Place // narrow: only when it fits; the place is rarely news
	}
	var parts []string
	DrawStringTop(c, Body, fitText(Body, line, x1-lx), lx, y+2, 0)
	if t := b.Today; t != nil {
		if t.High != nil && t.Low != nil {
			parts = append(parts, deg(*t.Low)+" to "+deg(*t.High))
		}
		if t.RainChance != nil {
			parts = append(parts, fmt.Sprintf("rain %d%%", *t.RainChance))
		}
	}
	if b.Now.FeelsLike != nil && math.Abs(*b.Now.FeelsLike-b.Now.Temp) >= 2 && !narrow {
		parts = append(parts, "feels "+deg(*b.Now.FeelsLike))
	}
	DrawStringTop(c, Small, fitText(Small, strings.Join(parts, "  ·  "), x1-lx), lx, y+2+Body.Line, 60)
	y += big + 14
	if t := b.Today; t != nil && t.Summary != "" {
		y = WrapDrawMax(c, CardSmall, t.Summary, x0, y, x1-x0, 0, 2) + 4
	}

	// the next hours, then the next days: columns of label, small icon, figure
	type col struct{ label, cond, fig string }
	var hours, days []col
	for _, h := range b.Hours {
		hours = append(hours, col{h.Time, h.Condition, deg(h.Temp)})
	}
	for _, d := range b.Days {
		days = append(days, col{d.Day, d.Condition, deg(d.Low) + " " + deg(d.High)})
	}
	const minCol = 100
	rowH := Small.Line*2 + 46
	strip := func(cols []col, sx0, sx1 int) {
		if len(cols) == 0 {
			return
		}
		cw := (sx1 - sx0) / len(cols)
		for i, k := range cols {
			cx := sx0 + cw*i + cw/2
			DrawStringTop(c, Small, k.label, cx-Measure(Small, k.label)/2, y, 60)
			drawWxIcon(c, k.cond, cx, y+Small.Line+20, 38)
			DrawStringTop(c, Small, k.fig, cx-Measure(Small, k.fig)/2, y+Small.Line+42, 0)
		}
	}
	if narrow { // the hours that fit, no days
		days = nil
		if n := (x1 - x0) / minCol; len(hours) > n {
			hours = hours[:n]
		}
	}
	if len(hours)+len(days) == 0 {
		return y
	}
	HLine(c, x0, x1, y+2, 1, 190)
	y += 14
	if n := len(hours) + len(days); (x1-x0)/n >= minCol && len(hours) > 0 && len(days) > 0 {
		split := x0 + (x1-x0)*len(hours)/n
		strip(hours, x0, split)
		FillRect(c, image.Rect(split, y+4, split+1, y+rowH-8), 190)
		strip(days, split, x1)
		y += rowH
	} else {
		strip(hours, x0, x1)
		if len(hours) > 0 {
			y += rowH
		}
		strip(days, x0, x1)
		if len(days) > 0 {
			y += rowH
		}
	}
	return y
}

// ---- icons, drawn in a box of side s centred on (cx, cy)

func wxArc(c *image.RGBA, cx, cy, r, a0, a1, w float64) {
	const step = 0.12
	px, py := cx+r*math.Cos(a0), cy+r*math.Sin(a0)
	for a := a0 + step; ; a += step {
		if a > a1 {
			a = a1
		}
		x, y := cx+r*math.Cos(a), cy+r*math.Sin(a)
		InkLine(c, px, py, x, y, w, c.Bounds())
		px, py = x, y
		if a >= a1 {
			return
		}
	}
}

func wxDisc(c *image.RGBA, cx, cy, r float64, g uint8) {
	for y := int(cy - r); y <= int(cy+r); y++ {
		dy := float64(y) + 0.5 - cy
		if h := r*r - dy*dy; h > 0 {
			dx := math.Sqrt(h)
			FillRect(c, image.Rect(int(cx-dx), y, int(cx+dx)+1, y+1), g)
		}
	}
}

func wxSun(c *image.RGBA, cx, cy, r, w float64) {
	wxArc(c, cx, cy, r, 0, 2*math.Pi, w)
	for i := 0; i < 8; i++ {
		a := float64(i) * math.Pi / 4
		InkLine(c, cx+(r*1.45)*math.Cos(a), cy+(r*1.45)*math.Sin(a), cx+(r*2.0)*math.Cos(a), cy+(r*2.0)*math.Sin(a), w, c.Bounds())
	}
}

// wxCloud draws a cloud whose flat base runs from (cx-0.42s) to (cx+0.42s)
// at y = cy+0.2s. It is filled white first so it can sit in front of a sun.
func wxCloud(c *image.RGBA, cx, cy, s, w float64) {
	base := cy + 0.20*s
	type bump struct{ x, y, r float64 }
	bumps := []bump{{cx - 0.24*s, base - 0.14*s, 0.17 * s}, {cx + 0.02*s, base - 0.26*s, 0.25 * s}, {cx + 0.27*s, base - 0.13*s, 0.16 * s}}
	for _, b := range bumps {
		wxDisc(c, b.x, b.y, b.r+w/2, 255)
	}
	FillRect(c, image.Rect(int(cx-0.26*s), int(base-0.16*s), int(cx+0.28*s), int(base+w/2)), 255)
	wxArc(c, bumps[0].x, bumps[0].y, bumps[0].r, math.Pi*0.5, math.Pi*1.42, w)
	wxArc(c, bumps[1].x, bumps[1].y, bumps[1].r, math.Pi*1.05, math.Pi*1.88, w)
	wxArc(c, bumps[2].x, bumps[2].y, bumps[2].r, math.Pi*1.45, math.Pi*2.5, w)
	InkLine(c, bumps[0].x, base+0.03*s, bumps[2].x, base+0.03*s, w, c.Bounds())
}

func drawWxIcon(c *image.RGBA, cond string, icx, icy, size int) {
	cx, cy, s := float64(icx), float64(icy), float64(size)
	w := math.Max(s/22, 2.2)
	drops := func(n int, long float64) {
		for i := 0; i < n; i++ {
			x := cx + (float64(i)-float64(n-1)/2)*0.2*s
			InkLine(c, x+0.03*s, cy+0.30*s, x-0.03*s, cy+0.30*s+long*s, w, c.Bounds())
		}
	}
	switch cond {
	case "clear":
		wxSun(c, cx, cy, 0.20*s, w)
	case "partly_cloudy":
		wxSun(c, cx-0.16*s, cy-0.14*s, 0.13*s, w)
		wxCloud(c, cx+0.06*s, cy+0.06*s, s*0.86, w)
	case "cloudy":
		wxCloud(c, cx, cy, s, w)
	case "fog":
		for i := -1; i <= 1; i++ {
			y := cy + float64(i)*0.16*s
			InkLine(c, cx-0.34*s+float64(i*i)*0.08*s, y, cx+0.34*s-float64(i*i)*0.08*s, y, w, c.Bounds())
		}
	case "drizzle":
		wxCloud(c, cx, cy-0.1*s, s*0.9, w)
		drops(3, 0.05)
	case "rain":
		wxCloud(c, cx, cy-0.1*s, s*0.9, w)
		drops(4, 0.15)
	case "showers":
		wxSun(c, cx-0.18*s, cy-0.22*s, 0.11*s, w)
		wxCloud(c, cx+0.04*s, cy-0.06*s, s*0.82, w)
		drops(2, 0.13)
	case "storm":
		wxCloud(c, cx, cy-0.1*s, s*0.9, w)
		InkLine(c, cx+0.04*s, cy+0.24*s, cx-0.06*s, cy+0.38*s, w, c.Bounds())
		InkLine(c, cx-0.06*s, cy+0.38*s, cx+0.05*s, cy+0.38*s, w, c.Bounds())
		InkLine(c, cx+0.05*s, cy+0.38*s, cx-0.04*s, cy+0.50*s, w, c.Bounds())
	case "snow":
		wxCloud(c, cx, cy-0.1*s, s*0.9, w)
		for i := -1; i <= 1; i++ {
			x, y := cx+float64(i)*0.2*s, cy+0.38*s
			for k := 0; k < 3; k++ {
				a := float64(k) * math.Pi / 3
				InkLine(c, x-0.05*s*math.Cos(a), y-0.05*s*math.Sin(a), x+0.05*s*math.Cos(a), y+0.05*s*math.Sin(a), w*0.8, c.Bounds())
			}
		}
	case "wind":
		for i := -1; i <= 1; i++ {
			y := cy + float64(i)*0.17*s
			end := cx + 0.22*s - float64(i*i)*0.12*s
			InkLine(c, cx-0.36*s, y, end, y, w, c.Bounds())
			wxArc(c, end, y-0.07*s, 0.07*s, -math.Pi/2, math.Pi/2, w)
		}
	default: // a condition this build has no drawing for
		wxArc(c, cx, cy, 0.2*s, 0, 2*math.Pi, w)
	}
}
