package kit

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// Config is the device/calibration/sleep configuration shared by every
// experiment, parsed from a `key = value` config.cfg next to the binary.
// Experiment-specific keys land in Extra (accessed via Str/Int/Bool/Float),
// so one parser serves the whole repo.
type Config struct {
	// Display / input calibration.
	Rot      int  // -1 = auto (portrait); 0..3 forces logical->native rotation
	Swap     bool // swap touch x/y
	SwapSet  bool // swap explicitly set (else auto-detected from aspect)
	MirX     bool
	MirY     bool
	TouchDev string
	// PenTouchMin: minimum digitizer pressure (raw units, 0..4095) that counts
	// as pen contact. Below it the pen is hovering. Only used when a pressure
	// axis exists.
	PenTouchMin int
	// InputDebug logs one line per digitizer frame (first few thousand) — the
	// raw material for decoding hover / eraser / button behaviour.
	InputDebug bool

	// Sleep.
	WakeGPIO bool // arm gpio-keys as a suspend wake source (cover wake) — EXPERIMENTAL
	// StateExtended is written to /sys/power/state-extended (gSleep_Mode_Suspend):
	// "0" (default) keeps every wake source armed; the suspend code then
	// sends the device straight back to sleep when the wake came from the
	// touchscreen or the tilt sensor, so only the power button, the cover,
	// a page button and the clock's alarm really wake it. "1" is the kernel's
	// deep suspend (cover, power, alarm only) — but after it the Wi-Fi chip
	// cannot find a network again until a reboot (seen 2026-12-02), so it is
	// not used. "skip" leaves the setting alone.
	StateExtended string

	// NoWifiRevive: the handler manages the radio itself; do not bring it
	// back up after a wake just because it was up before the sleep.
	NoWifiRevive bool
	// AutoSleepMin suspends after this many minutes without a touch or key
	// (0 = never). Never while charging: the MTK kernel hangs on suspend then.
	AutoSleepMin int
	// IdleTickMs, when > 0, lets the main loop park on input after 1.5 s of
	// quiet and call Step only this often. 0 keeps the 3 ms spin (handlers
	// that animate on their own with no input need that).
	IdleTickMs int
	// AccelMap: the quarter-turn to use when gravity points along the
	// accelerometer's +x, -x, +y, -y (config: accel_map = 1,3,2,0).
	AccelMap     [4]int
	AutoSleepSet bool // auto_sleep_min was given explicitly
	// LightSleepSec: when > 0 and the handler allows it (LightSleeper), the
	// device suspends after this many seconds without input and wakes on the
	// next touch, pen hover, button or tilt — the page stays on screen, the
	// frontlight stays lit. Config: light_sleep_sec (0 = off).
	LightSleepSec int
	LightSleepSet bool

	// Safety.
	DeadmanMin int // auto-exit after N minutes; 0 disables
	// CornerTaps consecutive taps in a top corner exit the app (default 3).
	// An app with real UI up there (a status bar) raises it and sets
	// CornerLeftOnly, so ordinary taps can never add up to an exit.
	CornerTaps     int
	CornerLeftOnly bool

	// Extra holds every unrecognised key for the experiment to interpret.
	Extra map[string]string
}

// DefaultConfig returns the baseline before config.cfg is applied.
func DefaultConfig() Config {
	return Config{
		Rot:           -1,
		AccelMap:      [4]int{1, 3, 2, 0}, // Libra Colour: upright is gravity along -y
		PenTouchMin:   30,
		StateExtended: "0",
		DeadmanMin:    60,
		CornerTaps:    3,
		Extra:         map[string]string{},
	}
}

// LoadConfig reads config.cfg (missing file is fine — defaults stand).
func LoadConfig(path string) Config {
	cfg := DefaultConfig()
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			cfg.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	return cfg
}

func truthy(v string) bool {
	return v == "1" || v == "true" || v == "on" || v == "yes"
}

// Set applies one key/value, routing unknown keys into Extra.
func (c *Config) Set(k, v string) {
	switch k {
	case "rot":
		if n, err := strconv.Atoi(v); err == nil {
			c.Rot = n
		}
	case "accel_map":
		for i, p := range strings.Split(v, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && i < 4 {
				c.AccelMap[i] = ((n % 4) + 4) % 4
			}
		}
	case "swap":
		if v == "auto" {
			return
		}
		c.Swap = truthy(v)
		c.SwapSet = true
	case "mirx":
		c.MirX = truthy(v)
	case "miry":
		c.MirY = truthy(v)
	case "touchdev":
		c.TouchDev = v
	case "pen_touch_min":
		if n, err := strconv.Atoi(v); err == nil {
			c.PenTouchMin = n
		}
	case "input_debug":
		c.InputDebug = truthy(v)
	case "wake_gpio":
		c.WakeGPIO = truthy(v)
	case "state_extended":
		c.StateExtended = v
	case "auto_sleep_min":
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.AutoSleepMin, c.AutoSleepSet = n, true
		}
	case "light_sleep_sec":
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.LightSleepSec, c.LightSleepSet = n, true
		}
	case "corner_taps":
		if n, err := strconv.Atoi(v); err == nil && n >= 3 {
			c.CornerTaps = n
		}
	case "deadman_min":
		if n, err := strconv.Atoi(v); err == nil {
			c.DeadmanMin = n
		}
	default:
		if c.Extra == nil {
			c.Extra = map[string]string{}
		}
		c.Extra[k] = v
	}
}

// Str returns an Extra value or a default.
func (c Config) Str(key, def string) string {
	if v, ok := c.Extra[key]; ok {
		return v
	}
	return def
}

// Int returns an Extra value parsed as int, or a default.
func (c Config) Int(key string, def int) int {
	if v, ok := c.Extra[key]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// Bool returns an Extra value parsed as bool, or a default.
func (c Config) Bool(key string, def bool) bool {
	if v, ok := c.Extra[key]; ok {
		return truthy(v)
	}
	return def
}

// Float returns an Extra value parsed as float64, or a default.
func (c Config) Float(key string, def float64) float64 {
	if v, ok := c.Extra[key]; ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}
