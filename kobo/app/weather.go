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
// below it.
func drawWeather(c *image.RGBA, b *cardBody, x0, x1, y int) int {
	if b.Now == nil {
		return y
	}
	// now: icon, temperature, what it is like
	const big = 96
	drawWxIcon(c, b.Now.Condition, x0+big/2, y+big/2+4, big)
	tx := x0 + big + 26
	DrawStringTop(c, H1, deg(b.Now.Temp), tx, y+6, 0)
	lx := tx + Measure(H1, deg(b.Now.Temp)) + 26
	line := strings.ReplaceAll(b.Now.Condition, "_", " ")
	if b.Place != "" {
		line += "  ·  " + b.Place
	}
	DrawStringTop(c, Body, fitText(Body, line, x1-lx), lx, y+8, 0)
	var parts []string
	if t := b.Today; t != nil {
		if t.High != nil && t.Low != nil {
			parts = append(parts, deg(*t.Low)+" to "+deg(*t.High))
		}
		if t.RainChance != nil {
			parts = append(parts, fmt.Sprintf("rain %d%%", *t.RainChance))
		}
	}
	if b.Now.FeelsLike != nil && math.Abs(*b.Now.FeelsLike-b.Now.Temp) >= 2 {
		parts = append(parts, "feels "+deg(*b.Now.FeelsLike))
	}
	DrawStringTop(c, Small, fitText(Small, strings.Join(parts, "  ·  "), x1-lx), lx, y+8+Body.Line+2, 0)
	y += big + 16
	if t := b.Today; t != nil && t.Summary != "" {
		y = WrapDrawMax(c, Body, t.Summary, x0, y, x1-x0, 0, 2) + 6
	}

	// the next hours, then the next days: columns of label, icon, figure
	strip := func(n int, label func(i int) string, cond func(i int) string, fig func(i int) string) {
		if n == 0 {
			return
		}
		HLine(c, x0, x1, y+4, 1, 190)
		y += 14
		cw := (x1 - x0) / max(n, 5)
		for i := 0; i < n; i++ {
			cx := x0 + cw*i + cw/2
			l, f := label(i), fig(i)
			DrawStringTop(c, Small, l, cx-Measure(Small, l)/2, y, 60)
			drawWxIcon(c, cond(i), cx, y+Small.Line+30, 52)
			DrawStringTop(c, Small, f, cx-Measure(Small, f)/2, y+Small.Line+62, 0)
		}
		y += Small.Line*2 + 70
	}
	strip(len(b.Hours), func(i int) string { return b.Hours[i].Time }, func(i int) string { return b.Hours[i].Condition },
		func(i int) string { return deg(b.Hours[i].Temp) })
	strip(len(b.Days), func(i int) string { return b.Days[i].Day }, func(i int) string { return b.Days[i].Condition },
		func(i int) string { return deg(b.Days[i].Low) + " " + deg(b.Days[i].High) })
	if b.Updated != "" {
		DrawStringTop(c, Small, "as of "+b.Updated, x1-Measure(Small, "as of "+b.Updated), y-2, 110)
		y += Small.Line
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
