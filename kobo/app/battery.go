package main

import (
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Battery page: tap the battery in the control centre. A burn-down of
// the charge over time, with the stretches the screen was awake and the
// Wi-Fi radio had power marked under it in highlighter, and a ranked list of
// where the charge went. It is built to answer one question at a glance:
// does battery use need tuning?
//
// Everything comes from the kit's battery ledger (kit/battery_linux.go): a
// row a minute while awake, a row at every suspend, wake, alarm wake and
// Wi-Fi change, each carrying the fuel gauge's coulomb counter. Nothing is
// sent anywhere; the page reads the file when it opens.
//
// Where the charge went is measured, not guessed, for the big lines: asleep
// and the night syncs are whatever the counter fell by over those stretches.
// Awake time is split three ways with a small least-squares fit over the
// awake minutes of the window (current = base + Wi-Fi + light × level),
// pulled toward the device's measured costs (battBase*) when the window has
// too little variety to tell them apart: what the radio and the light cost
// on top, and the rest, by what the app was doing, plus "left awake,
// untouched" for long runs with nothing drawn.

// Baselines measured on this device on 2026-12-03 (kobo-battery notes):
// overnight sleep 5.3 mA (read low: the gauge does not count in sleep, see
// unstaleWakes; shallow sleep really draws ~13), awake with the radio off
// ~96 mA, radio on ~170.
const (
	battCapacityMAh = 1890.0 // Libra Colour charge_full_design
	battUsualSleep  = 5.3    // mA
	battUsualAwake  = 96.0   // mA, radio off
	battPriorWifi   = 74.0   // mA the radio adds while awake
	battPriorLight  = 40.0   // mA the frontlight adds at 100%
	battIdleRun     = 15 * 60
)

// battRow is one ledger row.
type battRow struct {
	T         int64
	Event     string
	SOC       float64 // %
	Charge    float64 // uAh, 0 = not read
	Status    string
	FL        int // frontlight %
	Wifi      int
	Refreshes int
	Activity  string
}

// charging: on the charger (kit.OnPower: "Not charging" is plugged in too).
func (r battRow) charging() bool {
	return r.Status == "Charging" || r.Status == "Full" || r.Status == "Not charging"
}

// parseBattLedger reads the ledger CSV; rows it cannot read are skipped.
func parseBattLedger(data []byte) []battRow {
	var rows []battRow
	for _, ln := range strings.Split(string(data), "\n") {
		f := strings.Split(strings.TrimRight(ln, "\r"), ",")
		if len(f) < 15 {
			continue
		}
		t, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue // the header
		}
		num := func(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
		r := battRow{T: t, Event: f[1], SOC: num(f[4]), Charge: num(f[5]), Status: f[9],
			FL: int(num(f[10])), Wifi: int(num(f[11])), Refreshes: int(num(f[12]))}
		if len(f) == 17 {
			r.Activity = f[16]
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].T < rows[j].T })
	unstaleWakes(rows)
	return rows
}

// unstaleWakes: the fuel gauge does not count while the device is asleep.
// The counter read at a wake still says what it said at the suspend, and the
// whole night's drop lands on the first read a few seconds later. On 7 Dec
// 2026 the 01:00 alarm wake read 1867 mAh, as at the suspend; four seconds
// later, back to sleep, 1789. Booked as it came, a 5-second sync "cost"
// 78 mAh and sleep cost nothing (the 0 mA sleep segments, the "37% waking to
// sync"). So within a minute of a wake, before any other suspend, rows that
// read above a later one are taken to be stale: the later reading, plus
// what that awake stretch would have used (the usual awake draw with the
// radio on), stands in for them, and the drop is booked to the sleep before.
func unstaleWakes(rows []battRow) {
	for i := range rows {
		if (rows[i].Event != "wake" && rows[i].Event != "alarm-wake") || rows[i].Charge <= 0 {
			continue
		}
		j := i
		for k := i + 1; k < len(rows) && rows[k].T-rows[i].T <= 60; k++ {
			if rows[k].Charge > 0 && rows[k].Charge < rows[j].Charge {
				j = k
			}
			if rows[k].Event == "suspend" || rows[k].Event == "exit" || rows[k].Event == "start" {
				break
			}
		}
		if j == i {
			continue
		}
		for k := i; k < j; k++ {
			if rows[k].Charge <= 0 {
				continue
			}
			est := rows[j].Charge + float64(rows[j].T-rows[k].T)/3600*(battUsualAwake+battPriorWifi)*1000
			if rows[k].Charge > est {
				rows[k].Charge = est
				if rows[k].SOC > rows[j].SOC {
					rows[k].SOC = rows[j].SOC
				}
			}
		}
	}
}

// ------------------------------------------------------------- analysis

const (
	spanScreen = iota // awake, the screen in use
	spanSync          // woken by the clock to sync, behind the sleep screen
	spanAsleep
	spanGap // the app was not running (Nickel, powered off)
)

type battSpan struct{ From, To int64 }

type battPt struct {
	T      int64
	Pct    float64
	Charge bool // on the charger over the step that ends here
	Break  bool // no line from the previous point (a gap)
}

