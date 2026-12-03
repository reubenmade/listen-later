//go:build linux && !sim

package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

func readSysfsInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return v, true
}

// BatteryStatus returns capacity percent (-1 if unknown) and charging state.
func BatteryStatus() (int, bool) {
	caps, _ := filepath.Glob("/sys/class/power_supply/*/capacity")
	for _, p := range caps {
		if v, ok := readSysfsInt(p); ok {
			charging := false
			if s, err := os.ReadFile(filepath.Join(filepath.Dir(p), "status")); err == nil {
				charging = strings.Contains(string(s), "Charging")
			}
			return v, charging
		}
	}
	return -1, false
}

// SetFrontlight writes a brightness percentage to the backlight device.
func SetFrontlight(pct int) {
	brs, _ := filepath.Glob("/sys/class/backlight/*/brightness")
	for _, p := range brs {
		if max, ok := readSysfsInt(filepath.Join(filepath.Dir(p), "max_brightness")); ok && max > 0 {
			v := pct * max / 100
			if err := os.WriteFile(p, []byte(strconv.Itoa(v)), 0644); err != nil {
				log.Printf("frontlight: write %s: %v", p, err)
			}
			return
		}
	}
}

// usbOnline reports whether any USB/AC supply is online.
func usbOnline() bool {
	paths, _ := filepath.Glob("/sys/class/power_supply/*/online")
	for _, p := range paths {
		if v, ok := readSysfsInt(p); ok && v == 1 {
			return true
		}
	}
	return false
}

// FrontlightPercent returns the frontlight level if a backlight device exists.
func FrontlightPercent() (int, bool) {
	brs, _ := filepath.Glob("/sys/class/backlight/*/actual_brightness")
	for _, p := range brs {
		if v, ok := readSysfsInt(p); ok {
			if max, ok := readSysfsInt(filepath.Join(filepath.Dir(p), "max_brightness")); ok && max > 0 {
				return v * 100 / max, true
			}
		}
	}
	return 0, false
}

// ---------------------------------------------------------- control center

const (
	wlan       = "wlan0"
	warmthNode = "/sys/class/backlight/lm3630a_led/color"
	wifiScript = "/usr/local/reubenos/wifi.sh"
)

// WifiUp is the cheap check the status bar uses every repaint.
func WifiUp() bool {
	b, err := os.ReadFile("/sys/class/net/" + wlan + "/operstate")
	return err == nil && strings.TrimSpace(string(b)) == "up"
}

// WifiPowered: the chip has power, joined to a network or not.
func WifiPowered() bool { return kit.WifiPowered() }

// WarmthPercent: the Libra Colour's ComfortLight is the `color` node, 0..10,
// INVERTED — 0 is warmest, 10 is coolest (KOReader: nl_inverted).
func WarmthPercent() (int, bool) {
	v, ok := readSysfsInt(warmthNode)
	if !ok {
		return 0, false
	}
	mx, ok := readSysfsInt(filepath.Join(filepath.Dir(warmthNode), "max_color"))
	if !ok || mx <= 0 {
		mx = 10
	}
	return (mx - v) * 100 / mx, true
}

func SetWarmth(pct int) {
	mx, ok := readSysfsInt(filepath.Join(filepath.Dir(warmthNode), "max_color"))
	if !ok || mx <= 0 {
		mx = 10
	}
	v := mx - (pct*mx+50)/100
	if err := os.WriteFile(warmthNode, []byte(strconv.Itoa(v)), 0644); err != nil {
		log.Printf("warmth: %v", err)
	}
}

// bootLight puts the frontlight at 50% brightness and 50% warmth the first
// time the app starts after the Kobo boots. The marker lives in /tmp, which
// is RAM and empties on every reboot, so a restart of the app alone (an
// update, a crash, a visit to the Kobo home screen) keeps whatever light the
// reader had set.
func bootLight() {
	const mark = "/tmp/reubenos/boot-light"
	if _, err := os.Stat(mark); err == nil {
		return
	}
	SetFrontlight(50)
	SetWarmth(50)
	log.Printf("boot: frontlight 50%%, warmth 50%%")
	_ = os.MkdirAll(filepath.Dir(mark), 0o755)
	_ = os.WriteFile(mark, nil, 0o644)
}

// shOutTimeout runs a shell command but gives up, killing it and everything
// it started, after d. The bool is false on a timeout.
func shOutTimeout(cmd string, d time.Duration) (string, bool) {
	c := exec.Command("/bin/sh", "-c", cmd)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		return err.Error(), true
	}
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	select {
	case <-done:
		return buf.String(), true
	case <-time.After(d):
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		return buf.String(), false
	}
}

