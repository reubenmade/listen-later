package main

import (
	"fmt"
	"image"
	"math"
	"strings"
	"time"
)

// Control center: tap the status bar and a panel drops from the top with the
// things a main OS needs within reach — Wi-Fi, Bluetooth, sleep, switch to
// Kobo, frontlight brightness + warmth, battery detail, restart / power off.
//
// E-ink rules it follows: opening flashes the panel once (sizedModal); slider
// drags repaint only their own row with the fast waveform, and only when the
// quantised value changes; slow system actions (Wi-Fi up/down take seconds)
// run off the UI thread and post their result back through App.Async.

// SysInfo is the slow-to-read part of system state, sampled when the panel
// opens and after actions (it shells out to wpa_cli on device).
type SysInfo struct {
	WifiOn    bool
	WifiBusy  bool // an up/down is in flight
	SSID, IP  string
	RSSI      int // dBm, 0 = unknown
	BattPct   int
	Charging  bool   // on the charger (taking charge or not)
	Paused    string // on the charger but not taking charge: "full", "not charging"
	CurrentMA int    // + charging, - discharging
	ChargeMAh int
	TempC     float64
	FreeGB    float64
	BTRunning bool // the vendor Bluetooth daemons are alive (Nickel starts them)
	// Pen: when the digitizer last saw it, and its battery signal if it ever
	// sent one (the Kobo Stylus 2 reports low/ok only, never a level).
	PenSeen    time.Time
	PenBattKey int
	PenBattAt  time.Time
	PenRaw     string // the undecoded pen signals, as seen (see penRaw)
	Build      string
}

type ControlCenter struct {
	info    SysInfo
	rect    image.Rectangle
	btns    []*Button
	tiles   []tile
	bright  slider
	warm    slider
	confirm string // "restart" / "off" armed by a first tap
}

type tile struct {
	r      image.Rectangle
	label  string
	sub    string
	active bool
	icon   func(c *image.RGBA, cx, cy int, g uint8)
	onTap  func()
}

type slider struct {
	row   image.Rectangle // whole row (label + track): the repaint unit
	track image.Rectangle
	val   int // 0..100
	step  int
	label string
	set   func(int)
	drag  bool
}

func NewControlCenter(a *App) *ControlCenter {
	cc := &ControlCenter{info: ReadSysInfo()}
	cc.rect = image.Rect(0, 0, a.W, 1164)
	if v, ok := FrontlightPercent(); ok {
		cc.bright.val = v
	}
	if v, ok := WarmthPercent(); ok {
		cc.warm.val = v
	}
	cc.bright.step, cc.bright.label, cc.bright.set = 5, "Brightness", SetFrontlight
	cc.warm.step, cc.warm.label, cc.warm.set = 10, "Warmth", SetWarmth
	return cc
}

func (cc *ControlCenter) Rect() image.Rectangle { return cc.rect }

// Reshape: the control centre follows a rotation, rebuilt for the new shape.
func (cc *ControlCenter) Reshape(a *App) Modal { return NewControlCenter(a) }

const ccM = 48 // panel margin