type battItem struct {
	Key, Label, Detail string
	MAh                float64
}

type battReport struct {
	From, To            int64
	Pts                 []battPt
	Screen, Wifi, Charg []battSpan
	Items               []battItem
	UsedMAh             float64 // on battery, across the covered time
	CoveredH            float64 // discharging hours the ledger covers
	AsleepH, AwakeH     float64
	SleepMA, AwakeOffMA float64 // measured: asleep; awake with the radio off
	WifiMA, LightMA     float64 // fitted: what each adds
	WifiAwakeH, IdleH   float64
	Syncs               int
	PctPerDay           float64
	NowPct              float64
	Healthy             bool
	Verdict             string   // the one line
	Notes               []string // why, most important first
}

// battInterval is the step between two consecutive rows.
type battInterval struct {
	i        int // rows[i] → rows[i+1]
	a, b     battRow
	kind     int
	charging bool
	wifi     bool
	used     float64 // mAh, on battery only
	dt       float64 // s
	idle     bool
}

// battUsed is the charge spent between two rows, in mAh: the coulomb
// counter when both rows have it, the percentage otherwise.
func battUsed(a, b battRow) float64 {
	if a.Charge > 0 && b.Charge > 0 {
		return (a.Charge - b.Charge) / 1000
	}
	return (a.SOC - b.SOC) / 100 * battCapacityMAh
}

// battIntervals classifies every step whose start lies in [from, to).
func battIntervals(rows []battRow, from, to int64) []battInterval {
	var out []battInterval
	state, wifi := spanScreen, false
	for i := 0; i+1 < len(rows); i++ {
		a, b := rows[i], rows[i+1]
		switch a.Event {
		case "start", "wake":
			state = spanScreen
		case "suspend":
			state = spanAsleep
		case "alarm-wake":
			state = spanSync
		}
		switch a.Event {
		case "wifi-on":
			wifi = true
		case "wifi-off", "suspend":
			wifi = false
		default:
			wifi = a.Wifi == 1
		}
		if a.T < from || a.T >= to {
			continue
		}
		iv := battInterval{i: i, a: a, b: b, kind: state, wifi: wifi, dt: float64(b.T - a.T)}
		switch {
		case a.Event == "exit" || iv.dt <= 0:
			iv.kind = spanGap
		case state == spanScreen && iv.dt > 180:
			iv.kind = spanGap // the app was not running across this
		case state == spanSync && iv.dt > 600:
			iv.kind = spanAsleep // back to sleep without a row (before Dec 2026)
		}
		if iv.kind == spanAsleep {
			iv.wifi = false
		}
		iv.charging = a.charging() || b.charging()
		if iv.kind != spanGap && !iv.charging {
			iv.used = battUsed(a, b)
		}
		out = append(out, iv)
	}
	// long runs awake with nothing drawn: left on, not being used
	for i := 0; i < len(out); {
		if out[i].kind != spanScreen || out[i].b.Refreshes != 0 {
			i++
			continue
		}
		j, secs := i, 0.0
		for j < len(out) && out[j].kind == spanScreen && out[j].b.Refreshes == 0 {
			secs += out[j].dt
			j++
		}
		if secs >= battIdleRun {
			for k := i; k < j; k++ {
				out[k].idle = true
			}
		}
		i = j
	}
	return out
}

// battFit fits mA = base + wifi·W + light·L (L per 100%) over the awake
// minutes, ridge-pulled toward the measured priors.
func battFit(ivs []battInterval) (base, w, l float64) {
	var m [3][3]float64
	var v [3]float64
	n := 0
	for _, iv := range ivs {
		if iv.kind != spanScreen || iv.charging || iv.dt < 20 || iv.used < 0 {
			continue
		}
		y := iv.used / (iv.dt / 3600)
		x := [3]float64{1, 0, float64(iv.a.FL) / 100}
		if iv.wifi {
			x[1] = 1
		}
		for r := 0; r < 3; r++ {
			for c := 0; c < 3; c++ {
				m[r][c] += x[r] * x[c]
			}
			v[r] += x[r] * y
		}
		n++
	}
	const lam = 30.0 // the priors weigh as much as half an hour of minutes
	prior := [3]float64{battUsualAwake - 0.3*battPriorLight, battPriorWifi, battPriorLight}
	for k, lk := range [3]float64{1, lam, lam} {
		m[k][k] += lk
		v[k] += lk * prior[k]
	}
	sol, ok := solve3(m, v)
	if !ok || n == 0 {
		return prior[0], prior[1], prior[2]
	}
	return math.Max(sol[0], 0), math.Min(math.Max(sol[1], 0), 400), math.Min(math.Max(sol[2], 0), 300)
}

func solve3(m [3][3]float64, v [3]float64) ([3]float64, bool) {
	for c := 0; c < 3; c++ {
		p := c
		for r := c + 1; r < 3; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[p][c]) {
				p = r
			}
		}
		if math.Abs(m[p][c]) < 1e-9 {
			return v, false
		}
		m[c], m[p] = m[p], m[c]
		v[c], v[p] = v[p], v[c]
		for r := 0; r < 3; r++ {
			if r == c {
				continue
			}
			f := m[r][c] / m[c][c]
			for k := c; k < 3; k++ {
				m[r][k] -= f * m[c][k]
			}
			v[r] -= f * v[c]
		}
	}
	return [3]float64{v[0] / m[0][0], v[1] / m[1][1], v[2] / m[2][2]}, true
}

