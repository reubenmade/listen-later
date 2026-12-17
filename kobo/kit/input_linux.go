//go:build linux && !sim

package kit

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Touch/pen input from evdev. The Kobo stylus (MPP) arrives through the same
// elan touchscreen as fingers. The device is EVIOCGRAB'd so nothing else
// reacts. The two facts that cost the most to learn:
//   - contact is PRESSURE-gated, never BTN_TOUCH (the elan holds BTN_TOUCH and
//     the tracking ID for the whole pen-in-range period, hover included);
//   - the pen streams while hovering (p=0, distance≈15) — a free channel.

const (
	evSyn = 0x00
	evKey = 0x01
	evAbs = 0x03

	synReport       = 0
	btnTouch        = 0x14a
	btnToolPen      = 0x140
	btnToolRubber   = 0x141
	btnStylus       = 0x14b // pen tail (eraser) on this digitizer — key 331
	btnStylus2      = 0x14c // pen side button — key 332
	absX            = 0x00
	absY            = 0x01
	absPressure     = 0x18
	absDistance     = 0x19
	absMTSlot       = 0x2f
	absMTPositionX  = 0x35
	absMTPositionY  = 0x36
	absMTToolType   = 0x37
	absMTTrackingID = 0x39
	absMTPressure   = 0x3a
	absMTDistance   = 0x3b
	eviocgrab       = 0x40044590
)

type absInfo struct {
	Value, Min, Max, Fuzz, Flat, Res int32
}

func eviocgabs(code uint16) uintptr {
	return uintptr(2<<30 | 24<<16 | 0x45<<8 | (0x40 + uint32(code)))
}

func eviocgname(l int) uintptr {
	return uintptr(2<<30 | uint32(l)<<16 | 0x45<<8 | 0x06)
}

// Pen telemetry, updated by the input loop (see PenStatus).
var (
	penSeen     atomic.Int64 // unix time of the last pen-in-range pulse
	penBattCode atomic.Int64 // last battery key (41/42), 0 = none ever
	penBattAt   atomic.Int64
	// The elan's two undecoded axes, 41 and 42 (FIELD-NOTES "Stylus,
	// decoded"): the other place a battery state could be arriving.
	penAux    [2]atomic.Int64
	penAuxSet [2]atomic.Bool
	// Key 236 by value (0, 1). It has been read as "pen in range", but 236
	// is Linux's KEY_BATTERY: how the two values split is worth knowing.
	penKey236 [2]atomic.Int64
)

// PenState is what the digitizer has told us about the stylus. The Kobo
// Stylus 2 reports no charge level — only a low/ok signal — so "no warning"
// is the best a healthy pen can show.
type PenState struct {
	LastSeen time.Time // zero = not seen since launch
	BattKey  int       // 41 or 42 once the pen has sent a battery signal; 0 = never
	BattAt   time.Time
	// Aux is the last value of the undecoded axes 41 and 42; AuxSet says
	// which have been seen at all.
	Aux    [2]int
	AuxSet [2]bool
	// Key236 counts key 236 (KEY_BATTERY, so far taken for "pen in range")
	// by value: [0] releases, [1] presses.
	Key236 [2]int
}

func PenStatus() PenState {
	var st PenState
	if v := penSeen.Load(); v > 0 {
		st.LastSeen = time.Unix(v, 0)
	}
	st.BattKey = int(penBattCode.Load())
	if v := penBattAt.Load(); v > 0 {
		st.BattAt = time.Unix(v, 0)
	}
	for i := range st.Aux {
		st.Aux[i], st.AuxSet[i] = int(penAux[i].Load()), penAuxSet[i].Load()
		st.Key236[i] = int(penKey236[i].Load())
	}
	return st
}

type TouchReader struct {
	f          *os.File
	maxX, maxY int
	maxP       int
	cfg        Config
	W, H       int
	logged     int
}

