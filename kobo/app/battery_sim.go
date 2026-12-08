//go:build sim

package main

import (
	"fmt"
	"image"
	"log"
	"math"
	"os"
	"strings"
	"time"
)

// simBatteryOverride, when set, replaces the sim's made-up ledger.
var simBatteryOverride []byte

// loadBatteryLedger in the simulator: three and a half days off the charger,
// made up but shaped like the device's own (5.3 mA asleep, ~95 mA awake,
// +74 for the radio, +40 at full light): nights asleep with two syncs each,
// reading morning and evening, a browser session, and one afternoon left
// awake on the desk.
func loadBatteryLedger() []battRow {
	if simBatteryOverride != nil {
		return parseBattLedger(simBatteryOverride)
	}
	return parseBattLedger(simBatteryCSV(time.Now(), 84))
}

func simBatteryCSV(now time.Time, hours int) []byte {
	var b strings.Builder
	b.WriteString("unix,event,app,build,soc_pct,charge_uAh,current_uA,voltage_uV,temp_dC,status,frontlight_pct,wifi,refreshes,full_refreshes,megapixels,note,activity\n")
	start := now.Add(-time.Duration(hours) * time.Hour).Truncate(time.Minute)
	charge := 1890000.0 * 0.99
	t := start
	row := func(ev, status string, fl, wifi, ref int, act string) {
		soc := math.Round(charge / 1890000 * 100)
		fmt.Fprintf(&b, "%d,%s,listenlater,sim,%.0f,%.0f,0,3900000,250,%s,%d,%d,%d,0,0.00,,%s\n",
			t.Unix(), ev, soc, charge, status, fl, wifi, ref, act)
	}
	// on the charger first, an hour of it, so "since charged" has an edge
	for i := 0; i < 60; i++ {
		row("tick", "Charging", 0, 0, 1, "today")
		charge = math.Min(charge+1890000*0.0016, 1890000)
		t = t.Add(time.Minute)
	}
	charge = 1890000
	awake := func(mins int, fl, wifi int, act string, idle bool) {
		for i := 0; i < mins && t.Before(now); i++ {
			ma := 90.0 + float64(fl)*0.4 + float64(wifi)*74 + 6*math.Sin(float64(t.Unix())/97)
			charge -= ma * 1000 / 60
			t = t.Add(time.Minute)
			ref := 3
			if idle {
				ref = 0
			}
			row("tick", "Discharging", fl, wifi, ref, act)
		}
	}
	sleep := func(mins int) {
		if !t.Before(now) {
			return
		}
		row("suspend", "Discharging", 0, 0, 0, "")
		d := time.Duration(mins) * time.Minute
		if t.Add(d).After(now) {
			d = now.Sub(t)
		}
		charge -= 5.3 * 1000 * d.Hours()
		t = t.Add(d)
		row("wake", "Discharging", 0, 0, 0, "")
	}
	sync := func() { // the clock wakes it: radio up three minutes, then asleep
		row("alarm-wake", "Discharging", 0, 0, 0, "")
		row("wifi-on", "Discharging", 0, 1, 0, "")
		for i := 0; i < 3; i++ {
			charge -= 165 * 1000 / 60
			t = t.Add(time.Minute)
			row("tick", "Discharging", 0, 1, 0, "")
		}
		row("wifi-off", "Discharging", 0, 0, 0, "")
		row("suspend", "Discharging", 0, 0, 0, "after alarm")
	}
	day := 0
	for t.Before(now) {
		h := t.Hour()
		switch {
		case h >= 7 && h < 8:
			awake(5, 0, 1, "today", false)
			awake(40, 30, 0, "reading", false)
			sleep(30)
		case h == 13 && day == 1:
			awake(10, 20, 0, "library", false)
			awake(75, 20, 0, "library", true) // put down without sleeping
			sleep(30)
		case h == 18:
			awake(25, 15, 1, "browser", false)
			sleep(60)
		case h >= 21 && h < 23:
			awake(70, 45, 0, "reading", false)
			awake(4, 45, 1, "settings", false)
			sleep(40)
		case h == 23 || h < 7:
			// the night: asleep, woken at one and half past six to sync
			row("suspend", "Discharging", 0, 0, 0, "")
			for _, at := range []int{1, 6} {
				next := time.Date(t.Year(), t.Month(), t.Day(), at, 30, 0, 0, t.Location())
				if !next.After(t) {
					next = next.Add(24 * time.Hour)
				}
				if next.After(now) {
					break
				}
				charge -= 5.3 * 1000 * next.Sub(t).Hours()
				t = next
				sync()
			}
			wakeAt := time.Date(t.Year(), t.Month(), t.Day(), 7, 0, 0, 0, t.Location())
			if !wakeAt.After(t) {
				wakeAt = wakeAt.Add(24 * time.Hour)
			}
			if wakeAt.After(now) {
				wakeAt = now
			}
			charge -= 5.3 * 1000 * wakeAt.Sub(t).Hours()
			t = wakeAt
			row("wake", "Discharging", 0, 0, 0, "")
			day++
		default:
			awake(3, 0, 0, "today", false)
			sleep(120)
		}
	}
	return []byte(b.String())
}

