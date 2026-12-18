//go:build linux && !sim

package kit

import (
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
)

// The MTK (Libra Colour) suspend ritual. A bare `echo mem > /sys/power/state`
// half-suspends and the device crash-reboots on wake; the sequence below is
// what actually works, learned the hard way (see FIELD-NOTES.md). The App
// runner calls suspendRitual; screen save/restore is handled around it.
//
// beat() keeps the stall watchdog fed (legitimate suspend retries can hold the
// main goroutine for tens of seconds). drain() flushes queued input during
// retries so nothing replays as phantom taps on wake.
//
// It returns how the sleep ended. Wi-Fi and the frontlight are NOT restored
// here: the caller does the light first (it is the quickest sign of life),
// then the repaint, then the radio (which takes seconds).
//
// alarm, when set, arms the real-time clock to wake the device then (the
// morning sync); woke.byAlarm says that is what ended the sleep.
type woke struct {
	reviveWifi bool
	byAlarm    bool
	light      int // frontlight before sleep, percent
	hadLight   bool
	slept      bool // the kernel did suspend
	refused    bool // the kernel never took the suspend (every try EPERM)
}

// pretendSleep is sleep while on charge, where this kernel must not be
// suspended (it hangs). To the person holding it the device is asleep: the
// sleep screen is up (the caller put it there), the light goes out, touches
// and tilts do nothing. Underneath, everything keeps running.
//
// It ends as a real sleep would: the power button, a page button while the
// cover is open, or the cover opening after having been shut. It also ends
// when the alarm falls due (byAlarm, as from the ritual), and when the
// charger is pulled out (unplugged: the caller goes on to suspend for real,
// the sleep screen still showing).
//
// retry > 0 is the same pretence for a kernel that refused the suspend
// (every try EPERM, which happens with the cable in): instead of waking the
// app, which raised the radio only to have the still-shut cover drop it
// again some thirty seconds later, the device holds the sleep screen and
// asks the kernel again after retry. unplugged then means "try for real".
func pretendSleep(beat func(), keys <-chan int, touches <-chan Touch, coverKnown, coverClosed func() bool,
	byCover bool, alarm time.Time, retry time.Duration) (w woke, unplugged bool) {
	w.light, w.hadLight = FrontlightPercent()
	if w.hadLight {
		SetFrontlight(0)
	}
	if retry > 0 {
		log.Printf("suspend: refused — holding the sleep screen, asking again in %s", retry)
	} else {
		log.Printf("suspend: charging — pretending (light off, input ignored)")
	}
	t0 := time.Now()
	wasShut := byCover
	for {
		beat()
		if retry > 0 {
			if time.Since(t0) >= retry {
				return w, true
			}
		} else if !isCharging() {
			log.Printf("suspend: charger removed after %s — sleeping for real", time.Since(t0).Round(time.Second))
			return w, true
		}
		if !alarm.IsZero() && !wallNow().Before(alarm) {
			w.byAlarm = true
			return w, false
		}
		if coverKnown() {
			shut := coverClosed()
			if wasShut && !shut {
				log.Printf("wake: cover opened (pretend sleep, %s)", time.Since(t0).Round(time.Second))
				w.slept = true // to the caller a sleep like any other: the light is put back as it was
				return w, false
			}
			wasShut = wasShut || shut
		}
	pump:
		for {
			select {
			case <-touches: // asleep: a touch is nothing
			case code := <-keys:
				// The press that put it to sleep is still being let go.
				if code <= 0 || code == KeyCoverClosed || time.Since(t0) < time.Second {
					continue
				}
				if code == KeyPower || !coverClosed() {
					log.Printf("wake: key %d (pretend sleep, %s)", code, time.Since(t0).Round(time.Second))
					w.slept = true
					return w, false
				}
			default:
				break pump
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
}

const rtcAlarm = "/sys/class/rtc/rtc0/wakealarm"

// Deep sleep. state-extended 0 keeps every wake source armed (page buttons,
// the screen, the tilt sensor) and so keeps them powered: measured on the
// Libra Colour in December 2026, a whole night asleep that way drew 13-14 mA,
// about 16% of the charge a day. state-extended 1 (what Nickel and KOReader
// use for sleep) puts those subsystems down; only the power button, the
// cover and the clock wake it. So a sleep starts shallow, where a tap on a
// page button still wakes it, and once it has lasted DeepSleepAfter the
// clock wakes it for a moment and it goes down again deep.
var (
	// DeepSleepAfter: seconds asleep before going deep; 0 = never.
	DeepSleepAfter atomic.Int64
	// LastDeepWake: wall-clock unix seconds of the last wake from a deep
	// suspend (0 = none yet), so the radio's bring-up can tell whether it
	// follows one.
	LastDeepWake atomic.Int64
)

func suspendRitual(cfg Config, mode string, beat func(), abort func() bool, alarm time.Time) (w woke) {
	drain := func() { abort() }
	wifiWasUp := wifiIsUp()
	log.Printf("suspend: wifi up=%v charging=%v usbOnline=%v", wifiWasUp, isCharging(), usbOnline())

	// KOReader: any suspend attempt while plugged in HANGS the MTK kernel.
	// Guard on the battery's charging STATUS — a charger node's "online" bit
	// reads 1 permanently on some PMICs and would block sleep forever.
	if isCharging() {
		log.Printf("suspend: charging — NOT suspending (MTK kernel hazard)")
		return w
	}
	w.reviveWifi = wifiWasUp

	w.light, w.hadLight = FrontlightPercent()
	if w.hadLight {
		SetFrontlight(0) // its LED is independently powered; stays lit otherwise
	}
	if wifiWasUp || WifiPowered() {
		// the wmt driver blocks/EPERMs suspend while the radio is joined,
		// and a suspend over a radio that is merely on wrecks it (WifiPowered)
		wifiDown()
		beat()
	}
	if mode != "skip" {
		writeSysfs("/sys/power/state-extended", mode)
	}
	beat()
	time.Sleep(2 * time.Second) // KOReader settles exactly this long; PM hooks need it
	syscall.Sync()

	// This kernel runs Android-style AUTOSLEEP: while /sys/power/autosleep is
	// armed, direct writes to /sys/power/state EPERM. Disarm for the manual
	// suspend, restore on wake.
	autosleep0 := readPM("autosleep")
	if autosleep0 != "" && autosleep0 != "off" {
		log.Printf("suspend: autosleep was %q — disarming", autosleep0)
		writeSysfs("/sys/power/autosleep", "off")
	}

	// The state write BLOCKS through the whole sleep and returns nil only after
	// resume — that return IS the wake signal. This kernel has no
	// /sys/power/suspend_stats, so polling a success counter mislabels real
	// sleeps as failures. Errors mean the kernel refused (EPERM after wifi
	// teardown, EBUSY from the EPD discharge timer) — retry those.
	spurious := 0
	for attempt := 1; ; attempt++ {
		beat()
		if abort() { // changed their mind while it was settling or retrying
			log.Printf("suspend: called off before sleeping (attempt %d)", attempt)
			break
		}
		// Wall-clock via Unix seconds: Go's monotonic clock PAUSES during
		// suspend, so time.Since would report a 99s sleep as "0s".
		t0 := time.Now().Unix()
		// The alarm is set relative to now, each try: the RTC need not agree
		// with the system clock, and a refused suspend has cost seconds.
		armed := false
		os.WriteFile(rtcAlarm, []byte("0"), 0o644)
		if left := alarm.Unix() - t0; !alarm.IsZero() && left > 30 {
			armed = os.WriteFile(rtcAlarm, []byte("+"+strconv.FormatInt(left, 10)), 0o644) == nil
			log.Printf("suspend: alarm in %ds (%s) armed=%v", left, alarm.Format("Mon 15:04"), armed)
		}
		err := wakeupHandshake()
		if err == nil {
			err = os.WriteFile("/sys/power/state", []byte("mem"), 0o644)
		}
		if err == nil {
			now := time.Now().Unix()
			irq, _ := os.ReadFile("/sys/power/pm_wakeup_irq")
			// The write can also come straight back with no error and no
			// wake source: the kernel started down and something still
			// pending (the button's own release, the radio going off)
			// called it off. That is not a wake anyone asked for — the
			// device would sit awake behind its sleep screen. Try again.
			if now-t0 < 2 && strings.TrimSpace(string(irq)) == "" && attempt < 20 {
				log.Printf("suspend: came straight back with no wake source (attempt %d) — trying again", attempt)
				time.Sleep(time.Second)
				continue
			}
			// Everything is armed in this sleep (state-extended 0 — the deep
			// one, 1, leaves the Wi-Fi chip unable to find a network again
			// until a reboot). So ask what did the waking: the screen being
			// touched or the device being tilted is not someone waking it —
			// behind a cover it is the cover and the bag. Straight back down,
			// nothing drawn. The power button, the cover's sensor, a page
			// button and the clock's alarm are real.
			if src := irqName(strings.TrimSpace(string(irq))); isIdleWake(src) && !abort() && spurious < 2000 {
				spurious++
				if spurious <= 5 || spurious%50 == 0 {
					log.Printf("suspend: woken by %s after %ds — not a person; back to sleep (%d so far)", src, now-t0, spurious)
				}
				attempt = 0
				w.slept = true
				// Let the drivers finish waking before going down again. The
				// power driver queues its charger check and gauge update on
				// resume; on 19 Dec a tilt wake sent straight back to sleep
				// left that work stuck for good (no charger seen, no suspend
				// allowed until a reboot: stall_linux.go).
				for i := 0; i < 3 && !abort(); i++ {
					beat()
					time.Sleep(time.Second)
				}
				continue
			}
			w.slept = true
			w.byAlarm = armed && now >= alarm.Unix()-2
			log.Printf("suspend: returned after %ds — slept and woke (alarm=%v, wake irq %s)",
				now-t0, w.byAlarm, strings.TrimSpace(string(irq)))
			os.WriteFile(rtcAlarm, []byte("0"), 0o644)
			break
		}
		log.Printf("suspend: refused (%v) after %ds", err, time.Now().Unix()-t0)
		drain()
		if attempt >= 20 {
			log.Printf("suspend: never accepted (%d tries); waking", attempt)
			w.refused = true
			break
		}
		time.Sleep(time.Second) // the first try is often refused; the next one is taken
		beat()
	}

	log.Printf("suspend: waking")
	if mode != "skip" {
		writeSysfs("/sys/power/state-extended", "0")
	}
	if autosleep0 != "" && autosleep0 != "off" {
		writeSysfs("/sys/power/autosleep", autosleep0)
	}
	return w
}

// wakeupHandshake is the kernel's own guard against suspending over work in
// flight (what Android's autosleep does, which this app turns off): reading
// /sys/power/wakeup_count waits until no wakeup event is being handled, and
// writing the count back fails if one arrived meanwhile. A driver that
// holds the device awake while it finishes (the charger being detected) is
// then waited for instead of suspended under. Bounded: a read that has not
// answered in 5 s is given up on and the suspend goes ahead as before.
func wakeupHandshake() error {
	const f = "/sys/power/wakeup_count"
	if _, err := os.Stat(f); err != nil {
		return nil
	}
	got := make(chan string, 1)
	go func() {
		b, err := os.ReadFile(f)
		if err != nil {
			got <- ""
			return
		}
		got <- strings.TrimSpace(string(b))
	}()
	var n string
	select {
	case n = <-got:
	case <-time.After(5 * time.Second):
		log.Printf("suspend: wakeup_count still busy after 5s — going ahead")
		return nil
	}
	if n == "" {
		return nil
	}
	if err := os.WriteFile(f, []byte(n), 0o644); err != nil {
		return fmt.Errorf("a wakeup event is in flight (wakeup_count): %w", err)
	}
	return nil
}

// irqName is what /proc/interrupts calls an interrupt ("kx122", "elan_ktf",
// "Hall", "bd71828_irq"), "" if it is not listed.
func irqName(n string) string {
	if n == "" {
		return ""
	}
	data, _ := os.ReadFile("/proc/interrupts")
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) > 2 && f[0] == n+":" {
			return f[len(f)-1]
		}
	}
	return ""
}

// isIdleWake: the wake came from the touchscreen or the tilt sensor.
func isIdleWake(src string) bool {
	s := strings.ToLower(src)
	return strings.Contains(s, "kx122") || strings.Contains(s, "elan") || strings.Contains(s, "accel") || strings.Contains(s, "touch")
}

func writeSysfs(path, val string) {
	if _, err := os.Stat(path); err != nil {
		log.Printf("pm: %s absent, skipping", path)
		return
	}
	if err := os.WriteFile(path, []byte(val), 0o644); err != nil {
		log.Printf("pm: write %s=%s: %v", path, val, err)
	}
}

func sh(cmd string) {
	out, err := exec.Command("/bin/sh", "-c", cmd).CombinedOutput()
	if len(out) > 0 || err != nil {
		log.Printf("sh[%s]: %s %v", cmd, strings.TrimSpace(string(out)), err)
	}
}

func wifiIsUp() bool {
	b, err := os.ReadFile("/sys/class/net/wlan0/operstate")
	return err == nil && strings.TrimSpace(string(b)) == "up"
}

// WifiPowered says whether the Wi-Fi chip has power, joined to a network or
// not. This, and not wifiIsUp, is what sleep must go by: a radio that is on
// but has found no network it knows (a new place) reads "down" by operstate,
// and suspending over it — it was done some fifty times on 2026-12-02, by
// light sleep and by full sleep — leaves the chip scanning for ever and
// hearing nothing until the device is restarted. Every way of raising the
// radio ends in "ifconfig up" and every way of dropping it begins with
// "ifconfig down", so the interface's own up flag tells the two apart
// whether or not the driver removes wlan0 when the chip loses power.
func WifiPowered() bool {
	b, err := os.ReadFile("/sys/class/net/wlan0/flags")
	if err != nil {
		return false
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(string(b)), "0x"), 16, 32)
	return err == nil && v&1 != 0 // IFF_UP
}

