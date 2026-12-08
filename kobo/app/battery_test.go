package main

import (
	"fmt"
	"strings"
	"testing"
)

// ledger builds a CSV from compact steps: each is (event, seconds since the
// previous row, mA drawn over that step, wifi, frontlight, refreshes, activity).
type bstep struct {
	ev          string
	dt          int
	ma          float64
	wifi, fl    int
	ref         int
	act, status string
}

func ledgerCSV(steps []bstep, old bool) []byte {
	var b strings.Builder
	t, charge := int64(1_765_000_000), 1_500_000.0
	for _, s := range steps {
		t += int64(s.dt)
		charge -= s.ma * 1000 * float64(s.dt) / 3600
		st := s.status
		if st == "" {
			st = "Discharging"
		}
		fmt.Fprintf(&b, "%d,%s,ll,b,%.0f,%.0f,0,0,0,%s,%d,%d,%d,0,0.00,", t, s.ev, charge/18900, charge, st, s.fl, s.wifi, s.ref)
		if !old {
			b.WriteString("," + s.act)
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

func TestBatteryAttribution(t *testing.T) {
	var st []bstep
	st = append(st, bstep{ev: "start", act: "today"})
	for i := 0; i < 60; i++ { // an hour reading, radio off, light 50%
		st = append(st, bstep{ev: "tick", dt: 60, ma: 96 + 20, fl: 50, ref: 4, act: "reading"})
	}
	st = append(st, bstep{ev: "wifi-on", dt: 10, ma: 96, wifi: 1, act: "reading"})
	for i := 0; i < 30; i++ { // half an hour in the browser, radio on
		st = append(st, bstep{ev: "tick", dt: 60, ma: 96 + 74, wifi: 1, ref: 4, act: "browser"})
	}
	st = append(st, bstep{ev: "suspend", dt: 30, ma: 96, act: "browser"})
	st = append(st, bstep{ev: "wake", dt: 10 * 3600, ma: 5})
	rows := parseBattLedger(ledgerCSV(st, false))
	rep := analyseBattery(rows, rows[0].T, rows[len(rows)-1].T)

	if len(rep.Items) == 0 || rep.Items[0].Key != "act:reading" {
		t.Fatalf("reading should top the list: %+v", rep.Items)
	}
	got := map[string]float64{}
	for _, it := range rep.Items {
		got[it.Key] = it.MAh
	}
	if s := got["asleep"]; s < 49 || s > 51 {
		t.Errorf("asleep %.1f mAh, want 50", s)
	}
	if w := got["wifi"]; w < 25 || w > 45 {
		t.Errorf("wifi %.1f mAh, want about 37", w)
	}
	if rep.SleepMA < 4.9 || rep.SleepMA > 5.1 {
		t.Errorf("sleep %.2f mA", rep.SleepMA)
	}
	if !rep.Healthy {
		t.Errorf("a normal day should be healthy: %s %v", rep.Verdict, rep.Notes)
	}
	if len(rep.Screen) != 1 || len(rep.Wifi) != 1 {
		t.Errorf("screen %v wifi %v: want one span each", rep.Screen, rep.Wifi)
	}
	var sum float64
	for _, it := range rep.Items {
		sum += it.MAh
	}
	if d := sum - rep.UsedMAh; d > 0.6 || d < -0.6 {
		t.Errorf("items add to %.1f, used %.1f", sum, rep.UsedMAh)
	}
}

func TestBatteryFlagsBadSleepAndIdle(t *testing.T) {
	st := []bstep{{ev: "start", act: "today"}}
	for i := 0; i < 40; i++ { // left on the desk: nothing drawn for 40 minutes
		st = append(st, bstep{ev: "tick", dt: 60, ma: 95, act: "library"})
	}
	st = append(st, bstep{ev: "suspend", dt: 30, ma: 95})
	st = append(st, bstep{ev: "wake", dt: 8 * 3600, ma: 22}) // a bad sleep
	rows := parseBattLedger(ledgerCSV(st, false))
	rep := analyseBattery(rows, rows[0].T, rows[len(rows)-1].T)
	if rep.Healthy {
		t.Fatalf("should want tuning: %v", rep.Notes)
	}
	all := strings.Join(rep.Notes, " ")
	for _, want := range []string{"Asleep it drew 22 mA", "untouched"} {
		if !strings.Contains(all, want) {
			t.Errorf("notes lack %q: %s", want, all)
		}
	}
}

func TestBatteryOldRowsAndCharging(t *testing.T) {
	st := []bstep{{ev: "start"}}
	for i := 0; i < 30; i++ {
		st = append(st, bstep{ev: "tick", dt: 60, ma: -500, ref: 2, status: "Charging"})
	}
	for i := 0; i < 30; i++ {
		st = append(st, bstep{ev: "tick", dt: 60, ma: 100, ref: 2})
	}
	st = append(st, bstep{ev: "exit", dt: 60, ma: 100})
	st = append(st, bstep{ev: "start", dt: 3 * 3600, ma: 20}) // Nickel ran in between: a gap
	rows := parseBattLedger(ledgerCSV(st, true))
	if rows[5].Activity != "" {
		t.Fatalf("old rows carry no activity")
	}
	if lc := lastCharge(rows); lc != rows[31].T {
		t.Errorf("last charge %d, want %d", lc, rows[31].T)
	}
	rep := analyseBattery(rows, rows[0].T, rows[len(rows)-1].T)
	if len(rep.Charg) != 1 {
		t.Errorf("charging spans %v", rep.Charg)
	}
	if rep.CoveredH > 0.6 {
		t.Errorf("the gap and the charge are not covered time: %.2f h", rep.CoveredH)
	}
	if !rep.Pts[len(rep.Pts)-1].Break {
		t.Errorf("the line should break across the gap")
	}
}

// The gauge does not count in sleep: at a wake it still reads what it read
// at the suspend, and the night's drop arrives a few seconds later. These are
// the ledger's own rows around the 06:10 alarm wake of 7 Dec 2026, which the
// page booked as a 68 mAh sync ("37% waking to sync"). The sync took 5 s.
func TestBatteryStaleGaugeAtWake(t *testing.T) {
	csv := `1796558404,suspend,listenlater,fe7f5f5,94,1789000,-15548,4314000,250,Discharging,0,1,1,1,2.12,after alarm,reading
1796576999,alarm-wake,listenlater,fe7f5f5,94,1789000,-96668,4304000,250,Discharging,0,0,0,0,0.00,,reading
1796577002,wifi-on,listenlater,fe7f5f5,91,1721000,-15210,4276000,220,Discharging,0,1,0,0,0.00,,reading
1796577004,suspend,listenlater,fe7f5f5,91,1721000,-15210,4276000,220,Discharging,0,1,1,1,2.12,after alarm,reading
1796577007,wifi-off,listenlater,fe7f5f5,91,1720000,-44616,4269000,220,Discharging,0,0,0,0,0.00,,reading
1796612399,wake,listenlater,fe7f5f5,85,1617000,-15210,4205000,240,Discharging,40,0,1,0,2.12,slept=75256,reading
1796612410,wifi-on,listenlater,fe7f5f5,84,1591000,-155142,4183000,280,Discharging,40,1,1,1,2.12,,reading
1796612470,tick,listenlater,fe7f5f5,84,1588000,-155142,4183000,280,Discharging,40,1,0,0,0.00,,reading
`
	rows := parseBattLedger([]byte(csv))
	rep := analyseBattery(rows, rows[0].T, rows[len(rows)-1].T)
	got := map[string]float64{}
	for _, it := range rep.Items {
		got[it.Key] = it.MAh
	}
	if got["sync"] > 1 {
		t.Errorf("a 5-second sync booked %.1f mAh: the night's drop is landing on it (%+v)", got["sync"], rep.Items)
	}
	if rep.SleepMA < 10 || rep.SleepMA > 16 {
		t.Errorf("sleep should carry the night's drop, ~13 mA; got %.1f", rep.SleepMA)
	}
	if rep.Syncs != 1 {
		t.Errorf("syncs = %d, want 1", rep.Syncs)
	}
}