func (cc *ControlCenter) Render(a *App) {
	c := a.D.Canvas()
	r := cc.rect
	FillRect(c, r, 255)
	FillRect(c, image.Rect(0, r.Max.Y-5, a.W, r.Max.Y), 0)

	// header
	now := time.Now()
	DrawStringTop(c, H1, now.Format("15:04"), ccM, 22, 0)
	DrawStringTop(c, Body, now.Format("Monday 2 January"), ccM+Measure(H1, "00:00")+28, 44, 90)
	cc.btns = []*Button{{
		R: image.Rect(a.W-ccM-170, 26, a.W-ccM, 96), Label: "close",
		OnTap: func() { a.CloseModal() },
	}}

	// tiles
	in := cc.info
	wifiSub := "auto · off"
	switch {
	case wifiBusy.Load():
		wifiSub = "working…"
	case WifiKept():
		wifiSub = "on till " + wifiKeepUntil.Format("15:04")
	case in.WifiOn:
		wifiSub = "auto · on"
	}
	btSub := "off"
	if btOn.Load() {
		btSub = "on"
	}
	autoSub := "off"
	if AutoRotate {
		autoSub = "on"
	}
	rotSub := []string{"upright", "turned left", "upside down", "turned right"}[a.D.Turn()%4]
	cc.tiles = []tile{
		// A quarter-turn per tap. Turning by hand switches auto off, or the
		// sensor would turn it straight back.
		{label: "Rotate", sub: rotSub,
			icon: func(c *image.RGBA, cx, cy int, g uint8) { drawRotateIcon(c, cx, cy, 26, g) },
			onTap: func() {
				a.SetAutoRotate(false)
				a.SetTurn(a.D.Turn() + 1) // the panel is rebuilt for the new shape
			}},
		{label: "Auto", sub: autoSub, active: AutoRotate,
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawAutoRotateIcon(c, cx, cy, 26, g) },
			onTap: func() { a.SetAutoRotate(!AutoRotate); a.Render(RefreshAuto) }},
		{label: "Wi-Fi", sub: wifiSub, active: WifiKept(),
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawWifiIcon(c, cx, cy+16, 34, g, true) },
			onTap: func() { a.ShowModal(NewWifiPanel(a)) }},
		{label: "Bluetooth", sub: btSub, active: btOn.Load(),
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawBTIcon(c, cx, cy, 30, g, false) },
			onTap: func() { a.ShowModal(NewBTPanel(a)) }},
		{label: "Sleep", sub: "now",
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawMoonIcon(c, cx, cy, 26, g) },
			onTap: func() { a.CloseModal(); a.RequestSleep() }},
		{label: "Note", sub: "pad",
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawNoteIcon(c, cx, cy, 26, g) },
			onTap: func() { a.modal = nil; a.Render(RefreshAuto); openScratchpad(a) }},
		{label: "Claude", sub: "build",
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawSparkIcon(c, cx, cy, 26, g) },
			onTap: func() { a.modal = nil; a.Render(RefreshAuto); openBuilder(a) }},
		{label: "Kobo", sub: "to Nickel",
			icon:  func(c *image.RGBA, cx, cy int, g uint8) { drawBookIcon(c, cx, cy, 30, g) },
			onTap: func() { a.Quit = true }},
	}
	gap := 20
	tw := (a.W - 2*ccM - (len(cc.tiles)-1)*gap) / len(cc.tiles)
	for i := range cc.tiles {
		t := &cc.tiles[i]
		t.r = image.Rect(ccM+i*(tw+gap), 130, ccM+i*(tw+gap)+tw, 330)
		bg, fg := uint8(255), uint8(0)
		if t.active {
			bg, fg = 0, 255
		}
		FillRect(c, t.r, bg)
		StrokeRect(c, t.r, 3, 0)
		t.icon(c, t.r.Min.X+tw/2, t.r.Min.Y+58, fg)
		lf := Bold // eight tiles across: the longest label needs a lighter face
		for _, f := range []Face{Body, Small} {
			if Measure(lf, t.label) > tw-14 {
				lf = f
			}
		}
		DrawStringTop(c, lf, t.label, t.r.Min.X+(tw-Measure(lf, t.label))/2, t.r.Min.Y+104+(Bold.Line-lf.Line)/2, fg)
		sub := fitText(Small, t.sub, tw-24)
		DrawStringTop(c, Small, sub, t.r.Min.X+(tw-Measure(Small, sub))/2, t.r.Min.Y+150, fg)
	}

	// sliders
	cc.bright.row = image.Rect(0, 356, a.W, 356+124)
	cc.warm.row = image.Rect(0, 484, a.W, 484+124)
	cc.bright.draw(a)
	cc.warm.draw(a)

	// battery
	y := 632
	HLine(c, ccM, a.W-ccM, y, 2, 140)
	y += 22
	// The battery icon, its charge filled in, and a chevron at the far end:
	// the whole row opens the Battery page (battery.go).
	bi := image.Rect(ccM, y+14, ccM+64, y+46)
	drawBatteryIcon(c, bi, in.BattPct, 0)
	pct := fmt.Sprintf("%d%%", in.BattPct)
	DrawStringTop(c, H1, pct, bi.Max.X+22, y, 0)
	x := bi.Max.X + 22 + Measure(H1, "100%") + 30
	Line(c, a.W-ccM-22, y+14, a.W-ccM-6, y+30, 4, 0)
	Line(c, a.W-ccM-6, y+30, a.W-ccM-22, y+46, 4, 0)
	cc.btns = append(cc.btns, &Button{R: image.Rect(ccM-16, y-14, a.W-ccM+16, y+84), OnTap: func() {
		a.ShowModal(NewBatteryPage(a))
	}})
	state := "on battery"
	if in.Charging {
		state = "charging"
		if in.Paused != "" {
			state = "plugged in, " + in.Paused
		}
	}
	line1 := state
	if in.CurrentMA != 0 {
		line1 += fmt.Sprintf("  ·  %+d mA", in.CurrentMA)
	}
	if !in.Charging && in.CurrentMA < -5 && in.ChargeMAh > 0 {
		h := float64(in.ChargeMAh) / float64(-in.CurrentMA)
		if h >= 48 {
			line1 += fmt.Sprintf("  ·  ~%.0f days at this rate", h/24)
		} else {
			line1 += fmt.Sprintf("  ·  ~%.0f h at this rate", h)
		}
	}
	DrawStringTop(c, Body, line1, x, y+4, 0)
	line2 := ""
	if in.ChargeMAh > 0 {
		line2 = fmt.Sprintf("%d mAh", in.ChargeMAh)
	}
	if in.TempC > 0 {
		line2 += fmt.Sprintf("  ·  %.0f°C", in.TempC)
	}
	DrawStringTop(c, Small, line2, x, y+50, 90)

	// pen
	pen := "Pen  ·  not seen since launch"
	if !in.PenSeen.IsZero() {
		ago := time.Since(in.PenSeen)
		switch {
		case ago < 5*time.Second:
			pen = "Pen  ·  in range now"
		case ago < 2*time.Minute:
			pen = fmt.Sprintf("Pen  ·  seen %ds ago", int(ago.Seconds()))
		default:
			pen = "Pen  ·  last seen " + in.PenSeen.Format("15:04")
		}
	}
	// The pen's charge cannot be read: its low-battery signal has not been
	// decoded, so nothing here may claim the battery is fine. What is shown
	// is the raw signals, for reading off when the pen's light goes red.
	if in.PenBattKey != 0 {
		pen += fmt.Sprintf("  ·  battery signal %d at %s", in.PenBattKey, in.PenBattAt.Format("15:04"))
	} else {
		pen += "  ·  charge not readable"
	}
	if in.PenRaw != "" {
		pen += "  ·  " + in.PenRaw
	}
	DrawStringTop(c, Small, fitText(Small, pen, a.W-x-40), x, y+88, 90)

	// info
	y = 790
	HLine(c, ccM, a.W-ccM, y, 2, 140)
	y += 20
	net := "Wi-Fi off (comes on by itself to sync)"
	if WifiKept() {
		net = "Wi-Fi KEPT ON until " + wifiKeepUntil.Format("15:04") + " — drains battery; stop it under Wi-Fi"
	} else if in.WifiOn {
		net = "Wi-Fi  " + in.SSID
		if in.IP != "" {
			net += "  ·  " + in.IP
		}
		if in.RSSI != 0 {
			net += fmt.Sprintf("  ·  %d dBm", in.RSSI)
		}
	}
	DrawStringTop(c, Small, net, ccM, y, 0)
	DrawStringTop(c, Small, fmt.Sprintf("Storage  %.1f GB free", in.FreeGB), ccM, y+40, 0)
	last := "never"
	switch {
	case !Sync.Enabled():
		last = "not set up"
	case a.LastSyncErr != nil:
		last = "failed " + a.LastSync.Format("15:04")
	case !a.LastSync.IsZero():
		last = a.LastSync.Format("Mon 15:04")
	}
	DrawStringTop(c, Small, "reubenOS  build "+in.Build+"  ·  last sync "+last, ccM, y+80, 0)
	if updateReady != "" { // a build pulled from the server, waiting for a restart
		lbl := "install build " + updateReady
		lw := Measure(Small, lbl)
		r := image.Rect(a.W-ccM-lw-36, y+70, a.W-ccM, y+118)
		FillRect(c, r, 0)
		DrawStringTop(c, Small, lbl, r.Min.X+18, y+80, 255)
		cc.btns = append(cc.btns, &Button{R: r, OnTap: installUpdate})
	}
	// the night and morning syncs: asleep, the device wakes itself for them
	var times []string
	for _, t := range []string{Dev.NightAt, Dev.WakeAt} {
		if !nextAt(now, t).IsZero() {
			times = append(times, t)
		}
	}
	wake := "Wakes to sync  off"
	if len(times) > 0 {
		wake = "Wakes to sync  " + strings.Join(times, " and ") + "  ·  syncs, sleeps again"
	}
	DrawStringTop(c, Small, wake, ccM, y+120, 0)
	chg := "change"
	cw := Measure(Small, chg)
	DrawStringTop(c, Small, chg, a.W-ccM-cw-18, y+120, 0)
	cc.btns = append(cc.btns, &Button{R: image.Rect(a.W-ccM-cw-36, y+108, a.W-ccM, y+162), OnTap: func() {
		a.ShowModal(sleepSheet(a))
	}})

	// power row
	by := 1004
	bw := (a.W - 2*ccM - 3*gap) / 4
	labels := []struct{ key, text string }{{"sync", "Sync now"}, {"layout", "Layout"}, {"restart", "Restart"}, {"off", "Power off"}}
	for i, l := range labels {
		l := l
		b := &Button{R: image.Rect(ccM+i*(bw+gap), by, ccM+i*(bw+gap)+bw, by+96), Label: l.text}
		switch l.key {
		case "sync":
			if a.syncing {
				b.Label = "Syncing…"
			}
			b.OnTap = func() { a.CloseModal(); a.StartSync(true) }
		case "layout":
			b.OnTap = func() { a.ShowModal(NewLayoutPanel(a)) }
		default:
			if cc.confirm == l.key {
				b.Label, b.Fill, b.Bold = "Confirm?", true, true
			}
			b.OnTap = func() {
				if cc.confirm != l.key {
					cc.confirm = l.key
					a.Render(RefreshAuto)
					return
				}
				if l.key == "restart" {
					SystemReboot()
				} else {
					SystemPowerOff()
				}
			}
		}
		cc.btns = append(cc.btns, b)
	}
	for _, b := range cc.btns {
		if b.Label != "" {
			b.Draw(c)
		}
	}
}