func wifiDown() {
	log.Printf("wifi: down for suspend")
	sh("ifconfig wlan0 down")
	// Bounded: a chip that never answers would hold the suspend (and the
	// whole loop with it) until the stall watchdog shot the app.
	if !shWithin("echo 0 > /dev/wmtWifi", 20*time.Second) {
		log.Printf("wifi: chip power-down TIMED OUT after 20s")
	}
	// And the chip core with it: with only the Wi-Fi function off, the
	// loopback function the cold start leaves on keeps CONSYS powered
	// through the suspend (app/status_device.go, radioOff).
	shWithin("[ -w /proc/driver/wmt_dbg ] && { echo 0xDB9DB9 > /proc/driver/wmt_dbg; echo '7 9 0' > /proc/driver/wmt_dbg; }", 5*time.Second)
}

// shWithin runs cmd but stops waiting after d. A process stuck in the kernel
// cannot be killed, so it is left behind rather than waited on.
func shWithin(cmd string, d time.Duration) bool {
	c := exec.Command("/bin/sh", "-c", cmd)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		log.Printf("sh[%s]: %v", cmd, err)
		return true
	}
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		return false
	}
}

func wifiUp() {
	log.Printf("wifi: reviving after wake")
	sh("echo 1 > /dev/wmtWifi && sleep 2 && ifconfig wlan0 up")
	sh("pidof wpa_supplicant >/dev/null || wpa_supplicant -D nl80211,wext -s -i wlan0 -c /etc/wpa_supplicant/wpa_supplicant.conf -C /var/run/wpa_supplicant -B")
	sh("pidof dhcpcd >/dev/null || dhcpcd wlan0 || udhcpc -S -i wlan0 -t15 -T10 -A3 -b -q &")
	logNet()
}

