package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// Wi-Fi policy. The radio is the biggest avoidable battery cost on this
// device, so by default it is only up for a sync (launch, wake, "Sync now")
// and dropped again shortly after. Development needs it up all the time (ssh),
// so the control center has a "keep on" toggle — time-limited, and shown with
// a warning for as long as it is on, because it is exactly the kind of setting
// that gets forgotten. With the radio down the USB cable still carries ssh.

const (
	wifiKeepFor   = 4 * time.Hour    // how long one tap of the toggle lasts
	wifiGrace     = 90 * time.Second // radio stays up this long after its last use
	autoSyncEvery = 30 * time.Minute // wakes closer together than this don't sync
)

var (
	wifiKeepUntil time.Time
	wifiKeepPath  string
	wifiLastUse   = time.Now() // boot counts as a use: the launch sync needs it
	wifiBusy      atomic.Bool  // an up/down is in flight
	wifiBusySince atomic.Int64 // when it began (unix seconds)
	wifiBusyGen   atomic.Uint64
)

// wifiWedgedAfter: an up or down still running after this long is not slow,
// it is stuck. Every step of a bring-up has its own timeout and the whole of
// one ends well inside this; what outlives it is a call the chip never
// answered.
const wifiWedgedAfter = 150 * time.Second

// wifiBegin claims the radio for an up or down. The token it returns is
// what wifiEnd needs: a bring-up the watchdog gave up on may finish (or never
// finish) long after, and must not release a newer one.
func wifiBegin() (uint64, bool) {
	if !wifiBusy.CompareAndSwap(false, true) {
		return 0, false
	}
	wifiBusySince.Store(time.Now().Unix())
	return wifiBusyGen.Add(1), true
}

func wifiEnd(gen uint64) {
	if wifiBusyGen.Load() == gen {
		wifiBusy.Store(false)
	}
}

// wifiRaise brings the radio up for a use that needs it now (a sync, a
// lookup), blocking. Nothing happens if it is up or already being raised.
// It returns once the network is usable (an address, a route, a name
// server: NetReady), not merely joined, or after a bounded wait.
func wifiRaise() {
	defer waitNetReady(netReadyWait)
	if WifiUp() {
		return
	}
	if gen, ok := wifiBegin(); ok {
		SetWifi(true)
		wifiEnd(gen)
		return
	}
	// Someone else is raising it (the launch takeover, the panel): wait for
	// that instead of failing at once with no network.
	for t0 := time.Now(); wifiBusy.Load() && time.Since(t0) < 90*time.Second; {
		time.Sleep(500 * time.Millisecond)
	}
}

// netReadyWait bounds the wait for a lease after the radio joins. A lease
// usually takes 1-3 s; the woken-by-the-clock syncs that failed were trying
// about 3 s after joining.
const netReadyWait = 15 * time.Second

func LoadWifiPolicy(dataDir string) {
	wifiKeepPath = filepath.Join(dataDir, "wifi-keep.json")
	var f struct {
		Until int64 `json:"until"`
	}
	if data, err := os.ReadFile(wifiKeepPath); err == nil && json.Unmarshal(data, &f) == nil {
		wifiKeepUntil = time.Unix(f.Until, 0)
	}
}

// WifiKept: the user asked for the radio to stay on, and that hasn't expired.
func WifiKept() bool { return time.Now().Before(wifiKeepUntil) }

func setWifiKeep(on bool) {
	wifiKeepUntil = time.Time{}
	if on {
		wifiKeepUntil = time.Now().Add(wifiKeepFor)
	}
	if wifiKeepPath != "" {
		data, _ := json.Marshal(map[string]int64{"until": wifiKeepUntil.Unix()})
		writeFileAtomic(wifiKeepPath, data)
	}
}

// wifiTouch marks the radio as in use (a sync just ran, the user just toggled it).
func wifiTouch() { wifiLastUse = time.Now() }

// wifiSet flips the radio off the UI thread; then() runs on the UI thread.
func wifiSet(a *App, on bool, then func()) {
	gen, ok := wifiBegin()
	if !ok {
		return
	}
	go func() {
		SetWifi(on)
		wifiEnd(gen)
		a.Async <- func() {
			wifiTouch()
			if then != nil {
				then()
			}
		}
	}()
}

// wifiPolicyTick is called every few seconds by the device loop: drop the
// radio once nothing needs it.
func wifiPolicyTick(a *App) {
	wifiWatchdog()
	if deepSleepBroke.CompareAndSwap(true, false) && deepAfter() > 0 {
		Dev.DeepAfter, Dev.DeepOffWhy = "off", "Wi-Fi came back deaf after a deep sleep ("+wallNow().Format("2 Jan 15:04")+")"
		saveDeviceSettings()
		applyDeepSleep()
	}
	// "On" here is the chip having power, not being joined: a radio raised
	// where no known network is must be dropped too, or it stays on for good
	// (and sleep over a powered radio breaks it: kit.WifiPowered).
	if WifiKept() || a.syncing || wifiBusy.Load() || wifiPanelOpen || !WifiPowered() {
		return
	}
	if time.Since(wifiLastUse) < wifiGrace {
		return
	}
	wifiSet(a, false, func() {
		if a.modal == nil && a.top() != nil && !a.immersive() { // the status bar icon changed
			DrawStatusBar(a)
			a.D.Refresh(statusBarRect(a), RefreshAuto)
		}
	})
}

// wifiWatchdog frees a radio whose up or down has hung. Without it one call
// the chip never answers holds wifiBusy for good: every later sync, the Wi-Fi
// panel ("Turning Wi-Fi on…") and the control centre ("working…") wait on it
// until the device is restarted. It logs what is stuck, lets go of the claim
// and starts a recovery (wifiRecover) that has timeouts of its own.
func wifiWatchdog() {
	if !wifiBusy.Load() {
		return
	}
	since := time.Unix(wifiBusySince.Load(), 0)
	if time.Since(since) < wifiWedgedAfter {
		return
	}
	gen := wifiBusyGen.Load()
	go func() {
		wifiRecover(fmt.Sprintf("an up/down still running after %s", time.Since(since).Round(time.Second)))
		// Let go only now, so nothing else touches the chip mid-recovery;
		// the stuck call, if it ever returns, ends a generation that is gone.
		if wifiBusyGen.CompareAndSwap(gen, gen+1) {
			wifiBusy.Store(false)
		}
	}()
	wifiBusySince.Store(time.Now().Unix()) // the recovery's own clock
}