// battActivityLabel names an activity for the list.
func battActivityLabel(k string) string {
	switch k {
	case "reading":
		return "Reading"
	case "paper":
		return "Reading beside a paper book"
	case "today":
		return "Today"
	case "library":
		return "Library and lists"
	case "stats":
		return "Reading stats"
	case "browser":
		return "Web browser"
	case "claude":
		return "Claude"
	case "notes":
		return "Note pad"
	case "settings":
		return "Control centre and settings"
	case "battery":
		return "This page"
	case "typing":
		return "Typing"
	case "":
		return "Awake"
	}
	return strings.ToUpper(k[:1]) + k[1:]
}

// lastCharge is when the device last came off the charger (0 = never seen).
func lastCharge(rows []battRow) int64 {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].charging() {
			if i+1 < len(rows) {
				return rows[i+1].T
			}
			return rows[i].T
		}
	}
	return 0
}

// analyseBattery builds the page's picture of [from, to].
func analyseBattery(rows []battRow, from, to int64) battReport {
	rep := battReport{From: from, To: to}
	ivs := battIntervals(rows, from, to)
	into := map[int]battInterval{} // the step that ends at row i
	for _, iv := range ivs {
		into[iv.i+1] = iv
	}
	for i, r := range rows {
		if r.T < from || r.T > to {
			continue
		}
		p := battPt{T: r.T, Pct: r.SOC}
		if iv, ok := into[i]; ok {
			p.Charge = iv.charging
			p.Break = iv.kind == spanGap && iv.dt > 0
		}
		rep.Pts = append(rep.Pts, p)
		rep.NowPct = r.SOC
	}
	add := func(list *[]battSpan, iv battInterval) {
		s := *list
		if n := len(s); n > 0 && iv.a.T-s[n-1].To <= 90 {
			s[n-1].To = iv.b.T
		} else {
			s = append(s, battSpan{iv.a.T, iv.b.T})
		}
		*list = s
	}
	base, wMA, lMA := battFit(ivs)
	rep.WifiMA, rep.LightMA = wMA, lMA
	used := map[string]float64{}
	dur := map[string]float64{}
	var asleepMAh, offMAh, offH, lightH, lightLvl float64
	for _, iv := range ivs {
		if iv.kind == spanScreen {
			add(&rep.Screen, iv)
		}
		if iv.wifi && iv.kind != spanGap {
			add(&rep.Wifi, iv)
		}
		if iv.charging && iv.kind != spanGap {
			add(&rep.Charg, iv)
		}
		if iv.kind == spanSync && iv.a.Event == "alarm-wake" {
			rep.Syncs++
		}
		if iv.kind == spanGap || iv.charging {
			continue
		}
		h := iv.dt / 3600
		rep.CoveredH += h
		u := math.Max(iv.used, 0)
		rep.UsedMAh += u
		switch iv.kind {
		case spanAsleep:
			rep.AsleepH += h
			asleepMAh += u
			used["asleep"] += u
			dur["asleep"] += h
		case spanSync:
			used["sync"] += u
			dur["sync"] += h
		case spanScreen:
			rep.AwakeH += h
			if iv.wifi {
				rep.WifiAwakeH += h
			} else {
				offMAh += u
				offH += h
			}
			fl := float64(iv.a.FL) / 100
			if fl > 0 {
				lightH += h
				lightLvl += fl * h
			}
			pb, pw, pl := math.Max(base, 1), 0.0, lMA*fl
			if iv.wifi {
				pw = wMA
			}
			sum := pb + pw + pl
			used["wifi"] += u * pw / sum
			used["light"] += u * pl / sum
			k := "act:" + iv.b.Activity
			if iv.idle {
				k = "idle"
				rep.IdleH += h
			}
			used[k] += u * pb / sum
			dur[k] += h
		}
	}
	if rep.AsleepH > 0 {
		rep.SleepMA = asleepMAh / rep.AsleepH
	}
	if offH > 0 {
		rep.AwakeOffMA = offMAh / offH
	}
	if rep.CoveredH > 0 {
		rep.PctPerDay = rep.UsedMAh / battCapacityMAh * 100 / rep.CoveredH * 24
	}
	for k, u := range used {
		if u < 0.5 {
			continue // under a tenth of a percent: noise
		}
		it := battItem{Key: k, MAh: u}
		switch {
		case k == "asleep":
			it.Label = "Asleep"
			it.Detail = fmt.Sprintf("%s  ·  %.1f mA", hm(int(dur[k]*60+0.5)), rep.SleepMA)
		case k == "sync":
			it.Label = "Waking to sync"
			it.Detail = fmt.Sprintf("%s  ·  %s", plural(rep.Syncs, "wake-up"), hm(int(dur[k]*60+0.5)))
		case k == "wifi":
			it.Label = "Wi-Fi radio"
			it.Detail = fmt.Sprintf("on %s awake  ·  +%.0f mA", hm(int(rep.WifiAwakeH*60+0.5)), wMA)
		case k == "light":
			it.Label = "Frontlight"
			it.Detail = fmt.Sprintf("lit %s, around %.0f%%", hm(int(lightH*60+0.5)), lightLvl/math.Max(lightH, 1e-9)*100)
		case k == "idle":
			it.Label = "Left awake, untouched"
			it.Detail = fmt.Sprintf("%s with nothing changing on screen", hm(int(dur[k]*60+0.5)))
		default:
			it.Label = battActivityLabel(strings.TrimPrefix(k, "act:"))
			it.Detail = hm(int(dur[k]*60+0.5)) + " awake"
		}
		rep.Items = append(rep.Items, it)
	}
	sort.Slice(rep.Items, func(i, j int) bool {
		if rep.Items[i].MAh != rep.Items[j].MAh {
			return rep.Items[i].MAh > rep.Items[j].MAh
		}
		return rep.Items[i].Key < rep.Items[j].Key
	})
	battVerdict(&rep, used)
	return rep
}

