//go:build linux && !sim

package kit

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A stalled power driver. On 19 Dec 2026, after six days up, the kernel's
// bd71827 driver stopped updating: from 09:40 every battery reading
// (charge, current, voltage, status) repeated the same numbers to the
// microvolt, and when the cable went in, bd71827_ac read ~5 V but online=0
// and the battery stayed "Discharging". So no "+", no charge light (the LED
// follows the same driver), and the kernel refused every suspend ("charge
// detect work is pending", EPERM). A reboot cleared it at once.
//
// The live readings move every poll (~10 s): the voltage alone differs in
// its last digits from one read to the next, on battery or on the charger.
// Identical readings across stallAfter of AWAKE time (Go's monotonic clock
// pauses in suspend, where the gauge does not count either) mean the driver
// is stuck. The app then reboots the device the next time it goes to sleep
// (never while it is being used), at most once per stallRebootEvery.
const (
	stallAfter       = 20 * time.Minute
	stallRebootEvery = 6 * time.Hour
	stallStamp       = "/mnt/onboard/.adds/reubenos/stall-reboot" // unix seconds of the last one
)

var stallMu sync.Mutex
var stallSig string
var stallSince time.Time // monotonic: counts awake time only

// powerSignature: the driver's readings, joined; "" when there is no gauge.
func powerSignature() string {
	node := battNode()
	if node == "" {
		return ""
	}
	var b strings.Builder
	for _, f := range []string{"charge_now", "current_now", "voltage_now", "status"} {
		b.WriteString(readTrim(filepath.Join(node, f)))
		b.WriteByte('|')
	}
	return b.String()
}

// stallTick samples the readings (the battery ledger's minute tick calls it).
func stallTick() {
	sig := powerSignature()
	stallMu.Lock()
	defer stallMu.Unlock()
	if sig == "" || sig != stallSig {
		stallSig, stallSince = sig, time.Now()
	}
}

// driverStalled: the readings have not moved for stallAfter awake.
func driverStalled() (bool, time.Duration) {
	stallTick()
	stallMu.Lock()
	defer stallMu.Unlock()
	d := time.Since(stallSince)
	return stallSig != "" && d >= stallAfter, d
}

// cableUndetected: power on the charger input that the driver has not
// noticed (the stall's other face, logged for the record).
func cableUndetected() bool {
	for _, d := range []string{"bd71827_ac", "bd71827_usb"} {
		dir := filepath.Join("/sys/class/power_supply", d)
		uv, err := strconv.Atoi(readTrim(filepath.Join(dir, "voltage_now")))
		if err == nil && uv > 4_400_000 && readTrim(filepath.Join(dir, "online")) == "0" {
			return true
		}
	}
	return false
}

// rebootIfStalled, called on the way to sleep (the sleep screen is up):
// reboot a device whose power driver has stalled. Returns only if it has not.
func rebootIfStalled(flush func()) {
	stalled, d := driverStalled()
	if !stalled {
		return
	}
	last, _ := strconv.ParseInt(readTrim(stallStamp), 10, 64)
	if last > 0 && wallNow().Sub(time.Unix(last, 0)) < stallRebootEvery {
		log.Printf("power: driver readings frozen %s, but rebooted for that %s ago — not again yet",
			d.Round(time.Minute), wallNow().Sub(time.Unix(last, 0)).Round(time.Minute))
		return
	}
	why := "readings frozen " + d.Round(time.Minute).String()
	if cableUndetected() {
		why += ", charger input powered but not online"
	}
	log.Printf("power: driver stalled (%s) — rebooting", why)
	battery.Event("stall-reboot", why)
	os.WriteFile(stallStamp, []byte(strconv.FormatInt(wallNow().Unix(), 10)), 0o644)
	SetFrontlight(0)
	flush()
	exec.Command("/bin/sh", "-c", "sync; reboot").Run()
	time.Sleep(30 * time.Second) // init is taking us down
	os.Exit(0)
}
