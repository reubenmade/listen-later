package main

import (
	"encoding/json"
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
)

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
	if !wifiBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		SetWifi(on)
		wifiBusy.Store(false)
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