// battVerdict decides whether anything needs tuning, and says why.
func battVerdict(rep *battReport, used map[string]float64) {
	pct := func(mah float64) float64 { return mah / battCapacityMAh * 100 }
	var bad, good []string
	if rep.CoveredH < 2 {
		rep.Healthy = true
		rep.Verdict = "Not enough on battery yet to judge."
		rep.Notes = []string{"A row is written each minute it is awake and at every sleep; give it a few hours off the charger."}
		return
	}
	if rep.AsleepH >= 2 && rep.SleepMA > 9 {
		bad = append(bad, fmt.Sprintf("Asleep it drew %.0f mA, %.1f× its usual %.0f: something is keeping it from sleeping deeply.",
			rep.SleepMA, rep.SleepMA/battUsualSleep, battUsualSleep))
	}
	if rep.IdleH >= 0.5 {
		bad = append(bad, fmt.Sprintf("It sat awake and untouched for %s (%.0f%% of the charge): sleep should have taken it sooner.",
			hm(int(rep.IdleH*60+0.5)), pct(used["idle"])))
	}
	if rep.AwakeH >= 1 && rep.WifiAwakeH > 1 && rep.WifiAwakeH/rep.AwakeH > 0.5 {
		bad = append(bad, fmt.Sprintf("Wi-Fi had power for %.0f%% of the awake time and cost %.0f%% of the charge.",
			rep.WifiAwakeH/rep.AwakeH*100, pct(used["wifi"])))
	}
	if rep.AwakeH-rep.WifiAwakeH >= 1 && rep.AwakeOffMA > 140 {
		bad = append(bad, fmt.Sprintf("Awake with the radio off it drew %.0f mA, against a usual %.0f.", rep.AwakeOffMA, battUsualAwake))
	}
	if s := used["sync"]; rep.UsedMAh > 0 && s/rep.UsedMAh > 0.15 {
		bad = append(bad, fmt.Sprintf("Waking to sync took %.0f%% of what was used: the syncs are running long.", s/rep.UsedMAh*100))
	}
	days := 0.0
	if rep.PctPerDay > 0 {
		days = 100 / rep.PctPerDay
	}
	pace := ""
	if days > 0 {
		pace = fmt.Sprintf("At this pace a full charge lasts about %s.", battDays(days))
	}
	if len(bad) == 0 {
		rep.Healthy = true
		rep.Verdict = "Nothing needs tuning."
		if rep.AsleepH >= 2 {
			good = append(good, fmt.Sprintf("Sleep is drawing %.1f mA, near its usual %.0f.", rep.SleepMA, battUsualSleep))
		}
		if len(rep.Items) > 0 {
			top := rep.Items[0]
			good = append(good, fmt.Sprintf("Most went to %s, which is as it should be.", strings.ToLower(top.Label)))
			if top.Key == "idle" || top.Key == "wifi" {
				good = good[:len(good)-1]
			}
		}
		rep.Notes = append([]string{pace}, good...)
		return
	}
	rep.Verdict = "Worth tuning."
	rep.Notes = append(bad, pace)
}

// battDays: 9.4 -> "9 days"; 0.6 -> "14 hours".
func battDays(d float64) string {
	if d < 1.5 {
		return fmt.Sprintf("%.0f hours", d*24)
	}
	return fmt.Sprintf("%.0f days", d)
}

// ------------------------------------------------------------- the page

// battWindows are the page's three spans of time.
var battWindows = []string{"Since charged", "Day", "Week"}

// BatteryPage is a full-screen modal over whatever was open; back returns
// to the control centre it came from.
type BatteryPage struct {
	rows []battRow
	win  int
	rep  battReport
	hits []coverHit
	rect image.Rectangle
}

func NewBatteryPage(a *App) *BatteryPage {
	p := &BatteryPage{rect: image.Rect(0, 0, a.W, a.H)}
	p.rows = loadBatteryLedger()
	p.analyse()
	return p
}