func (s *slider) draw(a *App) {
	c := a.D.Canvas()
	FillRect(c, s.row, 255)
	DrawStringTop(c, Body, s.label, ccM, s.row.Min.Y+2, 0)
	v := fmt.Sprintf("%d%%", s.val)
	DrawStringTop(c, Body, v, a.W-ccM-Measure(Body, v), s.row.Min.Y+2, 0)
	s.track = image.Rect(ccM, s.row.Min.Y+50, a.W-ccM, s.row.Min.Y+112)
	StrokeRect(c, s.track, 3, 0)
	in := s.track.Inset(7)
	fill := in
	fill.Max.X = in.Min.X + in.Dx()*s.val/100
	FillRect(c, fill, 0)
	// tick marks so steps are visible on a panel that can't animate
	for p := 25; p < 100; p += 25 {
		x := in.Min.X + in.Dx()*p/100
		g := uint8(0)
		if p <= s.val {
			g = 255
		}
		FillRect(c, image.Rect(x-1, in.Min.Y+14, x+1, in.Max.Y-14), g)
	}
}

// touch returns true if the slider consumed the event.
func (s *slider) touch(a *App, t Touch) bool {
	if t.Kind == TouchDown {
		s.drag = image.Pt(t.X, t.Y).In(s.track.Inset(-24))
	}
	if !s.drag {
		return false
	}
	in := s.track.Inset(7)
	v := (t.X - in.Min.X) * 100 / in.Dx()
	v = clamp((v+s.step/2)/s.step*s.step, 0, 100)
	if v != s.val {
		s.val = v
		s.set(v)
		s.draw(a)
		a.D.Refresh(s.row, RefreshFast)
	}
	if t.Kind == TouchUp {
		s.drag = false
		a.D.Refresh(s.row, RefreshAuto) // settle the fast-waveform ghosting
	}
	return true
}

