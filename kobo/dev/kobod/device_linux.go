//go:build linux

package main

import (
	"bufio"
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// ensurePTS mounts devpts if the firmware hasn't (stock Kobo doesn't until
// something asks) — without it no interactive shell gets a terminal.
func ensurePTS() {
	if data, err := os.ReadFile("/proc/mounts"); err == nil && strings.Contains(string(data), " /dev/pts ") {
		return
	}
	os.MkdirAll("/dev/pts", 0o755)
	if err := syscall.Mount("devpts", "/dev/pts", "devpts", 0, "gid=5,mode=620"); err != nil {
		if err = syscall.Mount("devpts", "/dev/pts", "devpts", 0, ""); err != nil {
			log.Printf("devpts mount: %v (interactive shells may fail; exec still works)", err)
			return
		}
	}
	log.Printf("mounted devpts")
}

// shotCmd dumps the framebuffer as a PNG on stdout. The fb holds exactly what
// the last app blit put there, so this is "what is on the e-ink" (minus
// ghosting) — a remote eye for debugging without touching the device.
func shotCmd(args []string) {
	fs := flag.NewFlagSet("shot", flag.ExitOnError)
	rot := fs.Int("rot", 0, "rotate output clockwise by N*90 degrees")
	fs.Parse(args)

	fd, err := syscall.Open("/dev/fb0", syscall.O_RDONLY, 0)
	if err != nil {
		fatal("open /dev/fb0: %v", err)
	}
	var vinfo [40]uint32
	var finfo [17]uint32
	if err := ioctl(fd, 0x4600, unsafe.Pointer(&vinfo[0])); err != nil {
		fatal("FBIOGET_VSCREENINFO: %v", err)
	}
	if err := ioctl(fd, 0x4602, unsafe.Pointer(&finfo[0])); err != nil {
		fatal("FBIOGET_FSCREENINFO: %v", err)
	}
	w, h, bpp, stride := int(vinfo[0]), int(vinfo[1]), int(vinfo[6]), int(finfo[11])
	if bpp != 32 || w <= 0 || h <= 0 || stride < w*4 {
		fatal("unsupported fb: %dx%d bpp=%d stride=%d", w, h, bpp, stride)
	}
	// Channel order from the fb's own bitfield offsets (hwtcon is RGBA, the
	// older NXP boards BGRA).
	ro, go_, bo := int(vinfo[8])/8, int(vinfo[11])/8, int(vinfo[14])/8
	raw := make([]byte, stride*h)
	for off := 0; off < len(raw); {
		n, err := syscall.Pread(fd, raw[off:], int64(off))
		if n <= 0 || err != nil {
			fatal("read fb at %d: %v", off, err)
		}
		off += n
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		src := raw[y*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			dst[x*4+0] = src[x*4+ro]
			dst[x*4+1] = src[x*4+go_]
			dst[x*4+2] = src[x*4+bo]
			dst[x*4+3] = 0xff
		}
	}
	var out image.Image = img
	for i := 0; i < ((*rot%4)+4)%4; i++ {
		out = rot90(out.(*image.NRGBA))
	}
	bw := bufio.NewWriterSize(os.Stdout, 1<<20)
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(bw, out); err != nil {
		fatal("png: %v", err)
	}
	bw.Flush()
}

func rot90(src *image.NRGBA) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.SetNRGBA(b.Dy()-1-y, x, src.NRGBAAt(x, y))
		}
	}
	return dst
}

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "kobod: "+format+"\n", a...)
	os.Exit(1)
}

// keyheldCmd exits 0 if any of the given key codes is physically down right
// now on the gpio-keys device (page buttons). boot.sh uses it as the "hold a
// button to boot stock Kobo" escape hatch. Any error = "not held".
func keyheldCmd(args []string) {
	matches, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, m := range matches {
		name, _ := os.ReadFile(m)
		if !strings.Contains(strings.ToLower(string(name)), "gpio-keys") {
			continue
		}
		ev := filepath.Base(filepath.Dir(filepath.Dir(m)))
		fd, err := syscall.Open("/dev/input/"+ev, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		var bits [96]byte // KEY_MAX/8+1
		// EVIOCGKEY(len) = _IOC(_IOC_READ, 'E', 0x18, len)
		req := uintptr(uint32(2)<<30 | uint32(len(bits))<<16 | 'E'<<8 | 0x18)
		if err := ioctl(fd, req, unsafe.Pointer(&bits[0])); err != nil {
			continue
		}
		for _, a := range args {
			code, err := strconv.Atoi(a)
			if err != nil || code < 0 || code/8 >= len(bits) {
				continue
			}
			if bits[code/8]&(1<<(uint(code)%8)) != 0 {
				fmt.Println(code)
				os.Exit(0)
			}
		}
	}
	os.Exit(1)
}