func (p *BatteryPage) Rect() image.Rectangle { return p.rect }

func (p *BatteryPage) drawsStatusBar() bool { return true }

// Reshape: rotation lays the page out again for the new shape, same window.
func (p *BatteryPage) Reshape(a *App) Modal {
	p.rect = image.Rect(0, 0, a.W, a.H)
	return p
}

func (p *BatteryPage) window() (int64, int64) {
	now := time.Now().Unix()
	if n := len(p.rows); n > 0 && p.rows[n-1].T > now {
		now = p.rows[n-1].T
	}
	switch p.win {
	case 1:
		return now - 24*3600, now
	case 2:
		return now - 7*24*3600, now
	}
	from := lastCharge(p.rows)
	if from == 0 {
		from = now - 24*3600
		if len(p.rows) > 0 {
			from = p.rows[0].T
		}
	}
	from = max64(from, now-14*24*3600) // a fortnight is as far as one picture goes
	from = min64(from, now-3600)       // and always at least the last hour
	return from, now
}

func (p *BatteryPage) analyse() {
	from, to := p.window()
	p.rep = analyseBattery(p.rows, from, to)
}

func (p *BatteryPage) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	pt := image.Pt(t.X, t.Y)
	if pt.In(queueBack) {
		a.ShowModal(NewControlCenter(a))
		return
	}
	for _, h := range p.hits {
		if pt.In(h.R) {
			h.Act()
			return
		}
	}
}

// battColors: the highlighter colours of the bands, from the highlight set.
var (
	battScreenCol = color.RGBA{255, 232, 110, 255} // yellow
	battWifiCol   = color.RGBA{150, 205, 245, 255} // blue
	battChargeCol = color.RGBA{170, 230, 150, 255} // green
	battSyncCol   = color.RGBA{250, 195, 130, 255} // orange
)

