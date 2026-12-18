//go:build linux && !sim

package kit

import (
	"fmt"
	"image"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
)

// Physical key codes on the Libra Colour (see FIELD-NOTES.md).
const (
	KeyPageBack    = 193 // gpio-keys F23
	KeyPageForward = 194 // gpio-keys F24
	KeyPower       = 116 // pwrkey
	KeyCoverClosed = 35  // gpio-keys hall sensor, autorepeats while closed
)

// Handler is what an experiment implements. Every method runs on the single
// main goroutine, so it may freely draw into rt.Canvas() and call rt.Refresh
// without locking.
type Handler interface {
	Start()                    // first paint (before input is grabbed)
	Touch(t Touch)             // pen/finger; t.Button = pen side button held
	Key(code int)              // physical buttons: +code on press, -code on release
	Step()                     // per-tick, for animation; keep it cheap
	SleepScreen(c *image.RGBA) // draw the screen shown while suspended
	ExitScreen(c *image.RGBA)  // draw the "app closed" splash
}

// Runtime is the handle an experiment gets: the framebuffer, config, and the
// controls it needs (refresh, request-sleep).
type Runtime struct {
	FB   *FB
	Cfg  Config
	Base string

	sleepReq atomic.Bool
	exitReq  atomic.Pointer[string]
	quiet    atomic.Bool // draw, but leave the screen alone (work done while asleep)
}

func (rt *Runtime) Canvas() *image.RGBA      { return rt.FB.Canvas() }
func (rt *Runtime) Bounds() image.Rectangle  { return rt.FB.Bounds() }
func (rt *Runtime) RefreshAll(m RefreshMode) { rt.Refresh(rt.FB.Bounds(), m) }
func (rt *Runtime) Refresh(r image.Rectangle, m RefreshMode) {
	if !rt.quiet.Load() {
		rt.FB.Refresh(r, m)
	}
}

// AlarmWaker is an optional Handler extension: a handler that wants the
// device woken at a set time while it sleeps (to sync before the morning).
// The screen keeps showing the sleep screen and the light stays off: the
// handler works unseen (its Refresh calls do nothing) and the device goes
// back to sleep when AlarmBusy turns false, or after a few minutes.
type AlarmWaker interface {
	NextAlarm() time.Time // zero = none
	AlarmWake()           // the alarm woke us: start the work
	AlarmBusy() bool      // still working
	AlarmDone()           // going back to sleep, or the user woke it meanwhile
}

// Turn / SetTurn: quarter-turns of the canvas from upright. After SetTurn the
// canvas is a new one of the new size; repaint everything. Touches arrive in
// the turned canvas's coordinates. Call from the handler (the main loop).
func (rt *Runtime) Turn() int     { return rt.FB.Turn() }
func (rt *Runtime) SetTurn(k int) { rt.FB.SetTurn(k) }

// RadioUser is an optional Handler extension for a handler that raises the
// Wi-Fi itself (Config.NoWifiRevive). RadioBusy says an up or down is in
// flight: sleep waits for it rather than power the chip down mid-bring-up,
// which left the supplicant INTERFACE_DISABLED (2026-12-03).
type RadioUser interface {
	RadioBusy() bool
}

// radioSettle waits, up to a minute, for the handler's radio work to end.
func radioSettle(h Handler, beat func()) {
	ru, ok := h.(RadioUser)
	if !ok || !ru.RadioBusy() {
		return
	}
	t0 := time.Now()
	for ru.RadioBusy() && time.Since(t0) < time.Minute {
		beat()
		time.Sleep(250 * time.Millisecond)
	}
	log.Printf("suspend: waited %s for the radio to settle (still busy: %v)", time.Since(t0).Round(100*time.Millisecond), ru.RadioBusy())
}

// LightSleeper is an optional Handler extension: CanLightSleep says whether
// right now is a moment the device may doze (a page is simply being read,
// nothing is in flight). See Config.LightSleepSec.
type LightSleeper interface {
	CanLightSleep() bool
}

// Waker is an optional Handler extension: Woke is called once a person's
// wake is complete (screen repainted, queued input discarded), with the page
// buttons the kernel reports held at that moment. Key events after it are the
// first the app sees of the new waking.
type Waker interface {
	Woke(held []int)
}

