package kit

import (
	"image"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// Empty battery: power off cleanly before the battery does it for us.
//
// Nickel shuts the Kobo down itself when the battery runs low. A takeover app
// that only ever sleeps never does, so a Kobo left asleep in a bag runs the
// cell flat: the PMIC browns out mid-sleep, then the device tries to boot on a
// battery too weak to finish, again and again. The Libra Colour came back from
// two such episodes (December 2026, once after a forced power-off) factory
// reset: the 4.39 recovery image re-flashed over the 4.46 rootfs and the
// onboard partition formatted. Whether the bootloader took a failing boot
// chain for a broken rootfs or a squeezed page button made the reset combo
// (page button held while powering on) on a dying battery, both start with
// a flat battery and no clean shutdown. So: shut down while there is still
// charge to spare, the way Nickel would, and check often enough while asleep
// to catch it.

const (
	// Below either of these, off the charger, the app powers the Kobo off.
	emptyPct = 3
	emptyUV  = 3_500_000 // the gauge's percentage has been wrong before; the voltage isn't
	// How long a sleep may run without a battery check: a night's worth when
	// there is plenty, an hour once it is low (sleep draws ~0.5-1 %/h).
	battCheckFull = 6 * time.Hour
	battCheckLow  = time.Hour
	lowPct        = 15
)

func battRead(name string) (int, bool) {
	node := battNode()
	if node == "" {
		return 0, false
	}
	v, err := strconv.Atoi(readTrim(filepath.Join(node, name)))
	return v, err == nil
}

// batteryEmpty: off the charger, and too low to keep going. Two readings a
// few seconds apart must agree, and a low percentage counts only if the
// voltage (when the gauge gives one) agrees too: a gauge that reads 0 for a
// moment after boot must never turn the Kobo off at every start.
func batteryEmpty() (bool, string) {
	once := func() (bool, string) {
		if isCharging() {
			return false, ""
		}
		uv, vok := battRead("voltage_now")
		vok = vok && uv > 1_000_000
		if vok && uv < emptyUV {
			return true, strconv.Itoa(uv/1000) + " mV"
		}
		if p, ok := battRead("capacity"); ok && p <= emptyPct && (!vok || uv < emptyUV+150_000) {
			return true, strconv.Itoa(p) + "%"
		}
		return false, ""
	}
	if e, _ := once(); !e {
		return false, ""
	}
	time.Sleep(3 * time.Second)
	return once()
}

// battCheckIn: the longest a sleep may last before the next battery check.
func battCheckIn() time.Duration {
	if p, ok := battRead("capacity"); ok && p <= lowPct {
		return battCheckLow
	}
	return battCheckFull
}

// powerOffEmpty paints the "charge me" screen and powers the device off.
// The screen keeps the image with no power, like the sleep screen.
func powerOffEmpty(fb *FB, why string, flush func()) {
	log.Printf("battery: empty (%s) — powering off", why)
	battery.Event("poweroff", "battery empty "+why)
	c := fb.Canvas()
	b := c.Bounds()
	FillRect(c, b, 255)
	h1, body := NewFace(64, true), NewFace(40, false)
	mid := b.Min.Y + b.Dy()/2
	DrawCentered(c, h1, "Battery empty", b.Min.X, b.Dx(), mid-40, 0)
	DrawCentered(c, body, "Charge the Kobo, then press the power button.", b.Min.X, b.Dx(), mid+50, 0)
	r := image.Rect(b.Min.X+b.Dx()/2-60, mid-260, b.Min.X+b.Dx()/2+60, mid-160) // a flat cell
	for i := 0; i < 6; i++ {
		FillRect(c, image.Rect(r.Min.X+i, r.Min.Y+i, r.Max.X-i, r.Min.Y+i+1), 0)
		FillRect(c, image.Rect(r.Min.X+i, r.Max.Y-i-1, r.Max.X-i, r.Max.Y-i), 0)
		FillRect(c, image.Rect(r.Min.X+i, r.Min.Y+i, r.Min.X+i+1, r.Max.Y-i), 0)
		FillRect(c, image.Rect(r.Max.X-i-1, r.Min.Y+i, r.Max.X-i, r.Max.Y-i), 0)
	}
	FillRect(c, image.Rect(r.Max.X, r.Min.Y+30, r.Max.X+14, r.Max.Y-30), 0)
	fb.Refresh(b, RefreshFull)
	time.Sleep(1500 * time.Millisecond) // the flash must finish before the power goes
	SetFrontlight(0)
	flush()
	exec.Command("/bin/sh", "-c", "sync; poweroff").Run()
	time.Sleep(30 * time.Second) // init is taking us down
	os.Exit(0)
}