func logNet() {
	op, err := os.ReadFile("/sys/class/net/wlan0/operstate")
	if err != nil {
		log.Printf("net: wlan0 absent (%v)", err)
		return
	}
	carrier, _ := os.ReadFile("/sys/class/net/wlan0/carrier")
	log.Printf("net: wlan0 operstate=%s carrier=%s",
		strings.TrimSpace(string(op)), strings.TrimSpace(string(carrier)))
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readPM(name string) string { return readTrim("/sys/power/" + name) }

// pmProbe logs the power-management landscape once at startup, so suspend
// behaviour is never diagnosed blind.
func pmProbe() {
	for _, f := range []string{"state", "mem_sleep", "autosleep", "wake_lock", "state-extended"} {
		if v := readPM(f); v != "" {
			log.Printf("pm: /sys/power/%s = %q", f, v)
		} else {
			log.Printf("pm: /sys/power/%s absent/empty", f)
		}
	}
	names, _ := filepath.Glob("/sys/class/input/input*/name")
	for _, p := range names {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		wk, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "device", "power", "wakeup"))
		log.Printf("pm: input %q wakeup=%q", strings.TrimSpace(string(b)), strings.TrimSpace(string(wk)))
	}
	sups, _ := filepath.Glob("/sys/class/power_supply/*")
	for _, p := range sups {
		on, _ := os.ReadFile(filepath.Join(p, "online"))
		st, _ := os.ReadFile(filepath.Join(p, "status"))
		log.Printf("pm: supply %s online=%q status=%q", filepath.Base(p),
			strings.TrimSpace(string(on)), strings.TrimSpace(string(st)))
	}
}