// AwakeHolder is an optional Handler extension: HoldAwake puts off the
// auto-sleep (Config.AutoSleepMin) while the screen shows something that
// changes with nobody touching it — a clock kept beside a paper book. The
// device still dozes between minutes (light sleep); the cover and the power
// button still suspend at once.
type AwakeHolder interface {
	HoldAwake() bool
}

func holdsAwake(h Handler) bool {
	ah, ok := h.(AwakeHolder)
	return ok && ah.HoldAwake()
}

// wallNow is the time without its monotonic reading, so differences count
// time spent suspended.
func wallNow() time.Time { return time.Now().Round(0) }

// Orienter is an optional Handler extension: Orient is called when the
// device has been physically held in a new orientation for a moment, with
// the quarter-turn that would put the canvas upright. The handler decides
// whether to follow (rt.SetTurn).
type Orienter interface {
	Orient(turn int)
}

// RequestSleep asks the runtime to suspend at the next loop turn (same path as
// the power button).
func (rt *Runtime) RequestSleep() { rt.sleepReq.Store(true) }

// RequestExit asks the runtime to leave cleanly at the next loop turn: exit
// splash, input released, status 0. Under reubenOS a clean exit means "switch
// to Kobo" — the session supervisor starts Nickel.
func (rt *Runtime) RequestExit(why string) { rt.exitReq.Store(&why) }