func (p *BatteryPage) Render(a *App) {
	statFaces()
	c := a.D.Canvas()
	FillRect(c, c.Bounds(), 255)
	DrawStatusBar(a)
	r := image.Rect(0, StatusBarH, a.W, a.H)
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	rep := p.rep
	p.hits = nil

	sub := "nothing logged yet"
	if len(rep.Pts) > 0 {
		sub = battRange(rep.From, rep.To)
	}
	y := queueHeader(c, r, "Battery", sub, true)
	HLine(c, x0, x1, y, 2, 0)
	y += 30

	// ---- the three figures: now, pace, a charge's length
	colW := (x1 - x0) / 3
	figs := []struct{ n, unit string }{
		{"–", "now"},
		{"–", "a day"},
		{"–", "a charge"},
	}
	if len(rep.Pts) > 0 {
		figs[0].n = fmt.Sprintf("%.0f%%", rep.NowPct)
	}
	if rep.PctPerDay > 0 && rep.CoveredH >= 2 {
		figs[1].n = fmt.Sprintf("%.0f%%", rep.PctPerDay)
		if rep.PctPerDay < 10 {
			figs[1].n = fmt.Sprintf("%.1f%%", rep.PctPerDay)
		}
		d := 100 / rep.PctPerDay
		if d < 1.5 {
			figs[2] = struct{ n, unit string }{fmt.Sprintf("%.0f", d*24), "hours a charge"}
		} else {
			figs[2] = struct{ n, unit string }{fmt.Sprintf("%.0f", d), "days a charge"}
		}
	}
	for i, f := range figs {
		x := x0 + colW*i
		w := DrawString(c, statMid, f.n, x, y+statMid.Asc, 0)
		DrawStringTop(c, Body, f.unit, x+w+12, y+statMid.Asc-Body.Asc, 60)
	}
	y += statMid.Line + 18

	// ---- the verdict, in a hand of its own
	DrawString(c, Bold, rep.Verdict, x0, y+Bold.Asc, 0)
	y += Bold.Line + 4
	notes := strings.TrimSpace(strings.Join(rep.Notes, " "))
	y = WrapDrawMax(c, BodyIt, notes, x0, y, x1-x0, 30, 3) + 22

	// ---- the window tabs
	tx := x0
	for i, l := range battWindows {
		i := i
		bw := Measure(Small, l) + 40
		br := image.Rect(tx, y, tx+bw, y+52)
		if i == p.win {
			FillRect(c, br, 0)
			DrawStringTop(c, Small, l, br.Min.X+20, br.Min.Y+(52-Small.Line)/2+2, 255)
		} else {
			StrokeRect(c, br, 2, 0)
			DrawStringTop(c, Small, l, br.Min.X+20, br.Min.Y+(52-Small.Line)/2+2, 0)
		}
		p.hits = append(p.hits, coverHit{R: br.Inset(-8), Act: func() {
			if p.win != i {
				p.win = i
				p.analyse()
				a.Render(RefreshAuto)
			}
		}})
		tx = br.Max.X + 16
	}
	y += 52 + 26

	// ---- how much room the rest needs: bands, axis, the list, the rates
	nb := 2
	if len(rep.Charg) > 0 {
		nb = 3
	}
	const bandH, rowH = 46, 84
	bandsH := nb*bandH + Small.Line + 12
	listTop := Small.Line + 14 + 22
	rates := Small.Line + 30
	bottom := r.Max.Y - 24
	rows := max(len(rep.Items), 1)
	// On its side the list goes to the right of the graph.
	wide := a.W > a.H
	gx1, lx0, ly := x1, x0, 0
	if wide {
		gx1 = x0 + (x1-x0)*57/100
		lx0 = gx1 + 56
		ly = y - 52 - 26 // level with the tabs
		rows = 0
	}
	graphH := 0
	for {
		graphH = bottom - y - bandsH - 30 - listTop - rows*rowH - rates
		if graphH >= 270 || rows <= 3 {
			break
		}
		rows--
	}
	graphH = clamp(graphH, 240, 460)

	// ---- the burn-down
	lblW := max(Measure(Small, "Charging"), Measure(Small, "100%")) + 20
	if wide {
		graphH = clamp(bottom-y-bandsH-30-rates, 240, 600)
	}
	plot := image.Rect(x0+lblW, y, gx1, y+graphH)
	p.drawGraph(c, plot)
	y = plot.Max.Y + 12

	// ---- the bands, under the graph and on its time axis
	type band struct {
		label string
		spans []battSpan
		col   color.RGBA
	}
	bands := []band{{"Screen", rep.Screen, battScreenCol}, {"Wi-Fi", rep.Wifi, battWifiCol}}
	if nb == 3 {
		bands = append(bands, band{"Charging", rep.Charg, battChargeCol})
	}
	for i, b := range bands {
		row := image.Rect(plot.Min.X, y, plot.Max.X, y+bandH)
		DrawStringTop(c, Small, b.label, x0, row.Min.Y+(bandH-Small.Line)/2, 60)
		HLine(c, plot.Min.X, plot.Max.X, row.Max.Y-1, 1, 225)
		p.drawBand(c, plot, row, b.spans, b.col, uint32(i))
		y += bandH
	}
	p.drawAxis(c, plot, y+6)
	y += Small.Line + 12 + 30

	// ---- where it went
	if wide {
		y = ly
	}
	x0 = lx0
	HLine(c, x0, x1, y, 1, 190)
	y += 22
	DrawTracked(c, Small, "WHERE IT WENT", x0, y, 60, 3)
	if rep.UsedMAh > 0 {
		right := fmt.Sprintf("%.0f%% used on battery over %s", rep.UsedMAh/battCapacityMAh*100, hm(int(rep.CoveredH*60+0.5)))
		if wide {
			right = fmt.Sprintf("%.0f%% in %s", rep.UsedMAh/battCapacityMAh*100, hm(int(rep.CoveredH*60+0.5)))
		}
		DrawStringTop(c, Small, right, x1-Measure(Small, right), y, 60)
	}
	y += Small.Line + 14
	if len(rep.Items) == 0 {
		DrawStringTop(c, BodyIt, "Nothing measured on battery in this window.", x0, y+10, 90)
		y += rowH
	}
	top := 0.0
	if len(rep.Items) > 0 {
		top = rep.Items[0].MAh
	}
	labW := (x1 - x0) * 46 / 100
	listEnd := bottom - rates
	for i, it := range rep.Items {
		more := 0
		if i < len(rep.Items)-1 {
			more = Small.Line + 16
		}
		if y+rowH+more > listEnd {
			rest := 0.0
			for _, o := range rep.Items[i:] {
				rest += o.MAh
			}
			DrawStringTop(c, Small, fmt.Sprintf("and %s more, %.1f%% between them", plural(len(rep.Items)-i, "thing"), rest/battCapacityMAh*100), x0, y+8, 90)
			y += Small.Line + 16
			break
		}
		g := uint8(0)
		DrawStringTop(c, Bold, fitText(Bold, it.Label, labW-10), x0, y, g)
		DrawStringTop(c, Small, fitText(Small, it.Detail, labW-10), x0, y+Bold.Line-2, 90)
		pc := it.MAh / battCapacityMAh * 100
		val := fmt.Sprintf("%.1f%%", pc)
		if pc >= 10 {
			val = fmt.Sprintf("%.0f%%", pc)
		}
		vw := Measure(Bold, "00.0%")
		DrawStringTop(c, Bold, val, x1-Measure(Bold, val), y+8, 0)
		barX0, barX1 := x0+labW, x1-vw-24
		bl := int(float64(barX1-barX0) * it.MAh / math.Max(top, 1e-9))
		p.inkBar(c, barX0, y+28, max(bl, 6), it.Key)
		y += rowH
	}

	// ---- against the usual, across the foot
	x0 = r.Min.X + qM
	y = max(y+6, bottom-Small.Line-8)
	var parts []string
	if rep.AsleepH >= 1 {
		parts = append(parts, fmt.Sprintf("asleep %.1f mA (usual %.0f)", rep.SleepMA, battUsualSleep))
	}
	if rep.AwakeOffMA > 0 {
		parts = append(parts, fmt.Sprintf("awake %.0f mA (usual %.0f)", rep.AwakeOffMA, battUsualAwake))
	}
	if rep.AwakeH > 0 {
		parts = append(parts, fmt.Sprintf("Wi-Fi adds %.0f mA", rep.WifiMA))
		parts = append(parts, fmt.Sprintf("full light %.0f mA", rep.LightMA))
	}
	if len(parts) > 0 {
		HLine(c, x0, x1, y-14, 1, 210)
		DrawStringTop(c, Small, fitText(Small, strings.Join(parts, "  ·  "), x1-x0), x0, y, 90)
	}
}

