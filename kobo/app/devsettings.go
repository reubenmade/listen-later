package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	// The keyboard at half width, for swiping with one thumb, and the side
	// of the screen it sits on.
	KeysSmall bool `json:"keys_small"`
	KeysLeft  bool `json:"keys_left"`
	// ListSort orders the document list: "" (reading first, then newest),
	// "old", "short", "long".
	ListSort string `json:"list_sort"`
	// ClaudeAskOff: refuse the builder's requests for context (DEV-14)
	// instead of answering them. Off by default: answering is the point.
	ClaudeAskOff bool `json:"claude_ask_off"`
}

var (
	Dev     = DeviceSettings{WakeAt: "06:10"}
	devPath string
)

func LoadDeviceSettings(dataDir string) {
	devPath = filepath.Join(dataDir, "device.json")
	if data, err := os.ReadFile(devPath); err == nil {
		json.Unmarshal(data, &Dev)
	}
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

// nextWake is the next moment the device should wake itself after now (zero
// when that is switched off).
func nextWake(now time.Time) time.Time {
	t, err := time.Parse("15:04", Dev.WakeAt)
	if err != nil {
		return time.Time{}
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}
