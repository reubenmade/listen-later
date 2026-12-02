//go:build linux && !sim

package kit

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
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
//	megapixels, note
//
// event: start | tick | suspend | wake | exit.  note: free text (wake carries
// "slept=<seconds>").  Rows are tiny and fsync'd; FAT loses unsynced writes.
const (
	batteryLogPath = "/mnt/onboard/.adds/reubenos/battery.log"
	batteryHeader  = "unix,event,app,build,soc_pct,charge_uAh,current_uA,voltage_uV,temp_dC,status,frontlight_pct,wifi,refreshes,full_refreshes,megapixels,note\n"
	batteryMaxSize = 4 << 20
)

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
		}
	}()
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
	if wifiIsUp() {
		wifi = 1
	}
	row := fmt.Sprintf("%d,%s,%s,%s,%s,%s,%s,%s,%s,%s,%d,%d,%d,%d,%.2f,%s\n",
		time.Now().Unix(), event, b.app, Build,
		rd("capacity"), rd("charge_now"), rd("current_now"), rd("voltage_now"), rd("temp"), rd("status"),
		fl, wifi,
		statRefreshes.Swap(0), statFulls.Swap(0), float64(statPixels.Swap(0))/1e6, note)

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