func findTouchDevice(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	matches, _ := filepath.Glob("/dev/input/event*")
	best := ""
	for _, path := range matches {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		name := make([]byte, 256)
		syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgname(256), uintptr(unsafe.Pointer(&name[0])))
		f.Close()
		n := strings.ToLower(strings.TrimRight(string(name), "\x00"))
		log.Printf("input: %s = %q", path, n)
		if strings.Contains(n, "touch") || strings.Contains(n, "elan") ||
			strings.Contains(n, "cyttsp") || strings.Contains(n, "pixcir") ||
			strings.Contains(n, "ekth") || strings.Contains(n, "zforce") {
			best = path
		}
	}
	if best == "" {
		best = "/dev/input/event1"
		log.Printf("input: no obvious touch device, defaulting to %s", best)
	}
	return best, nil
}

// OpenTouch opens and grabs the touchscreen, auto-detecting axis swap.
func OpenTouch(cfg Config, w, h int) (*TouchReader, error) {
	path, err := findTouchDevice(cfg.TouchDev)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	t := &TouchReader{f: f, cfg: cfg, W: w, H: h}
	var ai absInfo
	readAbs := func(code uint16) int {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgabs(code), uintptr(unsafe.Pointer(&ai))); e == 0 && ai.Max > 0 {
			return int(ai.Max)
		}
		return 0
	}
	t.maxX = readAbs(absMTPositionX)
	t.maxY = readAbs(absMTPositionY)
	if t.maxX == 0 {
		t.maxX = readAbs(absX)
	}
	if t.maxY == 0 {
		t.maxY = readAbs(absY)
	}
	if t.maxX == 0 {
		t.maxX = w - 1
	}
	if t.maxY == 0 {
		t.maxY = h - 1
	}
	t.maxP = readAbs(absMTPressure)
	if t.maxP == 0 {
		t.maxP = readAbs(absPressure)
	}
	// If the digitizer's aspect orientation disagrees with the display's, swap
	// x/y — unless the config forces it.
	if !cfg.SwapSet {
		t.cfg.Swap = (t.maxX > t.maxY) != (w > h)
		log.Printf("input: auto swap=%v (touch %dx%d vs screen %dx%d)", t.cfg.Swap, t.maxX, t.maxY, w, h)
	}
	grab := 1
	syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&grab)))
	log.Printf("input: using %s, abs max %dx%d maxP=%d, grabbed", path, t.maxX, t.maxY, t.maxP)
	return t, nil
}

func (t *TouchReader) Ungrab() {
	grab := 0
	syscall.Syscall(syscall.SYS_IOCTL, t.f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&grab)))
	t.f.Close()
}

func (t *TouchReader) mapPoint(rx, ry int) (int, int) {
	fx := float64(rx) / float64(t.maxX)
	fy := float64(ry) / float64(t.maxY)
	if t.cfg.Swap {
		fx, fy = fy, fx
	}
	if t.cfg.MirX {
		fx = 1 - fx
	}
	if t.cfg.MirY {
		fy = 1 - fy
	}
	return Clamp(int(fx*float64(t.W)), 0, t.W-1), Clamp(int(fy*float64(t.H)), 0, t.H-1)
}

// logEach logs the first few occurrences of each distinct code, so a chatty
// code (the hover pulse, key 236) can't drown out a rare one (eraser, side
// button). Keyed by code only: a continuously-varying axis must not log once
// per value.
type logEach map[uint16]int

func (l logEach) note(kind string, code uint16, val int32) {
	l[code]++
	if l[code] <= 3 {
		log.Printf("input: %s code=%d val=%d (seen %dx)", kind, code, val, l[code])
	}
}