// battRange: "since Thu 14:05", "last 24 hours", "last 7 days".
func battRange(from, to int64) string {
	d := to - from
	switch {
	case d >= 7*24*3600-60 && d <= 7*24*3600+60:
		return "the last 7 days"
	case d >= 24*3600-60 && d <= 24*3600+60:
		return "the last 24 hours"
	}
	return "since " + time.Unix(from, 0).Format("Mon 15:04")
}

// tx maps a time onto the plot.
func (p *BatteryPage) tx(plot image.Rectangle, t int64) float64 {
	from, to := p.rep.From, p.rep.To+p.future()
	return float64(plot.Min.X) + float64(t-from)/float64(max64(to-from, 1))*float64(plot.Dx())
}

// future is how much time beyond now the plot shows, for the projection:
// a fifth of the window's width.
func (p *BatteryPage) future() int64 {
	if p.rep.PctPerDay <= 0 || len(p.rep.Pts) == 0 {
		return 0
	}
	return (p.rep.To - p.rep.From) / 4
}

func (p *BatteryPage) drawGraph(c *image.RGBA, plot image.Rectangle) {
	ty := func(pct float64) float64 {
		return float64(plot.Max.Y) - pct/100*float64(plot.Dy())
	}
	// the grid: dots, like the paper of a squared notebook
	for _, q := range []int{0, 25, 50, 75, 100} {
		y := int(ty(float64(q)))
		if q == 0 {
			HLine(c, plot.Min.X, plot.Max.X, y, 2, 0)
		} else {
			for x := plot.Min.X; x < plot.Max.X; x += 14 {
				FillRect(c, image.Rect(x, y, x+3, y+2), 175)
			}
		}
		if q%50 == 0 {
			l := fmt.Sprintf("%d%%", q)
			DrawStringTop(c, Small, l, plot.Min.X-14-Measure(Small, l), y-Small.Line/2, 90)
		}
	}
	// midnights, faintly
	from, to := p.rep.From, p.rep.To+p.future()
	for d := battMidnight(from); d < to; d += 24 * 3600 {
		if d <= from {
			continue
		}
		x := int(p.tx(plot, d))
		for y := plot.Min.Y; y < plot.Max.Y; y += 12 {
			FillRect(c, image.Rect(x, y, x+2, y+5), 200)
		}
	}
	// "now"
	if p.future() > 0 {
		x := int(p.tx(plot, p.rep.To))
		FillRect(c, image.Rect(x-1, plot.Min.Y, x+1, plot.Max.Y), 150)
	}
	pts := p.rep.Pts
	if len(pts) == 0 {
		msg := "The battery log is empty: it fills a row a minute while awake."
		DrawStringTop(c, BodyIt, fitText(BodyIt, msg, plot.Dx()-20), plot.Min.X+10, plot.Min.Y+plot.Dy()/2-BodyIt.Line, 90)
		return
	}
	// The charge in ink: one stroke per unbroken run, thinned out to a point
	// every few pixels, its width breathing a little along its length the
	// way a pen's does (deterministically, from where it is).
	var pen inkPen
	penOn := false
	clip := plot.Inset(-6)
	lastX := -100.0
	ink := func(x, y float64) {
		w := 4.2 + 0.9*math.Sin(x/41) + 0.4*math.Sin(x/13+1)
		pen.add(c, x, y, w, clip)
		penOn = true
	}
	lift := func() {
		if penOn {
			pen.end(c, clip)
		}
		pen, penOn, lastX = inkPen{}, false, -100
	}
	var prevX, prevY float64
	for i, q := range pts {
		x, y := p.tx(plot, q.T), ty(q.Pct)
		if i > 0 && q.Break {
			lift()
			// the gap: dotted, the app wasn't running to watch
			n := int(math.Hypot(x-prevX, y-prevY) / 10)
			for k := 1; k < n; k++ {
				f := float64(k) / float64(n)
				fillCircle(c, int(prevX+(x-prevX)*f), int(prevY+(y-prevY)*f), 2, 140)
			}
		}
		if q.Charge && i > 0 && !q.Break {
			lift()
			// on the charger: a fine grey line, it is going the other way
			Line(c, int(prevX), int(prevY), int(x), int(y), 2, 120)
			prevX, prevY = x, y
			continue
		}
		if x-lastX >= 3 || i == len(pts)-1 {
			if !penOn && i > 0 && !q.Break {
				ink(prevX, prevY)
			}
			ink(x, y)
			lastX = x
		}
		prevX, prevY = x, y
	}
	lift()
	// the projection: dashes from now to where it would run out
	if p.future() > 0 {
		last := pts[len(pts)-1]
		x0, y0 := p.tx(plot, last.T), ty(last.Pct)
		perS := p.rep.PctPerDay / 86400
		tEnd := p.rep.To + p.future()
		empty := p.rep.To + int64(last.Pct/perS)
		t1 := min64(tEnd, empty)
		x1, y1 := p.tx(plot, t1), ty(last.Pct-float64(t1-p.rep.To)*perS)
		n := int(math.Hypot(x1-x0, y1-y0) / 14)
		for k := 0; k < n; k += 2 {
			f0, f1 := float64(k)/float64(max(n, 1)), float64(k+1)/float64(max(n, 1))
			Line(c, int(x0+(x1-x0)*f0), int(y0+(y1-y0)*f0), int(x0+(x1-x0)*f1), int(y0+(y1-y0)*f1), 3, 90)
		}
		// its words above where it sets out, clear of the dashes going down
		lbl := "empty " + battWhen(empty, p.rep.To)
		lx := plot.Max.X - Measure(Small, lbl)
		ly := int(y0) - Small.Line - 40
		if ly < plot.Min.Y+4 { // charged high: under the dashes instead
			ly = plot.Max.Y - Small.Line - 10
		}
		DrawStringTop(c, Small, lbl, lx, ly, 60)
	}
}

