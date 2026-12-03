//go:build linux && !sim

package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// The device backend is the shared kit runtime: framebuffer, pressure-gated
// input, the suspend ritual, the stall watchdog, corner-exit. This file only
// adapts the app's Screen/Modal world to kit.Handler. Under reubenOS this
// binary IS the device's main UI (os/boot.sh starts it instead of Nickel); a
// clean exit means "switch to Kobo".

// kitDisplay lets the app keep its own Display/RefreshMode types. The first
// four kit refresh modes (Fast, Auto, Full, Pen) are the app's, in order.
type kitDisplay struct{ rt *kit.Runtime }

func (d kitDisplay) Bounds() image.Rectangle { return d.rt.Bounds() }
func (d kitDisplay) Canvas() *image.RGBA     { return d.rt.Canvas() }
func (d kitDisplay) Close()                  {}
func (d kitDisplay) Turn() int               { return d.rt.Turn() }
func (d kitDisplay) SetTurn(k int)           { d.rt.SetTurn(k) }
func (d kitDisplay) Refresh(r image.Rectangle, m RefreshMode) {
	d.rt.Refresh(r, kit.RefreshMode(m))
}

type handler struct {
	rt         *kit.Runtime
	app        *App
	lastTick   time.Time
	lastStep   time.Time // wall clock of the previous Step: a jump = we slept
	syncAt     time.Time // next automatic sync (zero = none scheduled)
	lastPolicy time.Time
	inAlarm    bool      // woken by the clock: working behind the sleep screen
	wakeDue    time.Time // the next morning sync, for when the device is awake at that hour
}

// The morning sync. Asleep, the kit wakes the device at NextAlarm and calls
// AlarmWake; the screen keeps the sleep screen and the light stays off while
// the sync runs. (Awake at that hour — on charge, say — Step does the same
// sync without any of this.)
func (h *handler) NextAlarm() time.Time { return nextWake(wallNow()) }

func (h *handler) AlarmWake() {
	h.inAlarm = true
	h.lastStep = wallNow() // not an ordinary wake: no Bluetooth, no second sync
	h.syncAt = wallNow()
}

func (h *handler) AlarmBusy() bool {
	return !h.syncAt.IsZero() || h.app.syncing || wifiBusy.Load()
}

func (h *handler) AlarmDone() {
	h.inAlarm = false
	h.wakeDue = time.Time{}
}

func (h *handler) Start() {
	h.app.Push(NewPager())           // Push renders + refreshes
	h.lastTick = time.Now().Round(0) // wall clock: counts time spent dozing
	h.syncAt = time.Now().Add(4 * time.Second)
	go wifiAdopt() // started from Kobo mode: Nickel's radio is not kept (status_device.go)
}

// RadioBusy: sleep waits for a radio up/down in flight (kit.RadioUser).
func (h *handler) RadioBusy() bool { return wifiBusy.Load() }

// CanLightSleep: the device may doze whenever a screen is simply being
// looked at — nothing open over it, nothing being touched, and no sync or
// rotation in flight. (The kit wakes at least once a minute, which keeps the
// status bar clock right.)
func (h *handler) CanLightSleep() bool {
	a := h.app
	return a.modal == nil && !a.touching && pendingTurn < 0 && !a.syncing && !btOn.Load() &&
		!wifiBusy.Load() && h.syncAt.IsZero() && a.top() != nil
}

// HoldAwake: the top screen keeps a clock that must stay up (reading on
// paper, READ-16); the kit still dozes between minutes.
func (h *handler) HoldAwake() bool {
	s, ok := h.app.top().(interface{ HoldAwake() bool })
	return ok && s.HoldAwake()
}

// Orient: kit reports how the device is being held.
func (h *handler) Orient(turn int) { h.app.Orient(turn) }

