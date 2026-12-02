//go:build linux && !sim

package kit

import (
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// External keyboards. A paired Bluetooth keyboard reaches the kernel through
// uhid and shows up as one more /dev/input/eventN; so would a USB one. Nothing
// announces it, so while the app says it is worth looking (Bluetooth on) the
// input directory is scanned every couple of seconds.

// KeyStroke is one key press, already turned into what it means: text to
// insert, or a named key ("enter", "backspace", "esc", "tab", "left", "right",
// "up", "down", "pageup", "pagedown", "home", "end", "delete").
type KeyStroke struct {
	Text string
	Key  string
	Ctrl bool
}

// Keyboards is how many external keyboards are open right now.
var Keyboards atomic.Int32

var builtinInputs = []string{"gpio-keys", "elan", "kx122", "pwrkey", "touchscreen"}

// US layout: evdev key code -> plain, shifted.
var keyChars = map[uint16][2]string{
	2: {"1", "!"}, 3: {"2", "@"}, 4: {"3", "#"}, 5: {"4", "$"}, 6: {"5", "%"}, 7: {"6", "^"}, 8: {"7", "&"},
	9: {"8", "*"}, 10: {"9", "("}, 11: {"0", ")"}, 12: {"-", "_"}, 13: {"=", "+"},
	16: {"q", "Q"}, 17: {"w", "W"}, 18: {"e", "E"}, 19: {"r", "R"}, 20: {"t", "T"}, 21: {"y", "Y"}, 22: {"u", "U"},
	23: {"i", "I"}, 24: {"o", "O"}, 25: {"p", "P"}, 26: {"[", "{"}, 27: {"]", "}"},
	30: {"a", "A"}, 31: {"s", "S"}, 32: {"d", "D"}, 33: {"f", "F"}, 34: {"g", "G"}, 35: {"h", "H"}, 36: {"j", "J"},
	37: {"k", "K"}, 38: {"l", "L"}, 39: {";", ":"}, 40: {"'", "\""}, 41: {"`", "~"}, 43: {"\\", "|"},
	44: {"z", "Z"}, 45: {"x", "X"}, 46: {"c", "C"}, 47: {"v", "V"}, 48: {"b", "B"}, 49: {"n", "N"}, 50: {"m", "M"},
	51: {",", "<"}, 52: {".", ">"}, 53: {"/", "?"}, 57: {" ", " "},
}

var keyNames = map[uint16]string{
	1: "esc", 14: "backspace", 15: "tab", 28: "enter", 96: "enter", 102: "home", 103: "up", 104: "pageup",
	105: "left", 106: "right", 107: "end", 108: "down", 109: "pagedown", 111: "delete",
}

// EVIOCGBIT(EV_KEY, 96 bytes): which keys a device has.
const eviocgbitKey96 = 0x80000000 | (96 << 16) | ('E' << 8) | (0x20 + 1)

func isKeyboard(f *os.File) bool {
	var bits [96]byte
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgbitKey96, uintptr(unsafe.Pointer(&bits[0]))); e != 0 {
		return false
	}
	has := func(code int) bool { return bits[code/8]&(1<<(code%8)) != 0 }
	return has(16) && has(30) && has(57) && has(28) // q, a, space, enter
}

// WatchKeyboards opens every external keyboard that appears while active()
// is true and sends its key presses on out. It never returns.
func WatchKeyboards(active func() bool, out chan<- KeyStroke) {
	var mu sync.Mutex
	open := map[string]bool{}
	for {
		if active() {
			matches, _ := filepath.Glob("/dev/input/event*")
			for _, path := range matches {
				mu.Lock()
				seen := open[path]
				mu.Unlock()
				if seen {
					continue
				}
				f, err := os.Open(path)
				if err != nil {
					continue
				}
				name := make([]byte, 256)
				syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgname(256), uintptr(unsafe.Pointer(&name[0])))
				n := strings.TrimRight(string(name), "\x00")
				builtin := false
				for _, b := range builtinInputs {
					if strings.Contains(strings.ToLower(n), b) {
						builtin = true
					}
				}
				if builtin || !isKeyboard(f) {
					f.Close()
					continue
				}
				grab := 1
				syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocgrab, uintptr(unsafe.Pointer(&grab)))
				log.Printf("keyboard: %s (%q) connected", path, n)
				mu.Lock()
				open[path] = true
				mu.Unlock()
				Keyboards.Add(1)
				go func(path, n string, f *os.File) {
					readKeyboard(f, out)
					f.Close()
					log.Printf("keyboard: %s (%q) gone", path, n)
					Keyboards.Add(-1)
					mu.Lock()
					delete(open, path)
					mu.Unlock()
				}(path, n, f)
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func readKeyboard(f *os.File, out chan<- KeyStroke) {
	buf := make([]byte, 16*32)
	shift, ctrl, caps := 0, 0, false
	for {
		n, err := f.Read(buf)
		if err != nil {
			return
		}
		for o := 0; o+16 <= n; o += 16 {
			if binary.LittleEndian.Uint16(buf[o+8:]) != 1 { // EV_KEY
				continue
			}
			code := binary.LittleEndian.Uint16(buf[o+10:])
			val := int32(binary.LittleEndian.Uint32(buf[o+12:])) // 1 press, 0 release, 2 repeat
			switch code {
			case 42, 54:
				if val == 1 {
					shift++
				} else if val == 0 && shift > 0 {
					shift--
				}
				continue
			case 29, 97:
				if val == 1 {
					ctrl++
				} else if val == 0 && ctrl > 0 {
					ctrl--
				}
				continue
			case 58:
				if val == 1 {
					caps = !caps
				}
				continue
			}
			if val == 0 {
				continue
			}
			ks := KeyStroke{Ctrl: ctrl > 0}
			if name, ok := keyNames[code]; ok {
				ks.Key = name
			} else if ch, ok := keyChars[code]; ok {
				up := shift > 0
				if caps && len(ch[0]) == 1 && ch[0][0] >= 'a' && ch[0][0] <= 'z' {
					up = !up
				}
				ks.Text = ch[0]
				if up {
					ks.Text = ch[1]
				}
			} else {
				continue
			}
			select {
			case out <- ks:
			default: // the app is busy; drop rather than block the reader
			}
		}
	}
}