// batterySim renders the control centre and the Battery page's states
// without walking the whole scenario (ll-sim battery OUTDIR).
func batterySim(out string) {
	InitFonts()
	d := NewSimDisplay(out, 1264, 1680)
	os.RemoveAll(out + "/data")
	a := NewApp(d, OpenStore(out+"/data"))
	a.stack = append(a.stack, NewPager())
	a.Render(RefreshFull)
	tap := func(x, y int) {
		a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
		a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	}
	mid := func(r image.Rectangle) (int, int) { return (r.Min.X + r.Max.X) / 2, (r.Min.Y + r.Max.Y) / 2 }
	tap(600, 20)
	d.Snap("control-center")
	tap(600, 700)
	bp, ok := a.modal.(*BatteryPage)
	if !ok {
		log.Printf("sim: FAIL the battery row did not open the Battery page (%T)", a.modal)
		return
	}
	d.Snap("battery")
	for i, name := range []string{"battery-day", "battery-week"} {
		tap(mid(bp.hits[i+1].R))
		d.Snap(name)
	}
	tap(mid(bp.hits[0].R))
	a.SetTurn(1)
	d.Snap("battery-landscape")
	a.SetTurn(0)
	simBatteryOverride = []byte("unix,event\n")
	a.ShowModal(NewBatteryPage(a))
	d.Snap("battery-empty")
	// a bad night and an afternoon left awake: the page should say so
	simBatteryOverride = simBadBatteryCSV(time.Now())
	a.ShowModal(NewBatteryPage(a))
	d.Snap("battery-tune")
	simBatteryOverride = nil
	tap(mid(queueBack))
	if _, ok := a.modal.(*ControlCenter); !ok {
		log.Printf("sim: FAIL back from the Battery page did not return to the control centre (%T)", a.modal)
	}
	d.Snap("battery-back")
	// the sleep sheet: wake-to-sync times, then how long a sleep stays shallow
	sh := sleepSheet(a).(*ListSheet)
	a.ShowModal(sh)
	d.Snap("sleep-sheet")
	sh.page = 1
	a.Render(RefreshFull)
	d.Snap("sleep-sheet-2")
}

// simBadBatteryCSV: the usual days, but sleep drawing 24 mA.
func simBadBatteryCSV(now time.Time) []byte {
	rows := parseBattLedger(simBatteryCSV(now, 40))
	// re-spend: every sleep step costs 24 mA instead of 5.3
	var out strings.Builder
	out.WriteString("unix,event,app,build,soc_pct,charge_uAh,current_uA,voltage_uV,temp_dC,status,frontlight_pct,wifi,refreshes,full_refreshes,megapixels,note,activity\n")
	extra := 0.0
	for i, r := range rows {
		if i > 0 && rows[i-1].Event == "suspend" && !rows[i-1].charging() {
			extra += 19 * 1000 * float64(r.T-rows[i-1].T) / 3600
		}
		ch := math.Max(r.Charge-extra, 0)
		fmt.Fprintf(&out, "%d,%s,ll,sim,%.0f,%.0f,0,0,0,%s,%d,%d,%d,0,0.00,,%s\n",
			r.T, r.Event, math.Round(ch/18900), ch, r.Status, r.FL, r.Wifi, r.Refreshes, r.Activity)
	}
	return []byte(out.String())
}