// battWhen: when the projection runs out, as words.
func battWhen(t, now int64) string {
	d := t - now
	tm := time.Unix(t, 0)
	switch {
	case d < 20*3600:
		return "about " + tm.Format("15:04")
	case d < 6*24*3600:
		return "about " + tm.Format("Mon")
	}
	return "in about " + battDays(float64(d)/86400)
}

func battMidnight(t int64) int64 {
	tm := time.Unix(t, 0)
	return time.Date(tm.Year(), tm.Month(), tm.Day(), 0, 0, 0, 0, tm.Location()).Unix()
}

// drawBand lays the spans of one band as highlighter strokes, each seeded
// by when it began, so a stretch keeps its stroke from one look to the next.
func (p *BatteryPage) drawBand(c *image.RGBA, plot, row image.Rectangle, spans []battSpan, col color.RGBA, salt uint32) {
	type px struct {
		x0, x1 int
		t      int64
	}
	var runs []px
	for _, s := range spans {
		a, b := int(p.tx(plot, s.From)), int(math.Ceil(p.tx(plot, s.To)))
		if n := len(runs); n > 0 && a-runs[n-1].x1 <= 6 {
			runs[n-1].x1 = max(runs[n-1].x1, b)
			continue
		}
		runs = append(runs, px{a, max(b, a+2), s.From})
	}
	for _, r := range runs {
		h := fnv.New32a()
		fmt.Fprintf(h, "%d/%d", r.t, salt)
		b := hlBand{R: image.Rect(r.x0, row.Min.Y+14, r.x1, row.Max.Y-16), Seed: h.Sum32(), Col: col}
		markerStroke(c, b, plot.Dx())
	}
}

// drawAxis labels the time under the bands.
func (p *BatteryPage) drawAxis(c *image.RGBA, plot image.Rectangle, y int) {
	from, to := p.rep.From, p.rep.To+p.future()
	span := to - from
	lastEnd := -1000
	put := func(t int64, l string) {
		x := int(p.tx(plot, t))
		w := Measure(Small, l)
		lx := clamp(x-w/2, plot.Min.X-20, plot.Max.X-w)
		if lx < lastEnd+24 {
			return
		}
		FillRect(c, image.Rect(x-1, y-8, x+1, y-2), 120)
		DrawStringTop(c, Small, l, lx, y, 90)
		lastEnd = lx + w
	}
	if span > 40*3600 {
		for d := battMidnight(from) + 12*3600; d < to; d += 24 * 3600 {
			if d > from {
				put(d, time.Unix(d, 0).Format("Mon"))
			}
		}
		return
	}
	step := int64(3 * 3600)
	if span > 20*3600 {
		step = 6 * 3600
	} else if span < 5*3600 {
		step = 3600
	}
	first := battMidnight(from)
	for t := first; t < to; t += step {
		if t > from {
			put(t, time.Unix(t, 0).Format("15:04"))
		}
	}
}

// inkBar is a ranked row's bar: a flat-nibbed stroke, a little uneven, its
// shape fixed by what the row is.
func (p *BatteryPage) inkBar(c *image.RGBA, x, y, l int, key string) {
	h := fnv.New32a()
	h.Write([]byte(key))
	rnd := markerRand(h.Sum32())
	rnd.next()
	var pen inkPen
	clip := c.Bounds()
	steps := max(l/12, 2)
	tilt := (rnd.next() - 0.5) * 2
	for i := 0; i <= steps; i++ {
		f := float64(i) / float64(steps)
		w := 13 + 2*math.Sin(f*math.Pi*1.3+rnd.next()*0.3)
		if i == 0 || i == steps {
			w -= 3
		}
		pen.add(c, float64(x)+f*float64(l), float64(y)+tilt*f+math.Sin(f*5+rnd.next())*0.6, w, clip)
	}
	pen.end(c, clip)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