// Run parses evdev packets into Touch events on out. Full MT protocol-B slot
// tracking; only the primary contact streams Down/Move/Up. Hover frames (pen
// in range, not pressing) go out as TouchHover.
func (t *TouchReader) Run(out chan<- Touch) {
	buf := make([]byte, 16*64)
	type slot struct {
		track    int
		x, y     int
		pressure int
		dist     int
		tool     int
	}
	var slots [10]slot
	for i := range slots {
		slots[i] = slot{track: -1, x: -1, y: -1, tool: -1}
	}
	active := [10]bool{}
	cur := 0
	primary := -1
	eraser := false
	button := false
	btnTouchOn := false
	penDetect := false
	keyLog := logEach{}
	absLog := logEach{}
	auxLogged := 0
	// Palm rejection. penWrote is when the pen was last in contact (event
	// time); a finger that lands within palmQuiet of that is ignored.
	// lastX, lastY: where the primary contact last was.
	const palmQuiet = 1500 * 1000 // microseconds
	var penWrote int64
	lastX, lastY := 0, 0
	frames := 0
	lastDbg := ""

	touching := func(s slot) bool {
		if s.track < 0 || s.x < 0 || s.y < 0 {
			return false
		}
		if t.maxP > 0 {
			return s.pressure >= t.cfg.PenTouchMin
		}
		return true
	}

	for {
		n, err := t.f.Read(buf)
		if err != nil {
			log.Printf("input: read: %v", err)
			close(out)
			return
		}
		for off := 0; off+16 <= n; off += 16 {
			typ := binary.LittleEndian.Uint16(buf[off+8:])
			code := binary.LittleEndian.Uint16(buf[off+10:])
			val := int32(binary.LittleEndian.Uint32(buf[off+12:]))
			// the event's own time: seconds and microseconds, 32 bits each on this ARM
			evT := int64(binary.LittleEndian.Uint32(buf[off:]))*1e6 + int64(binary.LittleEndian.Uint32(buf[off+4:]))
			switch typ {
			case evAbs:
				switch code {
				case absMTSlot:
					if val >= 0 && int(val) < len(slots) {
						cur = int(val)
					}
				case absMTTrackingID:
					slots[cur].track = int(val)
					if val < 0 {
						// Contact gone: drop stale pressure, or the next hover
						// reads the old value and inks instantly.
						slots[cur].pressure = 0
						slots[cur].dist = 0
					}
				case absMTPositionX, absX:
					slots[cur].x = int(val)
				case absMTPositionY, absY:
					slots[cur].y = int(val)
				case absMTPressure, absPressure:
					slots[cur].pressure = int(val)
				case absMTDistance, absDistance:
					slots[cur].dist = int(val)
				case absMTToolType:
					if slots[cur].tool != int(val) {
						log.Printf("input: slot %d tool type -> %d", cur, val)
					}
					slots[cur].tool = int(val)
				case 41, 42:
					// Undecoded, and a candidate for the pen's battery
					// state: keep the value and log each change (the first
					// few hundred), so a pen that starts flashing red leaves
					// a record of what moved.
					i := int(code) - 41
					if !penAuxSet[i].Swap(true) || penAux[i].Load() != int64(val) {
						penAux[i].Store(int64(val))
						if auxLogged < 300 {
							auxLogged++
							log.Printf("input: pen aux axis %d = %d", code, val)
						}
					}
				default:
					absLog.note("abs", code, val)
				}
			case evKey:
				switch code {
				case btnTouch:
					btnTouchOn = val > 0
					if t.maxP == 0 { // single-touch fallback devices
						if val > 0 {
							slots[0].track = 1
						} else {
							slots[0].track = -1
						}
					}
				case btnToolRubber, btnStylus: // 331: the tail eraser
					eraser = val == 1
					log.Printf("input: eraser (code %d) = %d", code, val)
				case btnStylus2: // 332: the pen's side button
					button = val == 1
					log.Printf("input: side button (332) = %d", val)
				case btnToolPen:
					keyLog.note("BTN_TOOL_PEN", code, val)
				case 236: // pen-detect pulse on the Libra Colour elan
					penDetect = val == 1
					penSeen.Store(time.Now().Unix())
					if val == 0 || val == 1 {
						penKey236[val].Add(1)
					}
					keyLog.note("pen-detect", code, val)
				case 41, 42:
					// Nickel's StylusManager learns "stylus battery low/ok"
					// from key events on this device, and 41/42 are the only
					// unexplained keys the elan advertises. Which is which is
					// NOT yet observed (a healthy pen has never sent either) —
					// record and log loudly so the first one decodes it.
					if val == 1 {
						penBattCode.Store(int64(code))
						penBattAt.Store(time.Now().Unix())
					}
					log.Printf("input: PEN BATTERY KEY code=%d val=%d — note the pen's state to decode low vs ok", code, val)
				default:
					keyLog.note("key", code, val)
				}
			case evSyn:
				if code != synReport {
					continue
				}
				frames++
				for i := range slots {
					tracked := slots[i].track >= 0 && slots[i].x >= 0 && slots[i].y >= 0
					is := touching(slots[i])
					was := active[i]
					mx, my := t.mapPoint(slots[i].x, slots[i].y)
					p := slots[i].pressure
					if t.maxP > 0 {
						p = p * 4096 / t.maxP
					}
					if t.cfg.InputDebug && i == cur && tracked && frames <= 8000 {
						state := fmt.Sprintf("tool=%d touch=%v er=%v btn=%v btnTouch=%v pd=%v",
							slots[i].tool, is, eraser, button, btnTouchOn, penDetect)
						if state != lastDbg || frames%8 == 0 {
							lastDbg = state
							log.Printf("dbg f=%d s%d track=%d xy=(%d,%d) p=%d d=%d %s",
								frames, i, slots[i].track, slots[i].x, slots[i].y,
								slots[i].pressure, slots[i].dist, state)
						}
					}
					pen := slots[i].tool == 1
					if pen && is {
						penWrote = evT
					}
					switch {
					case is && !was && !pen && primary == -1 && penWrote != 0 && evT-penWrote < palmQuiet:
						// A hand landing while the pen is writing (it was on
						// the page a moment ago) is the hand that holds it.
						// It is not a touch.
						active[i] = true
					case is && !was && pen && primary != -1 && primary != i && slots[primary].tool != 1:
						// The pen comes down while something else has the
						// screen: that was the heel of the hand arriving
						// first. Call its touch off and give the pen the page.
						active[i] = true
						out <- Touch{Kind: TouchUp, X: lastX, Y: lastY, Cancel: true, T: evT}
						primary = i
						out <- Touch{Kind: TouchDown, X: mx, Y: my, Pressure: p, Eraser: eraser, Button: button, Pen: true, T: evT}
					case is && !was:
						active[i] = true
						if primary == -1 {
							primary = i
							if t.logged < 40 {
								t.logged++
								log.Printf("input: down raw=(%d,%d) mapped=(%d,%d) p=%d", slots[i].x, slots[i].y, mx, my, p)
							}
							out <- Touch{Kind: TouchDown, X: mx, Y: my, Pressure: p, Eraser: eraser, Button: button, Pen: slots[i].tool == 1, T: evT}
						}
					case is && was && i == primary:
						lastX, lastY = mx, my
						out <- Touch{Kind: TouchMove, X: mx, Y: my, Pressure: p, Eraser: eraser, Button: button, Pen: slots[i].tool == 1, T: evT}
					case !is && was:
						active[i] = false
						if i == primary {
							primary = -1
							out <- Touch{Kind: TouchUp, X: mx, Y: my, Pressure: p, Eraser: eraser, Button: button, Pen: slots[i].tool == 1, T: evT}
						}
						// Secondary contacts (a resting palm) are dropped.
					case tracked && !is && primary == -1:
						out <- Touch{Kind: TouchHover, X: mx, Y: my, Eraser: eraser, Button: button, Pen: slots[i].tool == 1, T: evT}
					}
				}
			}
		}
	}
}