func shOut(cmd string) string {
	out, _ := exec.Command("/bin/sh", "-c", cmd).CombinedOutput()
	return string(out)
}

// SetWifi blocks for seconds; call it off the UI thread. Up goes through the
// OS script (handles cold / powered-down / already-up); down mirrors what the
// kit does before suspend.
func SetWifi(on bool) {
	if on {
		// Bringing the radio up has hung before (the chip not answering): it
		// must not leave the control stuck on "working" for good.
		log.Printf("wifi: bringing up…")
		if _, err := os.Stat("/dev/wmtWifi"); err == nil {
			wifiWarmUp() // the usual case: the chip is only powered down
			return
		}
		out, ok := shOutTimeout("/bin/sh "+wifiScript+" 2>&1 | tail -n 2", 75*time.Second)
		if !ok {
			log.Printf("wifi: up TIMED OUT after 75s — gave up (%s)", strings.TrimSpace(out))
			return
		}
		log.Printf("wifi: up (control center): %s", strings.TrimSpace(out))
		return
	}
	log.Printf("wifi: down (control center)")
	shOut("ifconfig " + wlan + " down; [ -e /dev/wmtWifi ] && echo 0 > /dev/wmtWifi")
}

// wifiWarmUp raises a radio whose driver is loaded but whose chip was
// powered down (after a sync, or for sleep). The supplicant and dhcpcd are
// usually still running from before, and that is the trap: after the chip
// has lost power — a deep sleep does it — they can sit on stale state and
// never look for a network again. So: ask the running supplicant to
// reconnect; if that has not joined anything in a few seconds, power-cycle
// the chip and start both daemons afresh. Each step is logged with how long
// it took.
func wifiWarmUp() {
	t0 := time.Now()
	waitUp := func(d time.Duration) bool {
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
			if WifiUp() {
				return true
			}
		}
		return WifiUp()
	}
	power := func() {
		shOutTimeout("echo 1 > /dev/wmtWifi", 15*time.Second)
		for i := 0; i < 20; i++ {
			if _, err := os.Stat("/sys/class/net/" + wlan); err == nil {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		time.Sleep(time.Second)
		shOut("mkdir -p /tmp/reubenos && touch /tmp/reubenos/wifi-ours; ifconfig " + wlan + " up")
	}
	start := func() {
		shOutTimeout("pkill -0 wpa_supplicant 2>/dev/null || wpa_supplicant -D nl80211,wext -s -i "+wlan+
			" -c /etc/wpa_supplicant/wpa_supplicant.conf -C /var/run/wpa_supplicant -B", 15*time.Second)
		ensureDHCP()
	}
	done := func(how string) {
		log.Printf("wifi: up (%s) after %s", how, time.Since(t0).Round(100*time.Millisecond))
		go shOutTimeout("ntpd -n -q -p pool.ntp.org >/dev/null 2>&1 && hwclock -w -u", 25*time.Second) // nobody else sets the clock
	}

	// The supervisor starts its own bring-up when a session begins; two of
	// them at once fight over the chip and the daemons. Let it finish.
	if out := shOut("p=$(cat /tmp/reubenos/wifi.pid 2>/dev/null); t=0; while [ -n \"$p\" ] && kill -0 $p 2>/dev/null && [ $t -lt 50 ]; do sleep 1; t=$((t+1)); done; echo $t"); strings.TrimSpace(out) != "0" {
		log.Printf("wifi: waited %ss for the session's own bring-up", strings.TrimSpace(out))
		if WifiUp() {
			done("session bring-up")
			return
		}
	}
	shOut("killall udhcpc 2>/dev/null") // a fallback client left behind by an earlier bring-up
	power()
	start()
	wpa("enable_network", "all")
	wpa("reconnect")
	wpa("scan")
	// Wait for a join, but not when the scan already says none of the saved
	// networks is here (a new place): the restart below cannot change that,
	// and the Wi-Fi panel waits on this before it lists what is in range.
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		if WifiUp() {
			done("reconnect")
			return
		}
		if time.Since(t0) > 4*time.Second && noSavedInRange() {
			log.Printf("wifi: radio on after %s; no saved network in range", time.Since(t0).Round(100*time.Millisecond))
			return
		}
	}
	if WifiUp() {
		done("reconnect")
		return
	}
	log.Printf("wifi: not joined after %s (supplicant state %q) — restarting the radio and its daemons",
		time.Since(t0).Round(100*time.Millisecond), wpaStatus()["wpa_state"])
	shOut("killall wpa_supplicant dhcpcd udhcpc 2>/dev/null; sleep 1; ifconfig " + wlan + " down; echo 0 > /dev/wmtWifi; sleep 2")
	power()
	start()
	if waitUp(25 * time.Second) {
		done("restart")
		return
	}
	log.Printf("wifi: still not joined after %s (supplicant state %q): no known network in range?",
		time.Since(t0).Round(100*time.Millisecond), wpaStatus()["wpa_state"])
}