func (h *handler) Touch(t kit.Touch) {
	penTraceNote(t)
	t0 := time.Now()
	h.app.Dispatch(Touch{
		Kind: TouchKind(t.Kind), X: t.X, Y: t.Y,
		Pressure: t.Pressure, Eraser: t.Eraser, Button: t.Button, Pen: t.Pen, T: t.T, Cancel: t.Cancel,
	})
	penLagNote(t, t0)
}

// Key: kit delivers +code on press, -code on release, and keeps the power
// button and sleep cover for itself (they suspend).
func (h *handler) Key(code int) {
	if code < 0 {
		h.app.DispatchKey(KeyEvent{Code: -code, Press: false})
	} else {
		h.app.DispatchKey(KeyEvent{Code: code, Press: true})
	}
}

func (h *handler) Step() {
	a := h.app
	a.DrainAsync()
	a.rotateTick()
	a.Tick()
	// Sync on launch and after every wake. Suspend freezes this loop, so a
	// wall-clock gap between two Steps means we just woke; give the radio a
	// few seconds to come back first.
	now := wallNow()
	if btBeforeSleep != 0 && !h.inAlarm { // the first step after a full sleep
		bluetoothWake()
	}
	// awake when the morning sync falls due (it only wakes a sleeping device)
	if h.wakeDue.IsZero() {
		h.wakeDue = nextWake(now)
	} else if now.After(h.wakeDue) {
		if now.Sub(h.wakeDue) < 10*time.Minute && !h.inAlarm {
			h.syncAt = now
		}
		h.wakeDue = nextWake(now)
	}
	if !h.inAlarm && !h.lastStep.IsZero() && now.Unix()-h.lastStep.Unix() > 20 {
		wifiTouch() // just woke: give the radio its grace period again
		if WifiKept() && !WifiUp() { // asked to stay on: it went down for the sleep
			wifiSet(a, true, nil)
		}
		// Raising the radio costs battery, so a quick look at the device
		// doesn't sync; a wake after a real gap does.
		if a.LastSync.IsZero() || now.Sub(a.LastSync) >= autoSyncEvery || a.LastSyncErr != nil {
			h.syncAt = now.Add(6 * time.Second)
		}
	}
	h.lastStep = now
	if !h.syncAt.IsZero() && now.After(h.syncAt) {
		h.syncAt = time.Time{}
		a.StartSync(false)
	}
	if now.Sub(h.lastPolicy) >= 10*time.Second {
		h.lastPolicy = now
		wifiPolicyTick(a)
	}
	if a.Quit {
		a.Quit = false
		h.rt.RequestExit("exit button")
		return
	}
	// Keep the status bar clock/battery fresh without disturbing whatever
	// the user is doing.
	if time.Since(h.lastTick) >= 30*time.Second {
		h.lastTick = time.Now().Round(0)                        // wall clock: counts time spent dozing
		if a.modal == nil && a.top() != nil && !a.immersive() { // nothing to update while it's hidden
			a.top().Render(a)
			a.D.Refresh(image.Rect(0, 0, a.W, StatusBarH), RefreshAuto)
		}
	}
}

func (h *handler) SleepScreen(c *image.RGBA) {
	if !h.inAlarm { // the second showing, after the morning sync: nothing left to shut
		if h.app.Background != nil {
			h.app.Background() // the sitting ends when the cover closes
		}
		bluetoothSleep() // asleep means the radio is off
	}
	drawSleepScreen(h.app, c, h.inAlarm)
}

func (h *handler) ExitScreen(c *image.RGBA) {
	if h.app.Background != nil {
		h.app.Background()
	}
	b := c.Bounds()
	FillRect(c, b, 255)
	DrawStringTop(c, H1, "Switching to Kobo", 80, b.Dy()/2-80, 0)
	DrawStringTop(c, Body, "restarting into the Kobo home screen — about 30 seconds", 80, b.Dy()/2+20, 0)
	DrawStringTop(c, Small, "come back with NickelMenu > reubenOS, or just restart", 80, b.Dy()/2+80, 0)
}