// GrabDevice exclusively grabs an input device by name fragment and drains its
// events. Used for the accelerometer — rotation events would otherwise make
// Nickel (or anyone) repaint over the framebuffer.
func GrabDevice(nameFragment string) (func(), error) {
	matches, _ := filepath.Glob("/dev/input/event*")
	for _, path := range matches {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		name := make([]byte, 256)
		syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgname(256), uintptr(unsafe.Pointer(&name[0])))
		n := strings.ToLower(strings.TrimRight(string(name), "\x00"))
		if strings.Contains(n, nameFragment) {
			grab := 1
			syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&grab)))
			log.Printf("input: grabbed %s (%q), draining", path, n)
			go func() {
				buf := make([]byte, 16*64)
				for {
					if _, err := f.Read(buf); err != nil {
						return
					}
				}
			}()
			return func() { f.Close() }, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("no device matching %q", nameFragment)
}

// KeyReader reads a physical-button evdev device (gpio-keys, pwrkey…).
type KeyReader struct {
	f    *os.File
	name string
}

// OpenKeysByName finds a key device by name fragment. grab takes it exclusively
// (only possible with Nickel dead); leave the power key ungrabbed so a long
// hard press can always power the device off.
func OpenKeysByName(fragment string, grab bool) (*KeyReader, error) {
	matches, _ := filepath.Glob("/dev/input/event*")
	for _, path := range matches {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		name := make([]byte, 256)
		syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgname(256), uintptr(unsafe.Pointer(&name[0])))
		n := strings.ToLower(strings.TrimRight(string(name), "\x00"))
		if strings.Contains(n, fragment) {
			if grab {
				g := 1
				_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&g)))
				log.Printf("keys: using %s (%q), grab errno=%d", path, n, errno)
			} else {
				log.Printf("keys: using %s (%q), ungrabbed", path, n)
			}
			return &KeyReader{f: f, name: n}, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("no device matching %q", fragment)
}

