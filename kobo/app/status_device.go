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
	"sync/atomic"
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
				charging = kit.OnPower(strings.TrimSpace(string(s))) // on the charger, as the kit counts it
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

// chargePaused: on the charger but not taking charge ("full", "not
// charging"), or "" when some supply says Charging.
func chargePaused() string {
	paused := ""
	sts, _ := filepath.Glob("/sys/class/power_supply/*/status")
	for _, p := range sts {
		b, _ := os.ReadFile(p)
		switch strings.TrimSpace(string(b)) {
		case "Charging":
			return ""
		case "Not charging":
			paused = "not charging"
		case "Full":
			if paused == "" {
				paused = "full"
			}
		}
	}
	return paused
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

// NetReady: joined is not yet usable. "up" in operstate comes the moment the
// radio associates; the address, the default route and the name server come
// from dhcpcd a few seconds later, and until /etc/resolv.conf names a server
// Go looks names up on [::1]:53 and fails ("cannot assign requested
// address"). Go also keeps a resolv.conf it has read for 5 s, so the first
// lookup has to wait for the file, not retry straight after. Every sync woken
// by the clock from 6 to 8 Dec 2026 failed exactly this way, ~3 s after "up".
func NetReady() bool {
	if !WifiUp() {
		return false
	}
	route, _ := os.ReadFile("/proc/net/route") // Iface Destination Gateway ...
	hasRoute := false
	for _, l := range strings.Split(string(route), "\n") {
		if f := strings.Fields(l); len(f) > 2 && f[0] == wlan && f[1] == "00000000" {
			hasRoute = true
			break
		}
	}
	if !hasRoute {
		return false
	}
	conf, _ := os.ReadFile("/etc/resolv.conf")
	for _, l := range strings.Split(string(conf), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "nameserver" {
			return true
		}
	}
	return false
}

// waitNetReady waits, bounded, for a joined radio to be usable (NetReady).
// After a few seconds without a lease it asks dhcpcd to ask again. It returns
// at once when the radio is not even joined: nothing here can fix that.
func waitNetReady(d time.Duration) bool {
	t0 := time.Now()
	nudged := false
	for {
		if NetReady() {
			if w := time.Since(t0); w > 200*time.Millisecond {
				log.Printf("wifi: network ready %s after joining", w.Round(100*time.Millisecond))
			}
			return true
		}
		if !WifiUp() || time.Since(t0) > d {
			log.Printf("wifi: network not ready after %s (joined: %v)", time.Since(t0).Round(100*time.Millisecond), WifiUp())
			return false
		}
		if !nudged && time.Since(t0) > 5*time.Second {
			nudged = true
			log.Printf("wifi: no lease after 5s — asking dhcpcd again")
			shOutTimeout("pidof dhcpcd >/dev/null && dhcpcd -n "+wlan, 5*time.Second)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func setDeepSleepAfter(d time.Duration) { kit.DeepSleepAfter.Store(int64(d / time.Second)) }

// wifiGoodAt: when the radio last joined a network (unix seconds). A deaf
// radio with a deep sleep since then (kit.LastDeepWake) is what deep sleep
// did to it on 2 Dec 2026, before the chip core was powered down with the
// radio: deepSleepBroke tells the policy to stop going deep.
var (
	wifiGoodAt     atomic.Int64
	deepSleepBroke atomic.Bool
)

func deafAfterDeepSleep() {
	if d := kit.LastDeepWake.Load(); d > 0 && d >= wifiGoodAt.Load() {
		log.Printf("wifi: deaf, and a deep sleep came since it last joined — deep sleep goes off")
		deepSleepBroke.Store(true)
	}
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
	if _, ok := shOutTimeout(radioOff, 20*time.Second); !ok {
		log.Printf("wifi: down TIMED OUT after 20s: the chip did not answer")
		wifiStuckReport()
	}
}

// wifiStuckReport logs what is known when a radio call hangs: every process
// stuck in the kernel (state D) and where, the radio's own processes, and the
// kernel's last words about the chip. Every read has a timeout: a wedged
// driver can make even these block.
func wifiStuckReport() {
	out, _ := shOutTimeout(`for d in /proc/[0-9]*; do s=$(cut -d' ' -f3 $d/stat 2>/dev/null); [ "$s" = D ] && echo "D ${d#/proc/} $(cat $d/comm 2>/dev/null) wchan=$(cat $d/wchan 2>/dev/null)"; done`, 5*time.Second)
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" {
			log.Printf("wifi: stuck: %s", l)
		}
	}
	ps, _ := shOutTimeout("ps 2>/dev/null | grep -E 'wifi|wpa|dhcp|wmt|wlan' | grep -v grep", 5*time.Second)
	log.Printf("wifi: processes: %s", strings.Join(strings.Fields(ps), " "))
	km, _ := shOutTimeout("dmesg 2>/dev/null | grep -i -E 'wlan|wmt|wifi|gen4m|sdio|conn' | tail -n 25", 5*time.Second)
	for _, l := range strings.Split(strings.TrimSpace(km), "\n") {
		log.Printf("wifi: kernel: %s", l)
	}
}

// wifiRecover puts the radio back to a clean "off" after a hang, so that the
// next use raises it from scratch: the stuck bring-up's processes go, the
// daemons go, the chip loses power. Bounded throughout; called off the UI
// thread by the watchdog.
func wifiRecover(why string) {
	t0 := time.Now()
	log.Printf("wifi: RECOVERING (%s)", why)
	wifiStuckReport()
	shOutTimeout("pkill -f "+wifiScript+" 2>/dev/null; killall wpa_cli wpa_supplicant dhcpcd udhcpc 2>/dev/null; rm -f /tmp/reubenos/wifi.pid /var/run/wpa_supplicant/"+wlan, 10*time.Second)
	_, ok := shOutTimeout(radioOff+"; sleep 2", 25*time.Second)
	log.Printf("wifi: recovery done after %s (chip power-down answered: %v)", time.Since(t0).Round(100*time.Millisecond), ok)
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
		shOutTimeout("mkdir -p /tmp/reubenos && touch /tmp/reubenos/wifi-ours; ifconfig "+wlan+" up", 10*time.Second)
	}
	start := func() {
		shOutTimeout("pidof wpa_supplicant >/dev/null || wpa_supplicant -D nl80211,wext -s -i "+wlan+
			" -c /etc/wpa_supplicant/wpa_supplicant.conf -C /var/run/wpa_supplicant -B", 15*time.Second)
		ensureDHCP()
	}
	done := func(how string) {
		wifiGoodAt.Store(time.Now().Unix())
		log.Printf("wifi: up (%s) after %s", how, time.Since(t0).Round(100*time.Millisecond))
		go shOutTimeout("ntpd -n -q -p pool.ntp.org >/dev/null 2>&1 && hwclock -w -u", 25*time.Second) // nobody else sets the clock
	}

	// The supervisor starts its own bring-up when a session begins; two of
	// them at once fight over the chip and the daemons. Let it finish.
	if out, _ := shOutTimeout("p=$(cat /tmp/reubenos/wifi.pid 2>/dev/null); t=0; while [ -n \"$p\" ] && kill -0 $p 2>/dev/null && [ $t -lt 50 ]; do sleep 1; t=$((t+1)); done; echo $t", 55*time.Second); strings.TrimSpace(out) != "0" {
		log.Printf("wifi: waited %ss for the session's own bring-up", strings.TrimSpace(out))
		if WifiUp() {
			done("session bring-up")
			return
		}
	}
	shOutTimeout("killall udhcpc 2>/dev/null", 5*time.Second) // a fallback client left behind by an earlier bring-up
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
	shOutTimeout("killall wpa_supplicant dhcpcd dhcpcd-dbus udhcpc 2>/dev/null; sleep 1; "+radioOff+"; sleep 2", 25*time.Second)
	power()
	start()
	if waitUp(25 * time.Second) {
		done("restart")
		return
	}
	if heard, _ := wpa("scan_results"); strings.Count(heard, "\n") > 0 {
		log.Printf("wifi: still not joined after %s (supplicant state %q): no known network in range?",
			time.Since(t0).Round(100*time.Millisecond), wpaStatus()["wpa_state"])
		return
	}
	// Hearing not one network, not even a neighbour's, after the chip core
	// was powered off and on and the daemons started afresh: the last thing
	// left short of a restart is the driver itself.
	deafAfterDeepSleep()
	if !wifiReload("deaf after a full power-cycle") {
		return
	}
	power()
	start()
	if waitUp(25 * time.Second) {
		done("driver reload")
		return
	}
	log.Printf("wifi: still not joined after %s and a driver reload (supplicant state %q)",
		time.Since(t0).Round(100*time.Millisecond), wpaStatus()["wpa_state"])
}

// radioOff powers the radio all the way down. "echo 0 > /dev/wmtWifi" only
// switches the Wi-Fi function off: the chip core (CONSYS) stays powered for
// as long as any WMT function holds it, and the cold start (wifi.sh, after
// Nickel's own sequence) leaves the loopback function on ("7 9 1"). So the
// core was never powered off: not by the policy, not before a sleep, not by
// the "power-cycle" meant to revive a deaf radio, and it went through every
// suspend half-on. Dropping the loopback ("7 9 0") with Wi-Fi off powers the
// core down (CONSYS-HW-PWR-OFF in dmesg); the next "echo 1" powers it up
// from scratch, firmware patch and all, and joins in seconds (2026-12-03).
// Bluetooth, when on, holds the core itself; this leaves it be.
const radioOff = "ifconfig " + wlan + " down; [ -e /dev/wmtWifi ] && echo 0 > /dev/wmtWifi; " +
	"[ -w /proc/driver/wmt_dbg ] && { echo 0xDB9DB9 > /proc/driver/wmt_dbg; echo '7 9 0' > /proc/driver/wmt_dbg; }"

// wlanModule is the Wi-Fi driver proper. Only it is reloaded: unloading the
// WMT core under it (wmt_drv, with wmt_launcher) reset the device outright
// when tried on 2026-12-03.
const wlanModule = "/drivers/mt8113t-ntx/mt66xx/wlan_drv_gen4m.ko"

// wifiReload takes the radio down and reloads its driver, leaving the chip
// off with no daemons: the caller powers it and starts them. Six seconds on a
// healthy chip.
func wifiReload(why string) bool {
	t0 := time.Now()
	log.Printf("wifi: reloading the driver (%s)", why)
	// dhcpcd-dbus is Kobo mode's: left alive it outlives the dhcpcd it ran.
	shOutTimeout("killall wpa_supplicant dhcpcd dhcpcd-dbus udhcpc 2>/dev/null; "+radioOff+"; sleep 1", 25*time.Second)
	out, ok := shOutTimeout("rmmod wlan_drv_gen4m && sleep 1 && insmod "+wlanModule+" && echo reloaded", 30*time.Second)
	if !ok || !strings.Contains(out, "reloaded") {
		log.Printf("wifi: driver reload failed after %s (%s)", time.Since(t0).Round(100*time.Millisecond), strings.TrimSpace(out))
		wifiStuckReport()
		return false
	}
	for i := 0; i < 20; i++ {
		if _, err := os.Stat("/dev/wmtWifi"); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	log.Printf("wifi: driver reloaded in %s", time.Since(t0).Round(100*time.Millisecond))
	return true
}

// wifiAdopt runs once at launch. A radio that is up without our mark
// (/tmp/reubenos/wifi-ours) is Nickel's: the app was started from Kobo mode
// and Nickel's chip, driver state and daemons were left running. Every deaf
// radio on record (2026-12-02 15:06, 2026-12-03 19:47) followed the first
// full sleep of such a session. Our own radios went deaf too, later the same
// day (radioOff has the cause), but a radio handed over still comes with
// Kobo mode's daemons: it is powered all the way down and raised our way.
func wifiAdopt() {
	if _, err := os.Stat("/tmp/reubenos/wifi-ours"); err == nil || !WifiPowered() {
		return
	}
	gen, ok := wifiBegin()
	if !ok {
		return
	}
	defer wifiEnd(gen)
	log.Printf("wifi: the radio is Kobo mode's — taking it over")
	shOutTimeout("killall wpa_supplicant dhcpcd dhcpcd-dbus udhcpc 2>/dev/null; "+radioOff+"; sleep 2", 30*time.Second)
	wifiWarmUp()
}

// ensureDHCP starts a DHCP client if none is running. pidof, not pkill -0:
// pkill matches by pattern, so Kobo mode's leftover dhcpcd-dbus passed for a
// running dhcpcd and none was started; the radio joined and got no address
// (no DNS: "lookup … on [::1]:53", 2026-12-03 18:46 and 20:55). dhcpcd goes to the
// background at once (-b): run in the foreground it blocks until it has a
// lease, and with no known network in range a timeout killed it, leaving
// nothing to ask for an address when a network was joined later.
func ensureDHCP() {
	shOutTimeout("pidof dhcpcd >/dev/null || dhcpcd -b "+wlan+" || udhcpc -S -i "+wlan+" -t15 -T10 -A3 -b -q", 10*time.Second)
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

// wpaQuick: the control centre opens on the UI thread, and a supplicant
// stuck on a hung driver must not freeze the screen with it.
func wpaQuick(cmd string) string {
	out, ok := shOutTimeout(cmd, 3*time.Second)
	if !ok {
		log.Printf("wifi: wpa_cli did not answer in 3s")
	}
	return out
}

// ReadSysInfo gathers the control center's detail. ~50ms (one wpa_cli exec).
func ReadSysInfo() SysInfo {
	in := SysInfo{WifiOn: WifiUp(), Build: kit.Build}
	in.BattPct, in.Charging = BatteryStatus()
	if in.Charging {
		in.Paused = chargePaused()
	}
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
		for _, line := range strings.Split(wpaQuick("wpa_cli -p /var/run/wpa_supplicant -i "+wlan+" status; wpa_cli -p /var/run/wpa_supplicant -i "+wlan+" signal_poll"), "\n") {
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
