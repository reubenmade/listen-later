//go:build linux && !sim

package kit

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Battery ledger. Every kit app appends to ONE shared file so battery life can
// be compared across builds and features:
//
//	/mnt/onboard/.adds/reubenos/battery.log     (CSV; ".log" so Nickel won't import it)
//
// One row per minute while awake, plus a row at every state change (start,
// suspend, wake, exit). Each row carries the fuel gauge's coulomb counter
// (charge_uAh — far finer than the percentage) and what the device was doing
// since the previous row: e-ink refreshes by class, pixels driven, frontlight,
// Wi-Fi. `./dev/dev battery` turns it into mAh/hour awake vs asleep per build.
//
// Columns:
//
//	unix, event, app, build, soc_pct, charge_uAh, current_uA, voltage_uV,
//	temp_dC, status, frontlight_pct, wifi, refreshes, full_refreshes,
//	megapixels, note, activity
//
// event: start | tick | suspend | wake | alarm-wake | wifi-on | wifi-off |
// exit.  wifi: 1 while the radio has power (WifiPowered), joined or not — it
// is the chip, not the network, that costs; wifi-on/off rows mark the change
// within ~5 s, so a sync shorter than a minute still shows.  note: free text
// without commas (wake carries "slept=<seconds>").  activity: what the app
// was doing for most of the time since the previous row, as it last told
// SetActivity ("reading", "today", ...); the column is new in December 2026,
// so older rows have 16 fields.  Rows are tiny and fsync'd; FAT loses
// unsynced writes.  The app's Battery page (app/battery.go) reads this file.
const (
	batteryLogPath = "/mnt/onboard/.adds/reubenos/battery.log"
	batteryHeader  = "unix,event,app,build,soc_pct,charge_uAh,current_uA,voltage_uV,temp_dC,status,frontlight_pct,wifi,refreshes,full_refreshes,megapixels,note,activity\n"
	batteryMaxSize = 4 << 20
)

// BatteryLogPath is the ledger; BatteryLogPath's ".1.log" sibling holds the
// rows before the last rotation.
const BatteryLogPath = batteryLogPath

// Build identifies the binary in the ledger. Set it at link time:
//
//	go build -ldflags "-X github.com/reubenmade/kobo-pkm/kit.Build=$(git rev-parse --short HEAD)"
var Build = "dev"

// Refresh accounting, bumped by FB.Refresh.
var (
	statRefreshes atomic.Uint64
	statFulls     atomic.Uint64
	statPixels    atomic.Uint64
)

func countRefresh(pixels int, full bool) {
	statRefreshes.Add(1)
	statPixels.Add(uint64(pixels))
	if full {
		statFulls.Add(1)
	}
}

type batteryLog struct {
	mu  sync.Mutex
	app string
}

var battery *batteryLog

// startBatteryLog begins the ledger for this process (called by Run).
func startBatteryLog(app string) {
	battery = &batteryLog{app: app}
	battery.Event("start", "")
	go func() {
		for range time.Tick(time.Minute) {
			battery.Event("tick", "")
			stallTick() // a stalled power driver (stall_linux.go)
		}
	}()
	// The radio's power, watched: a sync is often over inside the minute
	// between ticks. A sysfs read every 5 s while awake costs nothing.
	go func() {
		was := WifiPowered()
		for range time.Tick(5 * time.Second) {
			if now := WifiPowered(); now != was {
				was = now
				if now {
					battery.Event("wifi-on", "")
				} else {
					battery.Event("wifi-off", "")
				}
			}
		}
	}()
}

// BatteryEvent appends a row to the ledger now (for an app's own state
// changes). Safe before Run: it does nothing then.
func BatteryEvent(event, note string) { battery.Event(event, note) }

// What the app is doing, for the ledger's activity column: the time spent in
// each since the last row, and the one now.
var act struct {
	sync.Mutex
	cur   string
	since time.Time
	tally map[string]time.Duration
}

// SetActivity names what the app is doing from now on ("reading", "today",
// "browser"...). Cheap; call it as often as convenient.
func SetActivity(name string) {
	act.Lock()
	defer act.Unlock()
	if name == act.cur {
		return
	}
	now := time.Now() // monotonic: a suspend adds nothing
	if act.tally == nil {
		act.tally = map[string]time.Duration{}
	}
	if act.cur != "" {
		act.tally[act.cur] += now.Sub(act.since)
	}
	act.cur, act.since = name, now
}

// takeActivity is the activity that held most of the time since the last
// call, and starts the count again.
func takeActivity() string {
	act.Lock()
	defer act.Unlock()
	now := time.Now()
	if act.cur != "" {
		if act.tally == nil {
			act.tally = map[string]time.Duration{}
		}
		act.tally[act.cur] += now.Sub(act.since)
		act.since = now
	}
	best, bestD := act.cur, time.Duration(-1)
	for k, d := range act.tally {
		if d > bestD || d == bestD && k < best {
			best, bestD = k, d
		}
	}
	act.tally = map[string]time.Duration{}
	return best
}

func battNode() string {
	m, _ := filepath.Glob("/sys/class/power_supply/*/charge_now")
	if len(m) > 0 {
		return filepath.Dir(m[0])
	}
	m, _ = filepath.Glob("/sys/class/power_supply/*/capacity")
	if len(m) > 0 {
		return filepath.Dir(m[0])
	}
	return ""
}

// Event appends one row. Safe from any goroutine; nil-safe.
func (b *batteryLog) Event(event, note string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	node := battNode()
	rd := func(name string) string {
		if node == "" {
			return ""
		}
		return readTrim(filepath.Join(node, name))
	}
	fl, _ := FrontlightPercent()
	wifi := 0
	if WifiPowered() {
		wifi = 1
	}
	clean := func(s string) string { return strings.NewReplacer(",", ";", "\n", " ").Replace(s) }
	note = clean(note)
	row := fmt.Sprintf("%d,%s,%s,%s,%s,%s,%s,%s,%s,%s,%d,%d,%d,%d,%.2f,%s,%s\n",
		time.Now().Unix(), event, b.app, Build,
		rd("capacity"), rd("charge_now"), rd("current_now"), rd("voltage_now"), rd("temp"), rd("status"),
		fl, wifi,
		statRefreshes.Swap(0), statFulls.Swap(0), float64(statPixels.Swap(0))/1e6, note, clean(takeActivity()))

	os.MkdirAll(filepath.Dir(batteryLogPath), 0o755)
	if st, err := os.Stat(batteryLogPath); err == nil && st.Size() > batteryMaxSize {
		os.Rename(batteryLogPath, batteryLogPath[:len(batteryLogPath)-4]+".1.log")
	}
	_, statErr := os.Stat(batteryLogPath)
	f, err := os.OpenFile(batteryLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("battery: %v", err)
		return
	}
	if statErr != nil {
		f.WriteString(batteryHeader)
	}
	f.WriteString(row)
	f.Sync()
	f.Close()
}