func (cc *ControlCenter) Touch(a *App, t Touch) {
	if cc.bright.touch(a, t) || cc.warm.touch(a, t) {
		return
	}
	if t.Kind != TouchUp {
		return
	}
	p := image.Pt(t.X, t.Y)
	if !p.In(cc.rect) {
		a.CloseModal()
		return
	}
	for i := range cc.tiles {
		if p.In(cc.tiles[i].r) {
			InvertRect(a.D.Canvas(), cc.tiles[i].r)
			a.D.Refresh(cc.tiles[i].r, RefreshFast)
			cc.tiles[i].onTap()
			return
		}
	}
	if hitButtons(a, t, cc.btns) {
		return
	}
	if cc.confirm != "" { // a tap elsewhere disarms restart / power off
		cc.confirm = ""
		a.Render(RefreshAuto)
	}
}

// fitText truncates s with an ellipsis to fit maxW.
func fitText(f Face, s string, maxW int) string {
	if Measure(f, s) <= maxW {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && Measure(f, string(r)+"…") > maxW {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// ------------------------------------------------------------------ icons
// Drawn from primitives: the Go fonts have no symbol glyphs.

func arc(c *image.RGBA, cx, cy, r int, a0, a1 float64, thick int, g uint8) {
	steps := int(float64(r) * math.Abs(a1-a0) * 1.5)
	if steps < 8 {
		steps = 8
	}
	for i := 0; i <= steps; i++ {
		a := a0 + (a1-a0)*float64(i)/float64(steps)
		fillCircle(c, cx+int(math.Round(float64(r)*math.Cos(a))), cy-int(math.Round(float64(r)*math.Sin(a))), thick, g)
	}
}

// drawWifiIcon: fan of arcs above a dot at (cx, cy). on=false adds a slash.
func drawWifiIcon(c *image.RGBA, cx, cy, size int, g uint8, on bool) {
	fillCircle(c, cx, cy, size/9+1, g)
	for i := 1; i <= 3; i++ {
		arc(c, cx, cy, size*i/3, math.Pi*0.25, math.Pi*0.75, size/16+1, g)
	}
	if !on {
		Line(c, cx-size*2/3, cy-size, cx+size*2/3, cy+size/6, size/10+2, g)
	}
}

// drawBTIcon: the Bluetooth rune centred on (cx, cy).
func drawBTIcon(c *image.RGBA, cx, cy, size int, g uint8, on bool) {
	w := size/9 + 2
	top, bot := cy-size, cy+size
	h := size / 2
	Line(c, cx, top, cx, bot, w, g)
	Line(c, cx, top, cx+h, cy-h, w, g)
	Line(c, cx+h, cy-h, cx-h, cy+h, w, g)
	Line(c, cx, bot, cx+h, cy+h, w, g)
	Line(c, cx+h, cy+h, cx-h, cy-h, w, g)
	if !on {
		Line(c, cx-size*3/4, cy-size*3/4, cx+size*3/4, cy+size*3/4, w, g)
	}
}

// drawBatteryIcon: an outline with its nub, filled to pct.
func drawBatteryIcon(c *image.RGBA, r image.Rectangle, pct int, g uint8) {
	StrokeRect(c, r, 3, g)
	FillRect(c, image.Rect(r.Max.X, r.Min.Y+r.Dy()/4, r.Max.X+6, r.Max.Y-r.Dy()/4), g)
	in := r.Inset(6)
	FillRect(c, image.Rect(in.Min.X, in.Min.Y, in.Min.X+in.Dx()*clamp(pct, 0, 100)/100, in.Max.Y), g)
}

func drawMoonIcon(c *image.RGBA, cx, cy, r int, g uint8) {
	fillCircle(c, cx, cy, r, g)
	bg := uint8(255)
	if g == 255 {
		bg = 0
	}
	fillCircle(c, cx+r*2/5, cy-r/4, r*4/5, bg)
}

func drawBookIcon(c *image.RGBA, cx, cy, s int, g uint8) {
	r := image.Rect(cx-s, cy-s*3/4, cx+s, cy+s*3/4)
	StrokeRect(c, r, 4, g)
	FillRect(c, image.Rect(cx-2, r.Min.Y, cx+2, r.Max.Y), g)
	for i := 1; i <= 2; i++ {
		y := r.Min.Y + r.Dy()*i/3
		HLine(c, r.Min.X+10, cx-10, y, 3, g)
		HLine(c, cx+10, r.Max.X-10, y, 3, g)
	}
}

// drawNoteIcon: a sheet with a few lines written on it.
func drawNoteIcon(c *image.RGBA, cx, cy, r int, g uint8) {
	box := image.Rect(cx-r*8/10, cy-r, cx+r*8/10, cy+r)
	StrokeRect(c, box, 3, g)
	for i := 1; i <= 3; i++ {
		y := box.Min.Y + box.Dy()*i/4
		x1 := box.Max.X - 9
		if i == 3 {
			x1 = cx + 2
		}
		HLine(c, box.Min.X+9, x1, y, 3, g)
	}
}

// drawRotateIcon: a page with a turning arrow round its corner.
func drawRotateIcon(c *image.RGBA, cx, cy, r int, g uint8) {
	StrokeRect(c, image.Rect(cx-r*6/10, cy-r*8/10, cx+r*6/10, cy+r*8/10), 3, g)
	Line(c, cx+r, cy-r/2, cx+r, cy+r/2, 3, g)
	Line(c, cx+r, cy+r/2, cx+r-8, cy+r/2-10, 3, g)
	Line(c, cx+r, cy+r/2, cx+r+8, cy+r/2-10, 3, g)
}

// drawAutoRotateIcon: a tilted page — the device deciding for itself.
func drawAutoRotateIcon(c *image.RGBA, cx, cy, r int, g uint8) {
	pts := [][2]int{{cx - r/5, cy - r}, {cx + r, cy - r/5}, {cx + r/5, cy + r}, {cx - r, cy + r/5}}
	for i := range pts {
		q := pts[(i+1)%4]
		Line(c, pts[i][0], pts[i][1], q[0], q[1], 3, g)
	}
}

// drawSparkIcon: four strokes crossing — something being made.
func drawSparkIcon(c *image.RGBA, cx, cy, r int, g uint8) {
	Line(c, cx, cy-r, cx, cy+r, 4, g)
	Line(c, cx-r, cy, cx+r, cy, 4, g)
	d := r * 6 / 10
	Line(c, cx-d, cy-d, cx+d, cy+d, 3, g)
	Line(c, cx-d, cy+d, cx+d, cy-d, 3, g)
}

// sleepSheet: when the sleeping device wakes itself to sync, and how long a
// sleep stays shallow (a page button still wakes it) before it goes deep.
func sleepSheet(a *App) Modal {
	var items []sheetItem
	night, nightSub := "Night sync  "+nightDefault, "off · tap to turn on"
	if Dev.NightAt != "" {
		night, nightSub = "Night sync  "+Dev.NightAt, "on · tap to turn off"
	}
	items = append(items, sheetItem{Label: night, Sub: nightSub, OnTap: func() {
		if Dev.NightAt != "" {
			Dev.NightAt = ""
		} else {
			Dev.NightAt = nightDefault
		}
		saveDeviceSettings()
		a.ShowModal(NewControlCenter(a))
	}})
	for _, t := range wakeTimes {
		t := t
		label := "Morning sync  " + t
		if t == "" {
			label = "Morning sync  off"
		}
		sub := ""
		if t == Dev.WakeAt {
			sub = "now"
		}
		items = append(items, sheetItem{Label: label, Sub: sub, OnTap: func() {
			Dev.WakeAt = t
			saveDeviceSettings()
			a.ShowModal(NewControlCenter(a))
		}})
	}
	// deep sleep: shallow, page buttons still wake it, for this long
	cur := Dev.DeepAfter
	if cur == "" {
		cur = deepDefault
	}
	for _, v := range deepChoices {
		v := v
		sub := ""
		switch {
		case v == cur && v == "off" && Dev.DeepOffWhy != "":
			sub = "now · " + Dev.DeepOffWhy
		case v == cur:
			sub = "now"
		case v == "off":
			sub = "page buttons always wake it · ~13 mA asleep"
		}
		items = append(items, sheetItem{Label: "Deep sleep  " + deepLabel(v), Sub: sub, OnTap: func() {
			Dev.DeepAfter, Dev.DeepOffWhy = v, ""
			saveDeviceSettings()
			applyDeepSleep()
			a.ShowModal(NewControlCenter(a))
		}})
	}
	return NewListSheet(a, "Sleep and wake", items)
}