// computerAttached: charging AND the PMIC classified the port as a data host
// (SDP = standard downstream port, CDP = charging downstream port; a wall
// charger reads DCP). On the Libra Colour this is bd71827_bat/charger_type —
// "SDP" when plugged into a Mac. Devices without the node keep the old
// behaviour: any charger counts.
func computerAttached() bool {
	if !isCharging() {
		return false
	}
	types, _ := filepath.Glob("/sys/class/power_supply/*/charger_type")
	if len(types) == 0 {
		return true
	}
	for _, p := range types {
		switch readTrim(p) {
		case "SDP", "CDP":
			return true
		}
	}
	return false
}

// isCharging reads the battery's charging status — the reliable "plugged in"
// signal (KOReader guards MTK suspend on exactly this). It means "on the
// charger", not "taking charge": "Full" and "Not charging" (power present,
// the battery paused: warm, cold, or topped up) only happen on power too.
// Missing "Not charging" made a plugged-in Kobo look unplugged: no "+" on
// the battery, and suspends into a cable the kernel refuses (EPERM) or hangs
// on. Exact match: "Discharging" CONTAINS "Charging".
func isCharging() bool {
	sts, _ := filepath.Glob("/sys/class/power_supply/*/status")
	for _, p := range sts {
		if b, err := os.ReadFile(p); err == nil && OnPower(strings.TrimSpace(string(b))) {
			return true
		}
	}
	return false
}