// Down reports whether a key is held right now, asked of the kernel
// (EVIOCGKEY) rather than remembered from events: an event can be missed —
// dropped while the device was going to sleep, or discarded with a queue —
// but the cover's sensor is a switch, and where it is can always be read.
func (k *KeyReader) Down(code int) bool {
	var bits [96]byte // KEY_MAX is 0x2ff
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, k.f.Fd(),
		uintptr(2<<30|uint32(len(bits))<<16|0x45<<8|0x18), uintptr(unsafe.Pointer(&bits[0])))
	return errno == 0 && code/8 < len(bits) && bits[code/8]&(1<<(code%8)) != 0
}

func (k *KeyReader) Close() {
	grab := 0
	syscall.Syscall(syscall.SYS_IOCTL, k.f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&grab)))
	k.f.Close()
}

// Run emits the evdev key code of each physical button press, and the
// NEGATED code on release — so a handler can time a long-press (the page
// buttons are the only physical input besides power, and "hold = go up a
// level" is how the pager model gets a back gesture without a back key).
// Autorepeats are dropped. Handlers that only care about presses can ignore
// codes < 0.
func (k *KeyReader) Run(out chan<- int) {
	buf := make([]byte, 16*16)
	logged := 0
	for {
		n, err := k.f.Read(buf)
		if err != nil {
			log.Printf("keys: read: %v", err)
			return
		}
		for off := 0; off+16 <= n; off += 16 {
			typ := binary.LittleEndian.Uint16(buf[off+8:])
			code := binary.LittleEndian.Uint16(buf[off+10:])
			val := int32(binary.LittleEndian.Uint32(buf[off+12:]))
			if typ != evSyn && logged < 100 {
				logged++
				log.Printf("keys[%s]: ev type=%d code=%d val=%d", k.name, typ, code, val)
			}
			if typ == evKey && val == 1 { // key press
				out <- int(code)
			} else if typ == evKey && val == 0 { // release
				out <- -int(code)
			}
		}
	}
}

func readSysfsInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var v int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &v); err != nil {
		return 0, false
	}
	return v, true
}

// usbOnline reports whether any USB/AC supply is online. NOTE: on the Libra
// Colour PMIC the "online" bit reads 1 permanently — prefer isCharging().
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
			if mx, ok := readSysfsInt(filepath.Join(filepath.Dir(p), "max_brightness")); ok && mx > 0 {
				return v * 100 / mx, true
			}
		}
	}
	return 0, false
}

// SetFrontlight writes a brightness percentage to the backlight device.
func SetFrontlight(pct int) {
	brs, _ := filepath.Glob("/sys/class/backlight/*/brightness")
	for _, p := range brs {
		if mx, ok := readSysfsInt(filepath.Join(filepath.Dir(p), "max_brightness")); ok && mx > 0 {
			v := pct * mx / 100
			if err := os.WriteFile(p, []byte(fmt.Sprintf("%d", v)), 0o644); err != nil {
				log.Printf("frontlight: write %s: %v", p, err)
			}
			return
		}
	}
}

// Accelerometer polling: slow at rest, fast while the device is turning.
const (
	accelSlow    = 500 * time.Millisecond
	accelFast    = 120 * time.Millisecond
	accelFastFor = 1500 * time.Millisecond
)

// accelSettling holds, in UnixNano, until when the device may still be
// turning (0: at rest). The run loop does not light-sleep before then.
var accelSettling atomic.Int64

// AccelSettling: the accelerometer is watching a turn that has not settled.
func AccelSettling() bool {
	t := accelSettling.Load()
	return t != 0 && time.Now().UnixNano() < t
}

var accelResend atomic.Bool

