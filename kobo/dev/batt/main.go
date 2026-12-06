// batt summarises the kit battery ledger (see kit/battery_linux.go) read from
// stdin: drain while awake vs asleep, per app + build, so a change that costs
// battery shows up as a number. Run via `./dev/dev battery`.
//
// Each pair of consecutive rows is one interval, classified by the EARLIER row:
//
//	asleep   it was a "suspend" row (the next row is the wake)
//	awake    the app was running and logged again within 3 minutes
//	(gap)    anything longer — app not running (Nickel, powered off): ignored
//
// Intervals touching a charging/full row are dropped: the coulomb counter is
// going the other way.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"time"
)

type row struct {
	t                         int64
	event, app, build, status string
	soc, charge               float64 // %, uAh
	fl, wifi                  float64
	refreshes, fulls, megapix float64
}

type bucket struct {
	awakeS, awakeUAh, asleepS, asleepUAh float64
	refreshes, fulls, megapix            float64
	flS, wifiS                           float64 // time-weighted
	first, last                          int64
}

const capacityMAh = 1890.0 // Libra Colour charge_full_design

func main() {
	hours := flag.Float64("hours", 0, "only the last N hours (0 = everything)")
	flag.Parse()
	rd := csv.NewReader(os.Stdin)
	rd.FieldsPerRecord = -1 // rows gained an activity column in December 2026
	recs, err := rd.ReadAll()
	if err != nil {
		fmt.Fprintln(os.Stderr, "batt:", err)
		os.Exit(1)
	}
	f := func(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
	var rows []row
	for _, r := range recs {
		if len(r) < 15 || r[0] == "unix" {
			continue
		}
		t, err := strconv.ParseInt(r[0], 10, 64)
		if err != nil {
			continue
		}
		rows = append(rows, row{t: t, event: r[1], app: r[2], build: r[3], soc: f(r[4]), charge: f(r[5]),
			status: r[9], fl: f(r[10]), wifi: f(r[11]), refreshes: f(r[12]), fulls: f(r[13]), megapix: f(r[14])})
	}
	if len(rows) < 2 {
		fmt.Println("not enough battery data yet (need at least two rows; one is written per minute)")
		return
	}
	cutoff := int64(0)
	if *hours > 0 {
		cutoff = rows[len(rows)-1].t - int64(*hours*3600)
	}
	discharging := func(r row) bool { return r.status == "Discharging" || r.status == "Not charging" }
	buckets := map[string]*bucket{}
	var keys []string
	skippedCharging := 0.0
	for i := 0; i+1 < len(rows); i++ {
		a, b := rows[i], rows[i+1]
		dt := float64(b.t - a.t)
		if a.t < cutoff || dt <= 0 || a.event == "exit" {
			continue
		}
		if !discharging(a) || !discharging(b) {
			skippedCharging += dt
			continue
		}
		key := a.app + " @ " + a.build
		bk := buckets[key]
		if bk == nil {
			bk = &bucket{first: a.t}
			buckets[key] = bk
			keys = append(keys, key)
		}
		bk.last = b.t
		used := a.charge - b.charge // uAh
		if a.event == "suspend" {
			bk.asleepS += dt
			bk.asleepUAh += used
			continue
		}
		if dt > 180 {
			continue // app wasn't running across this gap
		}
		bk.awakeS += dt
		bk.awakeUAh += used
		// b's counters cover (a, b]
		bk.refreshes += b.refreshes
		bk.fulls += b.fulls
		bk.megapix += b.megapix
		bk.flS += a.fl * dt
		bk.wifiS += a.wifi * dt
	}
	sort.Strings(keys)
	last := rows[len(rows)-1]
	fmt.Printf("battery now: %.0f%% (%.0f mAh), %s — %d rows, %s → %s\n\n", last.soc, last.charge/1000, last.status, len(rows),
		time.Unix(rows[0].t, 0).Format("2 Jan 15:04"), time.Unix(last.t, 0).Format("2 Jan 15:04"))
	if len(keys) == 0 {
		fmt.Printf("no discharging intervals yet (%.1f h logged while charging — unplug to measure)\n", skippedCharging/3600)
		return
	}
	for _, k := range keys {
		b := buckets[k]
		fmt.Printf("%s   (%s → %s)\n", k, time.Unix(b.first, 0).Format("2 Jan 15:04"), time.Unix(b.last, 0).Format("2 Jan 15:04"))
		if b.awakeS > 0 {
			h := b.awakeS / 3600
			ma := b.awakeUAh / 1000 / h
			fmt.Printf("  awake   %6.2f h   %7.1f mA avg   %5.1f %%/h   ≈ %5.1f h screen-on per charge\n", h, ma, ma/capacityMAh*100, safeDiv(capacityMAh, ma))
			fmt.Printf("          %6.0f refreshes/h (%.0f full)   %6.1f megapixels/h   frontlight %2.0f%%   wifi on %3.0f%%\n",
				b.refreshes/h, b.fulls/h, b.megapix/h, b.flS/b.awakeS, b.wifiS/b.awakeS*100)
		}
		if b.asleepS > 0 {
			h := b.asleepS / 3600
			ma := b.asleepUAh / 1000 / h
			fmt.Printf("  asleep  %6.2f h   %7.2f mA avg   %5.2f %%/day ≈ %5.0f days standby per charge\n", h, ma, ma*24/capacityMAh*100, safeDiv(capacityMAh, ma)/24)
		}
		fmt.Println()
	}
	if skippedCharging > 0 {
		fmt.Printf("(%.1f h on the charger excluded)\n", skippedCharging/3600)
	}
}

func safeDiv(a, b float64) float64 {
	if b <= 0 {
		return 0
	}
	return a / b
}