// Run is the whole Nickel-takeover lifecycle: logging, framebuffer, grabbed
// input, watchdog, corner-exit, USB-exit, power-button suspend, and a clean
// exit splash. mk builds the experiment's Handler from the Runtime. Launched by
// run.sh with Nickel dead; run.sh restarts Nickel on any exit.
func Run(cfg Config, base string, mk func(rt *Runtime) Handler) {
	os.MkdirAll(base, 0o755)
	var logFile *os.File
	if lf, err := os.OpenFile(filepath.Join(base, "log.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(lf)
		logFile = lf
		// FAT loses unsynced writes on a hard restart. Sync the file AND its
		// directory (a freshly-created file's dir entry needs its own fsync or
		// a power cut unlinks the whole log), then fsync every 2s.
		if dir, err := os.Open(base); err == nil {
			lf.Sync()
			dir.Sync()
			dir.Close()
		}
		go func() {
			for range time.Tick(2 * time.Second) {
				lf.Sync()
			}
		}()
	}
	log.Printf("---- kit app start (%s) ----", base)
	setLocalZone(cfg)

	defer func() {
		if r := recover(); r != nil {
			buf := make([]byte, 64*1024)
			log.Printf("PANIC: %v\n%s", r, buf[:runtime.Stack(buf, true)])
			if logFile != nil {
				logFile.Sync()
			}
			os.Exit(1)
		}
	}()

	InitFonts()
	pmProbe()
	logNet()
	if cfg.WakeGPIO {
		enableWakeup("gpio")
	}

	fb, err := OpenFB(cfg)
	if err != nil {
		log.Fatalf("fb: %v", err)
	}
	defer fb.Close()

	startBatteryLog(filepath.Base(base))

	rt := &Runtime{FB: fb, Cfg: cfg, Base: base}
	h := mk(rt)

	// Paint BEFORE grabbing input: if the display path is broken the user still
	// controls the device.
	h.Start()
	log.Printf("first paint done, grabbing input")

	// Upright size, not the current one: the handler may already have turned
	// the canvas in Start (a saved landscape orientation).
	bw, bh := fb.BaseSize()
	touch, err := OpenTouch(cfg, bw, bh)
	if err != nil {
		log.Fatalf("touch: %v", err)
	}
	defer touch.Ungrab()

	orient := make(chan int, 4)
	if release, err := WatchAccel("accel", cfg.AccelMap, orient); err == nil {
		defer release()
	}

	keys := make(chan int, 8)
	if pk, err := OpenKeysByName("pwrkey", false); err == nil {
		defer pk.Close()
		go pk.Run(keys)
	} else {
		log.Printf("keys: %v (power button not watched)", err)
	}
	// The cover is followed by where it IS, not only by the event of it
	// closing: a close that lands while the device is waking, or an open
	// while it is still on its way down, would otherwise be lost for good.
	// The reading is trusted only once it has been seen both ways.
	coverKnown := func() bool { return false }
	coverClosed := func() bool { return false }
	// pagesDown: the page buttons the kernel says are down right now (it is
	// asked, not remembered: the press that woke us may have been drained).
	pagesDown := func() (down []int) { return nil }
	if gk, err := OpenKeysByName("gpio", true); err == nil {
		defer gk.Close()
		go gk.Run(keys)
		var checked time.Time
		var last, sawOpen, sawClosed bool
		coverClosed = func() bool {
			if time.Since(checked) > 150*time.Millisecond {
				checked, last = time.Now(), gk.Down(KeyCoverClosed)
				sawOpen, sawClosed = sawOpen || !last, sawClosed || last
			}
			return last && sawOpen && sawClosed
		}
		coverKnown = func() bool { coverClosed(); return sawOpen && sawClosed }
		pagesDown = func() (down []int) {
			for _, c := range []int{193, 194, 104, 109} {
				if gk.Down(c) {
					down = append(down, c)
				}
			}
			return down
		}
	}

	exitClean := func(why string) {
		log.Printf("exit: %s", why)
		battery.Event("exit", why)
		h.ExitScreen(fb.Canvas())
		fb.Refresh(fb.Bounds(), RefreshFull)
		time.Sleep(400 * time.Millisecond)
		touch.Ungrab()
		fb.Close()
		os.Exit(0)
	}

	// An empty battery, off the charger: power off cleanly (lowbatt_linux.go).
	checkEmpty := func() {
		if empty, why := batteryEmpty(); empty {
			powerOffEmpty(fb, why, func() {
				if logFile != nil {
					logFile.Sync()
				}
			})
		}
	}
	checkEmpty() // booted on a battery too weak to run: off again before the brownout

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		// SIGHUP is the dev loop's "get out of the way NOW" (./dev/dev run is
		// about to relaunch a new build): skip the splash and its full-screen
		// flash, which would cost ~1.5s per iteration.
		if s := <-sig; s == syscall.SIGHUP {
			log.Printf("exit: SIGHUP (dev relaunch)")
			battery.Event("exit", "dev relaunch")
			if logFile != nil {
				logFile.Sync()
			}
			touch.Ungrab()
			os.Exit(0)
		}
		exitClean("signal")
	}()

	if cfg.DeadmanMin > 0 {
		go func() {
			time.Sleep(time.Duration(cfg.DeadmanMin) * time.Minute)
			exitClean("dead-man timer")
		}()
	}

	// Exit when a COMPUTER connects: Nickel must own the Connect dialog. A
	// wall charger is not a reason to leave (see computerAttached).
	go func() {
		// The charger takes a few seconds after boot to say what it is
		// plugged into. Read the starting state after that, or an app started
		// with the cable already in sees a "connection" and quits at once.
		time.Sleep(12 * time.Second)
		prev := computerAttached()
		for range time.Tick(3 * time.Second) {
			cur := computerAttached()
			if cur && !prev {
				exitClean("usb connected to a computer")
			}
			prev = cur
		}
	}()

	touches := make(chan Touch, 256)
	go touch.Run(touches)

	// Stall watchdog: the main loop beats this every iteration. If it stops for
	// ~10s (a wedge — corner-exit would be dead too), dump every goroutine's
	// stack and exit so run.sh restores Nickel. Suspend beats it too, or a long
	// legitimate suspend would masquerade as a spontaneous reboot.
	var heartbeat atomic.Uint64
	beat := func() { heartbeat.Add(1) }
	go func() {
		last, stuck := uint64(0), 0
		for range time.Tick(2 * time.Second) {
			cur := heartbeat.Load()
			if cur == last {
				stuck++
				if stuck >= 5 {
					buf := make([]byte, 256*1024)
					log.Printf("STALL: main loop frozen ~10s; goroutines:\n%s", buf[:runtime.Stack(buf, true)])
					if logFile != nil {
						logFile.Sync()
					}
					exitClean("stall watchdog")
				}
			} else {
				stuck = 0
			}
			last = cur
		}
	}()

	drainInput := func() {
		for {
			select {
			case <-touches:
			case <-keys:
			default:
				return
			}
		}
	}

	doSleep := func(byCover bool) {
		// Save the page, show the sleep screen, suspend, restore exactly.
		b := fb.Bounds()
		// abort: on the way down, has the user already changed their mind?
		// The power button pressed again, or the cover that started this
		// opened again. (Otherwise it would go to sleep with the cover open
		// and only the power button could wake it.)
		pressed := false
		abort := func() bool {
			for {
				select {
				case <-touches:
					continue
				case code := <-keys:
					pressed = pressed || code == KeyPower
					continue
				default:
				}
				break
			}
			return pressed || (byCover && coverKnown() && !coverClosed())
		}
		saved := CopyRect(fb.Canvas(), b)
		showSleep := func() {
			h.SleepScreen(fb.Canvas())
			fb.Refresh(b, RefreshFull)
			time.Sleep(800 * time.Millisecond) // let the flash finish before power loss
		}
		showSleep()
		battery.Event("suspend", "")
		t0 := time.Now().Unix() // wall clock: the monotonic one pauses in suspend
		aw, _ := h.(AlarmWaker)
		var first *woke // how things stood when the user put it to sleep
		// The light as the user left it. A later ritual (going deep, a
		// battery check, a cover that is still shut) finds it already out
		// and would book "0": the wake then showed it for a moment and put
		// it out again.
		light0, hadLight0 := FrontlightPercent()
		respun := 0
		sleptAt, deep := wallNow(), false // DeepSleepAfter (power_linux.go)
		for {
			var alarm time.Time
			if aw != nil {
				alarm = aw.NextAlarm()
			}
			var w woke
			unplugged := false
			if isCharging() {
				w, unplugged = pretendSleep(beat, keys, touches, coverKnown, coverClosed, byCover, alarm, 0)
			} else {
				// A stalled power driver (no charger seen, no suspend
				// allowed) clears only with a reboot: do it now, asleep.
				rebootIfStalled(func() {
					if logFile != nil {
						logFile.Sync()
					}
				})
				checkEmpty()
				radioSettle(h, beat)
				mode, wake := cfg.StateExtended, alarm
				// Never sleep longer than a battery check: a Kobo left asleep
				// must still notice its battery running out (lowbatt_linux.go).
				battAt := wallNow().Add(battCheckIn())
				var deepAt time.Time
				if after := DeepSleepAfter.Load(); after > 0 && mode == "0" {
					if deep {
						mode = "1"
					} else {
						deepAt = sleptAt.Add(time.Duration(after) * time.Second)
						if !deepAt.After(wallNow().Add(30 * time.Second)) {
							deepAt = wallNow().Add(31 * time.Second) // the ritual arms nothing closer than 30 s
						}
						if wake.IsZero() || deepAt.Before(wake) {
							wake = deepAt
						}
					}
				}
				if wake.IsZero() || battAt.Before(wake) {
					wake = battAt
				}
				w = suspendRitual(cfg, mode, beat, abort, wake)
				if mode == "1" && w.slept {
					LastDeepWake.Store(wallNow().Unix())
				}
				if w.byAlarm && !deepAt.IsZero() && wake.Equal(deepAt) && !abort() {
					// Asleep long enough for nobody to be about to tap a
					// page button: down again, deep, behind the same screen.
					deep = true
					log.Printf("suspend: asleep %s — going deep (state-extended 1)", wallNow().Sub(sleptAt).Round(time.Minute))
					continue
				}
				if w.byAlarm && wake.Equal(battAt) && !wake.Equal(alarm) && !abort() {
					// Only the battery check: look, and back down as we were.
					checkEmpty()
					battery.Event("battery-check", "")
					continue
				}
				if w.refused && !w.byAlarm && !abort() && (!byCover || !coverKnown() || coverClosed()) {
					// The kernel will not suspend (a cable in, a wake lock) and
					// nobody is using the device: hold the sleep screen with
					// the light out instead of waking the app, which then sat
					// awake all night, flat-lining the battery and missing
					// the 01:00 and 06:10 syncs. The alarm still falls due
					// here (pretendSleep returns byAlarm) and the suspend is
					// asked for again later.
					retry := 5 * time.Minute
					if byCover {
						retry = time.Minute // the cover is still shut: nobody wants the app awake
					}
					var hw woke
					hw, unplugged = pretendSleep(beat, keys, touches, coverKnown, coverClosed, byCover, alarm, retry)
					w.byAlarm, w.slept = hw.byAlarm, hw.slept // the light: as the ritual found it
				}
			}
			if hadLight0 {
				w.light, w.hadLight = light0, true
			}
			if first == nil {
				first = &w
			} else {
				first.slept = first.slept || w.slept
			}
			if unplugged { // off the charger with the sleep screen still up: now sleep for real
				continue
			}
			if w.slept && !w.byAlarm {
				// Awake, and the cover is still shut with no press of the
				// power button: nothing a person did. Back to sleep, the
				// screen untouched.
				time.Sleep(250 * time.Millisecond) // let the key that woke us arrive
				if !abort() && coverClosed() && respun < 20 {
					respun++
					byCover = true
					log.Printf("wake: cover still closed, no power button — back to sleep (%d)", respun)
					continue
				}
			}
			if !w.byAlarm || aw == nil {
				break
			}
			// The clock woke us. Work behind the sleep screen: the app's own
			// picture goes back into the canvas so it draws over the right
			// thing, but nothing reaches the panel and the light stays off.
			log.Printf("alarm wake: working behind the sleep screen")
			battery.Event("alarm-wake", "")
			PasteRect(fb.Canvas(), b, saved)
			rt.quiet.Store(true)
			aw.AlarmWake()
			userWoke := false
			until := wallNow().Add(4 * time.Minute)
			for aw.AlarmBusy() && wallNow().Before(until) && !userWoke {
				beat()
				h.Step()
			pump:
				for {
					select {
					case <-touches:
					case code := <-keys:
						if code == KeyPower { // the cover's key repeats while it is shut: not a wake
							userWoke = true
						}
					default:
						break pump
					}
				}
				time.Sleep(50 * time.Millisecond)
			}
			rt.quiet.Store(false)
			saved = CopyRect(fb.Canvas(), b)
			if userWoke {
				aw.AlarmDone()
				break
			}
			showSleep() // it may have something new to say (the morning's brief)
			aw.AlarmDone()
			log.Printf("alarm wake: done, back to sleep")
			battery.Event("suspend", "after alarm") // the ledger: asleep again from here
		}
		// Light first: it answers in milliseconds, the panel takes most of a
		// second. With the light off there is nothing to restore, so it comes
		// on low for the length of the repaint — proof the press was felt.
		if first.hadLight { // also when the kernel never took the suspend: the ritual put it out
			if first.light > 0 {
				SetFrontlight(first.light)
			} else {
				SetFrontlight(12)
			}
		}
		// Screen next, before the radio: reviving Wi-Fi costs seconds. One
		// grey pass with no flash: the page appears as it is driven instead
		// of after a black-white blink.
		tw := time.Now()
		PasteRect(fb.Canvas(), b, saved)
		fb.Refresh(b, RefreshGC16Part)
		log.Printf("wake: repaint issued %s after resume", time.Since(tw).Round(time.Millisecond))
		if first.hadLight && first.slept && first.light == 0 {
			time.Sleep(300 * time.Millisecond)
			SetFrontlight(0)
		}
		battery.Event("wake", fmt.Sprintf("slept=%d", time.Now().Unix()-t0))
		if first.reviveWifi && !cfg.NoWifiRevive {
			go wifiUp()
		}
		drainInput()
		if w, ok := h.(Waker); ok {
			w.Woke(pagesDown()) // after the drain: what is held now is what the person is still holding
		}
		// Whatever pose was seen on the way down is stale, and the sensor
		// may believe it already reported the one the device is in now:
		// forget both and report the pose afresh.
		for len(orient) > 0 {
			<-orient
		}
		AccelResend()
	}

	corner := 0
	powerGrace := time.Now()
	lastInput := wallNow()                             // for auto-sleep; wall clock, the monotonic one pauses in suspend
	lastActive := time.Now()                           // any input at all, hover included: sets the loop's pace
	lightNotBefore := time.Now().Add(20 * time.Second) // no dozing straight after launch
	nextBattCheck := wallNow().Add(time.Minute)

	onTouch := func(t Touch, ok bool) {
		if !ok {
			exitClean("touch device lost")
		}
		lastActive = time.Now()
		t.X, t.Y = fb.FromBase(t.X, t.Y)
		W := fb.Bounds().Dx()
		if t.Kind != TouchHover {
			lastInput = wallNow()
		}
		if t.Kind == TouchDown {
			// 3 taps in a top corner exit — the corner set is closed
			// under any swap/mirror miscalibration.
			if (t.X < 160 || (t.X > W-160 && !cfg.CornerLeftOnly)) && t.Y < 160 {
				corner++
				if corner >= max(cfg.CornerTaps, 3) {
					exitClean("corner-exit")
				}
			} else {
				corner = 0
			}
		}
		h.Touch(t)
	}
	onOrient := func(k int) {
		if o, ok := h.(Orienter); ok {
			o.Orient(k)
		}
	}
	onKey := func(code int) {
		log.Printf("key: %d", code)
		lastInput, lastActive = wallNow(), time.Now()
		if (code == KeyPower || code == KeyCoverClosed) && time.Now().After(powerGrace) {
			doSleep(code == KeyCoverClosed)
			powerGrace = time.Now().Add(3 * time.Second)
			lastInput = wallNow()
		} else {
			h.Key(code)
		}
	}

	for {
		beat()
		if wallNow().After(nextBattCheck) {
			nextBattCheck = wallNow().Add(time.Minute)
			checkEmpty()
		}
		if why := rt.exitReq.Swap(nil); why != nil {
			exitClean(*why)
		}
		// The cover is shut and we are awake: its closing was missed (it came
		// while waking, or was thrown out with a queue). Sleep now.
		if time.Now().After(powerGrace) && coverClosed() {
			log.Printf("cover: closed while awake — sleeping")
			doSleep(true)
			powerGrace = time.Now().Add(3 * time.Second)
			lastInput = wallNow()
		}
		if rt.sleepReq.Swap(false) {
			doSleep(false)
			powerGrace = time.Now().Add(3 * time.Second)
			lastInput = wallNow()
		}
		if cfg.AutoSleepMin > 0 && time.Since(lastInput) >= time.Duration(cfg.AutoSleepMin)*time.Minute && !holdsAwake(h) {
			lastInput = wallNow()
			// on charge this is the pretend sleep (pretendSleep): screen and light off, nothing more
			log.Printf("auto-sleep: %d min without input", cfg.AutoSleepMin)
			doSleep(false)
			powerGrace = time.Now().Add(3 * time.Second)
			lastInput = wallNow()
		}
	drain:
		for {
			select {
			case t, ok := <-touches:
				onTouch(t, ok)
			case code := <-keys:
				onKey(code)
			case k := <-orient:
				onOrient(k)
			default:
				break drain
			}
		}
		h.Step()
		// Pacing. While something is happening the loop spins every 3 ms so
		// ink and animation stay tight. Left alone for a moment it parks on
		// the input channels instead: 300 wake-ups a second keep the CPU out
		// of its idle state and cost tens of mA for nothing. Input still
		// wakes it at once (the pen hovers before it lands).
		// Light sleep: nothing has happened for a few seconds and the handler
		// says the screen is just being read. Suspend; a touch, the pen
		// coming near, a button or a tilt wakes it in milliseconds.
		if ls, ok := h.(LightSleeper); ok && cfg.LightSleepSec > 0 &&
			time.Since(lastActive) > time.Duration(cfg.LightSleepSec)*time.Second &&
			time.Now().After(lightNotBefore) && !AccelSettling() && ls.CanLightSleep() {
			// wake in time for the real (sleep-screen) auto-sleep
			alarm := 30 * 60
			if cfg.AutoSleepMin > 0 && !holdsAwake(h) {
				alarm = cfg.AutoSleepMin*60 - int(time.Since(lastInput).Seconds())
			}
			// ...and at least once a minute, so a clock on screen stays right
			// and the handler's housekeeping (sync timers) gets a turn
			alarm = min(alarm, 60)
			if alarm > 2 {
				beat()
				slept, ok := lightSleep(alarm)
				lightNotBefore = time.Now().Add(400 * time.Millisecond) // let whatever woke us be read
				if !ok {
					lightNotBefore = time.Now().Add(2 * time.Second) // screen still settling, or refused
				}
				lightStats(slept, ok)
				continue
			}
		}
		if cfg.IdleTickMs > 0 && time.Since(lastActive) > 1500*time.Millisecond {
			idle := time.NewTimer(time.Duration(cfg.IdleTickMs) * time.Millisecond)
			select {
			case t, ok := <-touches:
				onTouch(t, ok)
			case code := <-keys:
				onKey(code)
			case k := <-orient:
				onOrient(k)
			case <-idle.C:
			}
			idle.Stop()
			continue
		}
		time.Sleep(3 * time.Millisecond)
	}
}