// ensureDHCP starts a DHCP client if none is running. dhcpcd goes to the
// background at once (-b): run in the foreground it blocks until it has a
// lease, and with no known network in range a timeout killed it, leaving
// nothing to ask for an address when a network was joined later.
func ensureDHCP() {
	shOutTimeout("pkill -0 dhcpcd 2>/dev/null || dhcpcd -b "+wlan+" || udhcpc -S -i "+wlan+" -t15 -T10 -A3 -b -q", 10*time.Second)
}

// noSavedInRange: the last scan found networks, and none of them is saved.
func noSavedInRange() bool {
	nets, err := wpaWifi{}.Networks(false)
	if err != nil {
		return false
	}
	seen := false
	for _, n := range nets {
		if n.Signal < 0 { // in the scan (saved-only entries carry no signal)
			if n.Saved {
				return false
			}
			seen = true
		}
	}
	return seen
}

func SystemReboot() {
	log.Printf("control: reboot")
	shOut("sync; reboot")
}

func SystemPowerOff() {
	log.Printf("control: power off")
	shOut("sync; poweroff")
}

// ReadSysInfo gathers the control center's detail. ~50ms (one wpa_cli exec).
func ReadSysInfo() SysInfo {
	in := SysInfo{WifiOn: WifiUp(), Build: kit.Build}
	in.BattPct, in.Charging = BatteryStatus()
	if m, _ := filepath.Glob("/sys/class/power_supply/*/charge_now"); len(m) > 0 {
		d := filepath.Dir(m[0])
		if v, ok := readSysfsInt(m[0]); ok {
			in.ChargeMAh = v / 1000
		}
		if v, ok := readSysfsInt(filepath.Join(d, "current_now")); ok {
			in.CurrentMA = v / 1000
			// this gauge reports magnitude-ish values; make the sign mean
			// "into the battery" so the UI can say +/-.
			if in.Charging && in.CurrentMA < 0 {
				in.CurrentMA = -in.CurrentMA
			}
			if !in.Charging && in.CurrentMA > 0 {
				in.CurrentMA = -in.CurrentMA
			}
		}
		if v, ok := readSysfsInt(filepath.Join(d, "temp")); ok {
			in.TempC = float64(v) / 10
		}
	}
	if in.WifiOn {
		for _, line := range strings.Split(shOut("wpa_cli -p /var/run/wpa_supplicant -i "+wlan+" status; wpa_cli -p /var/run/wpa_supplicant -i "+wlan+" signal_poll"), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch k {
			case "ssid":
				in.SSID = v
			case "ip_address":
				in.IP = v
			case "RSSI":
				in.RSSI, _ = strconv.Atoi(v)
			}
		}
	}
	var st syscall.Statfs_t
	if syscall.Statfs("/mnt/onboard", &st) == nil {
		in.FreeGB = float64(st.Bavail) * float64(st.Bsize) / 1e9
	}
	pen := kit.PenStatus()
	in.PenSeen, in.PenBattKey, in.PenBattAt = pen.LastSeen, pen.BattKey, pen.BattAt
	in.PenRaw = penRaw(pen)
	in.BTRunning = strings.TrimSpace(shOut("pidof btservice")) != ""
	return in
}

// penRaw is the pen's undecoded signals in a few characters: key 236 by
// value, and the axes 41 and 42 if they have been seen.
func penRaw(p kit.PenState) string {
	var parts []string
	if p.Key236[0]+p.Key236[1] > 0 {
		parts = append(parts, fmt.Sprintf("k236 %d/%d", p.Key236[1], p.Key236[0]))
	}
	for i, set := range p.AuxSet {
		if set {
			parts = append(parts, fmt.Sprintf("a%d=%d", 41+i, p.Aux[i]))
		}
	}
	return strings.Join(parts, " ")
}
