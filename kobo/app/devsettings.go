package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Settings that belong to this device and are not shared with the other
// readers: when it wakes itself to sync, how the keyboard is laid out, how
// the document list is ordered.
type DeviceSettings struct {
	// WakeAt is the time of day ("06:10", the device's clock) at which the
	// sleeping device wakes, syncs and goes back to sleep, so the morning's
	// brief is there when the cover opens. "" = never.
	WakeAt string `json:"wake_at"`
	// NightAt is a second such wake, late at night ("01:00" = 1am), so what
	// was written in an evening's reading reaches the server (and the
	// agents that read it overnight) without waiting for the morning. "" = off.
	NightAt string `json:"night_at"`
	// The keyboard at half width, for swiping with one thumb, and the side
	// of the screen it sits on.
	KeysSmall bool `json:"keys_small"`
	KeysLeft  bool `json:"keys_left"`
	// ListSort orders the document list: "" (newest first),
	// "old", "short", "long".
	ListSort string `json:"list_sort"`
	// ClaudeAskOff: refuse the builder's requests for context (DEV-14)
	// instead of answering them. Off by default: answering is the point.
	ClaudeAskOff bool `json:"claude_ask_off"`
	// DeepAfter: how long a sleep lasts before it goes deep ("30" minutes,
	// "off"; "" = deepDefault). Shallow sleep keeps the page buttons and the
	// screen able to wake it and draws ~13 mA; deep sleep only wakes on the
	// power button, the cover and the clock (kit.DeepSleepAfter).
	DeepAfter string `json:"deep_after,omitempty"`
	// DeepOffWhy: deep sleep was turned off by the device itself, and why
	// (the radio came back deaf after one). Cleared by choosing it again.
	DeepOffWhy string `json:"deep_off_why,omitempty"`
	// WebRecent: the web addresses typed last (the "Web" door, LINK-02),
	// newest first, so a site is not typed twice.
	WebRecent []string `json:"web_recent,omitempty"`
}

var (
	Dev     = DeviceSettings{WakeAt: "06:10", NightAt: nightDefault}
	devPath string
)

func LoadDeviceSettings(dataDir string) {
	devPath = filepath.Join(dataDir, "device.json")
	if data, err := os.ReadFile(devPath); err == nil {
		json.Unmarshal(data, &Dev)
	}
	applyDeepSleep()
}

func saveDeviceSettings() {
	if devPath == "" {
		return
	}
	if data, err := json.MarshalIndent(Dev, "", "  "); err == nil {
		writeFileAtomic(devPath, data)
	}
}

// wakeTimes are the choices offered in the control center ("" = off). Any
// other "HH:MM" written into device.json works as well.
var wakeTimes = []string{"", "05:00", "05:30", "06:00", "06:10", "06:30", "07:00", "07:30", "08:00"}

// nightDefault is the night sync's time, and the one "on" turns it back to.
const nightDefault = "01:00"

// deepDefault: minutes asleep before a sleep goes deep. A tap on a page
// button wakes it until then; the power button and the cover always do.
const deepDefault = "30"

// deepChoices are offered in the control centre's sleep sheet.
var deepChoices = []string{"10", "30", "120", "off"}

// deepAfter is how long a sleep stays shallow; 0 = never deep.
func deepAfter() time.Duration {
	v := Dev.DeepAfter
	if v == "" {
		v = deepDefault
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Minute
}

// applyDeepSleep hands the setting to the sleep code (setDeepSleepAfter:
// the kit on the device, nothing in the simulator).
func applyDeepSleep() { setDeepSleepAfter(deepAfter()) }

// deepLabel names a choice for the control centre.
func deepLabel(v string) string {
	switch v {
	case "off":
		return "never"
	case "120":
		return "after 2 h"
	}
	return "after " + v + " min"
}

// nextWake is the next moment the device should wake itself after now: the
// sooner of the night sync and the morning sync (zero when both are off).
func nextWake(now time.Time) time.Time {
	var next time.Time
	for _, hm := range []string{Dev.NightAt, Dev.WakeAt} {
		if at := nextAt(now, hm); !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next
}

// nextAt is the next time after now that the clock reads hm ("HH:MM"); zero
// for "" or anything else that is not a time.
func nextAt(now time.Time, hm string) time.Time {
	t, err := time.Parse("15:04", hm)
	if err != nil {
		return time.Time{}
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}