// AccelResend makes the watcher report the pose the device is in again, even
// if it last reported the same one (after a wake).
func AccelResend() { accelResend.Store(true) }

// WatchAccel grabs the accelerometer (so nobody else reacts to it) and
// reports which way up the device is being held: it sends the quarter-turn
// for the new pose on out once the pose has been steady for a moment. Lying
// flat, or held diagonally, reports nothing. turnFor gives the turn for
// gravity along +x, -x, +y, -y of the sensor.
func WatchAccel(nameFragment string, turnFor [4]int, out chan<- int) (func(), error) {
	matches, _ := filepath.Glob("/dev/input/event*")
	for _, path := range matches {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		name := make([]byte, 256)
		syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgname(256), uintptr(unsafe.Pointer(&name[0])))
		n := strings.ToLower(strings.TrimRight(string(name), "\x00"))
		if !strings.Contains(n, nameFragment) {
			f.Close()
			continue
		}
		grab := 1
		syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&grab)))
		log.Printf("input: grabbed %s (%q) for orientation, map %v", path, n, turnFor)
		// The kx122 driver only raises events on its own tilt interrupts, and
		// rarely; its sysfs node always has the live reading. Drain the
		// events (nobody else may see them), but take each one as a hint
		// that the device is moving and look at the reading at once.
		kick := make(chan struct{}, 1)
		go func() {
			buf := make([]byte, 16*64)
			for {
				if _, err := f.Read(buf); err != nil {
					return
				}
				select {
				case kick <- struct{}{}:
				default:
				}
			}
		}()
		xyz := filepath.Join("/sys/class/input", filepath.Base(path), "device", "xyz")
		stop := make(chan struct{})
		go func() {
			// At rest the reading is polled twice a second. Once it moves
			// off the pose last sent (or the sensor raises an event), it is
			// polled every accelFast until it has settled, and the device
			// is kept out of light sleep meanwhile: dozing between polls
			// was why a turn could take several wiggles to register.
			cand, sent := -1, -1
			var fastUntil time.Time
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-stop:
					return
				case <-kick:
					fastUntil = time.Now().Add(accelFastFor)
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
				case <-timer.C:
				}
				if accelResend.Swap(false) {
					cand, sent = -1, -1
					fastUntil = time.Now().Add(accelFastFor)
				}
				next := accelSlow
				data, err := os.ReadFile(xyz)
				var x, y, z int
				if err == nil {
					if n, _ := fmt.Sscanf(strings.ReplaceAll(string(data), " ", ""), "x:%d,y:%d,z:%d", &x, &y, &z); n != 3 {
						err = fmt.Errorf("unparsed")
					}
				}
				if err == nil {
					dir := accelDir(x, y, z)
					switch {
					case dir != cand: // must hold for two readings running
						cand = dir
						if dir >= 0 && dir != sent {
							fastUntil = time.Now().Add(accelFastFor)
						}
					case dir >= 0 && dir != sent:
						sent = dir
						log.Printf("accel: x=%d y=%d z=%d -> dir %d, turn %d", x, y, z, dir, turnFor[dir])
						select {
						case out <- turnFor[dir]:
						default:
						}
					}
				}
				if time.Now().Before(fastUntil) {
					next = accelFast
					accelSettling.Store(fastUntil.UnixNano())
				} else {
					accelSettling.Store(0)
				}
				timer.Reset(next)
			}
		}()
		return func() { close(stop); f.Close() }, nil
	}
	return nil, fmt.Errorf("no device matching %q", nameFragment)
}

// accelDir classifies a gravity reading: 0..3 for +x, -x, +y, -y pointing
// down, or -1 when the device is too flat or too diagonal to call.
func accelDir(x, y, z int) int {
	iabs := func(n int) int {
		if n < 0 {
			return -n
		}
		return n
	}
	ax, ay, az := iabs(x), iabs(y), iabs(z)
	big, small, dir := ax, ay, 0
	if x < 0 {
		dir = 1
	}
	if ay > ax {
		big, small, dir = ay, ax, 2
		if y < 0 {
			dir = 3
		}
	}
	// tilted up at least ~30 degrees from flat, and clearly one way
	if big*10 < az*6 || big*10 < small*17 {
		return -1
	}
	return dir
}