func main() {
	base := "/mnt/onboard/.adds/listenlater"
	if len(os.Args) > 1 && os.Args[1] == "wifitest" {
		wifiSelfTest() // `listenlater wifitest` over ssh: list networks, no UI
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "bttest" {
		btSelfTest() // `listenlater bttest` over ssh: exercise the backend, no UI
		return
	}
	if len(os.Args) > 1 {
		base = os.Args[1]
	}
	cfg := kit.LoadConfig(filepath.Join(base, "config.cfg"))
	BtnSwap = cfg.Bool("swapbtn", false)
	if os.Getenv("REUBENOS") != "" {
		// The main OS must not quit on a timer; the dead-man is for experiments.
		cfg.DeadmanMin = 0
		// The status bar lives in the top corners (it opens the control
		// center, which is also the way to Kobo): three ordinary taps there
		// must not quit. Keep a deliberate escape — six taps, top-left only.
		cfg.CornerTaps, cfg.CornerLeftOnly = 6, true
	}
	InitFonts()
	Sync = SyncConfig{Server: cfg.Str("server", ""), Token: cfg.Str("token", ""), Device: cfg.Str("device", "kobo")}
	LoadReaderSettings(filepath.Join(base, "data"))
	LoadFooter(filepath.Join(base, "data"))
	LoadWifiPolicy(filepath.Join(base, "data"))
	penTraceInit(base)
	inkSoft = cfg.Str("ink_edge", "hard") == "soft"
	if ms := cfg.Int("ink_flush_ms", 0); ms >= 5 && ms <= 500 {
		inkFlushEvery = time.Duration(ms) * time.Millisecond
	}
	LoadDeviceSettings(filepath.Join(base, "data"))
	bootLight()
	initMic(base)
	if os.Getenv("REUBENOS") != "" && !cfg.AutoSleepSet {
		cfg.AutoSleepMin = 10 // a main OS that never sleeps is a flat battery
	}
	if os.Getenv("REUBENOS") != "" && !cfg.LightSleepSet {
		cfg.LightSleepSec = 4
	}
	// The radio is this app's to raise (wifipolicy.go; SetWifi recovers a
	// stale supplicant). The kit's own revival after a wake raced with it and
	// could leave a second DHCP client running for good.
	cfg.NoWifiRevive = true
	cfg.IdleTickMs = 100 // nothing here animates without input; don't spin while a page is being read

	kit.Run(cfg, base, func(rt *kit.Runtime) kit.Handler {
		store := OpenStore(filepath.Join(base, "data"))
		LoadLibrary(filepath.Join(base, "data"), store)
		rt.SetTurn(LoadRotation(filepath.Join(base, "data"))) // before the first paint
		app := NewApp(kitDisplay{rt}, store)
		startKeyboards(app)
		btOn.Store(BT.Powered()) // Bluetooth may still be on from before a restart
		app.OnSleep = rt.RequestSleep
		return &handler{rt: rt, app: app}
	})
}

// btSelfTest powers the adapter on, scans briefly, prints what it sees by
// kind (no names or addresses), and powers it off again.
func btSelfTest() {
	fmt.Println("powered at start:", BT.Powered())
	t0 := time.Now()
	fmt.Println("power on:", BT.SetPower(true), "in", time.Since(t0).Round(time.Millisecond), "-> powered:", BT.Powered())
	fmt.Println("scan start:", BT.Scan(true))
	time.Sleep(8 * time.Second)
	devs, err := BT.Devices()
	fmt.Println("scan stop:", BT.Scan(false))
	named, paired := 0, 0
	kinds := map[string]int{}
	for _, d := range devs {
		if d.Name != "" {
			named++
		}
		if d.Paired {
			paired++
		}
		kinds[d.Icon]++
	}
	fmt.Printf("devices: %d (err %v), named %d, paired %d, by icon %v\n", len(devs), err, named, paired, kinds)
	fmt.Println("power off:", BT.SetPower(false), "-> powered:", BT.Powered())
}