// enableWakeup arms an input device (by name fragment) as a system wakeup
// source. The cover's hall sensor ships disabled; without this only the power
// button wakes a suspended app. EXPERIMENTAL — broke waking entirely once.
func enableWakeup(nameFragment string) {
	names, _ := filepath.Glob("/sys/class/input/input*/name")
	for _, p := range names {
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(strings.ToLower(string(b)), nameFragment) {
			continue
		}
		name := strings.TrimSpace(string(b))
		wk := filepath.Join(filepath.Dir(p), "device", "power", "wakeup")
		prev, err := os.ReadFile(wk)
		if err != nil {
			log.Printf("pm: %q has no wakeup control", name)
			continue
		}
		if err := os.WriteFile(wk, []byte("enabled"), 0o644); err != nil {
			log.Printf("pm: enabling wakeup for %q: %v", name, err)
		} else {
			log.Printf("pm: wakeup enabled for %q (was %s)", name, strings.TrimSpace(string(prev)))
		}
	}
}

// lightSleep suspends with every wake source armed (state-extended 0: touch,
// pen, page buttons, tilt, power button, cover) and returns when something
// wakes the device, or after alarmSec. The screen keeps its image and the
// frontlight stays on: to the reader nothing happens. It returns how long the
// device was down and whether the kernel accepted the suspend at all — it
// refuses while the e-ink controller is still finishing an update, with Wi-Fi
// up, or on charge (where suspending hangs this kernel, so it is not tried).
func lightSleep(alarmSec int) (time.Duration, bool) {
	// Charging STATUS only: the charger's "online" bit reads 1 permanently on
	// this PMIC (see suspendRitual).
	if isCharging() || wifiIsUp() || WifiPowered() {
		return 0, false
	}
	const rtc = "/sys/class/rtc/rtc0/wakealarm"
	os.WriteFile("/sys/power/state-extended", []byte("0"), 0o644)
	os.WriteFile(rtc, []byte("0"), 0o644)
	os.WriteFile(rtc, []byte("+"+strconv.Itoa(alarmSec)), 0o644)
	t0 := wallNow()
	err := os.WriteFile("/sys/power/state", []byte("mem"), 0o644)
	os.WriteFile(rtc, []byte("0"), 0o644)
	if err != nil {
		return 0, false
	}
	return wallNow().Sub(t0), true
}

var lightN, lightRefused int
var lightTotal time.Duration
var lightLogged time.Time

// lightStats keeps a running tally and logs it at most once a minute (a
// line per doze would be thousands a day).
func lightStats(slept time.Duration, ok bool) {
	if ok {
		lightN++
		lightTotal += slept
	} else {
		lightRefused++
	}
	if lightN == 1 && ok || time.Since(lightLogged) >= time.Minute {
		irq, _ := os.ReadFile("/sys/power/pm_wakeup_irq")
		log.Printf("light sleep: %d dozes, %s asleep in total, %d refused; last %s, wake irq %s",
			lightN, lightTotal.Round(time.Second), lightRefused, slept.Round(time.Millisecond), strings.TrimSpace(string(irq)))
		lightLogged = time.Now()
	}
}
