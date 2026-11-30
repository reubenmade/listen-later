//go:build linux && !sim

package kit

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// FB drives the Kobo e-ink framebuffer directly. The app draws into a logical
// portrait RGBA canvas; Refresh converts to the panel's native pixel
// format/rotation and issues a SEND_UPDATE ioctl telling the driver which
// region to refresh and with which waveform. See FIELD-NOTES.md for how these
// ioctls were reverse-engineered.

const (
	fbioGetVScreenInfo = 0x4600
	fbioGetFScreenInfo = 0x4602

	updateModePartial = 0x0
	updateModeFull    = 0x1
	wfModeDU          = 1
	wfModeGC16        = 2
	// The update flags carry a colour-rendering mode in bits 8-14 (Kobo's
	// kernel, hwtcon_fb.h): 6 = "eink color enhance gain=2", stronger than the
	// panel default (1). Used with the colour waveform for pictures.
	hwtconFlagCFAG2 = 6 << 8
	wfModeGCC16     = 10 // colour waveform (Kaleido panel) — always FULL, see FIELD-NOTES.md
	wfModeAuto      = 257
	tempUseAmbient  = 0x1000

	// _IOW('F', 0x2E, struct) — struct size is encoded in the request number.
	mxcfbSendUpdateV1 = 0x4044462E // 68-byte v1_ntx (older NXP)
	mxcfbSendUpdateV2 = 0x4048462E // 72-byte v2 (NXP Mark 7+)

	// MediaTek "hwtcon" driver (Libra Colour & Mark 13+): same 'F' 0x2E command
	// but a 36-byte hwtcon_update_data struct. mxcfb callers get a baffling
	// EINTR forever on this driver — the struct size is the whole difference.
	hwtconSendUpdate  = 0x4024462E
	hwtconWfA2        = 6
	hwtconFlagForceA2 = 0x10 // HWTCON_FLAG_FORCE_A2_OUTPUT — the pen path
)

type FB struct {
	fd       int
	mem      []byte
	fbW      int // native
	fbH      int
	bpp      int
	stride   int
	rot      int // logical->native rotation (0..3)
	base     int // the rotation the app starts in ("upright"); rot = base + turn
	canvas   *image.RGBA
	marker   uint32
	useV1    bool
	isHwtcon bool
}

// OpenFB opens /dev/fb0 and prepares a logical portrait canvas.
func OpenFB(cfg Config) (*FB, error) {
	fd, err := syscall.Open("/dev/fb0", syscall.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/fb0: %w", err)
	}
	var vinfo [40]uint32
	if err := ioctl(fd, fbioGetVScreenInfo, unsafe.Pointer(&vinfo[0])); err != nil {
		return nil, fmt.Errorf("FBIOGET_VSCREENINFO: %w", err)
	}
	var finfo [17]uint32 // 68 bytes covers up to line_length (offset 44)
	if err := ioctl(fd, fbioGetFScreenInfo, unsafe.Pointer(&finfo[0])); err != nil {
		return nil, fmt.Errorf("FBIOGET_FSCREENINFO: %w", err)
	}
	// fb id string is the first 16 bytes of the fixed info.
	idBytes := (*[16]byte)(unsafe.Pointer(&finfo[0]))[:]
	fbID := string(idBytes)
	for i := 0; i < len(fbID); i++ {
		if fbID[i] == 0 {
			fbID = fbID[:i]
			break
		}
	}
	f := &FB{
		fd:       fd,
		fbW:      int(vinfo[0]),
		fbH:      int(vinfo[1]),
		bpp:      int(vinfo[6]),
		stride:   int(finfo[11]), // line_length at byte offset 44
		isHwtcon: fbID == "hwtcon",
	}
	smemLen := int(finfo[5]) // smem_len at byte offset 20
	f.mem, err = syscall.Mmap(fd, 0, smemLen, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mmap fb: %w", err)
	}
	// Rotation: apps are portrait; if the native fb is landscape, rotate.
	f.rot = 0
	if f.fbW > f.fbH {
		f.rot = 3
	}
	if cfg.Rot >= 0 {
		f.rot = cfg.Rot
	}
	f.base = f.rot
	lw, lh := f.fbW, f.fbH
	if f.rot%2 == 1 {
		lw, lh = f.fbH, f.fbW
	}
	f.canvas = image.NewRGBA(image.Rect(0, 0, lw, lh))
	log.Printf("fb: id=%q hwtcon=%v native %dx%d bpp=%d stride=%d app_rot=%d logical=%dx%d smem=%d",
		fbID, f.isHwtcon, f.fbW, f.fbH, f.bpp, f.stride, f.rot, lw, lh, smemLen)
	return f, nil
}

func (f *FB) Bounds() image.Rectangle { return f.canvas.Bounds() }
func (f *FB) Canvas() *image.RGBA     { return f.canvas }
func (f *FB) Close() {
	syscall.Munmap(f.mem)
	syscall.Close(f.fd)
}

// BaseSize is the size of the upright canvas, whatever the current turn. The
// touch reader is calibrated against this.
func (f *FB) BaseSize() (int, int) {
	if f.base%2 == 1 {
		return f.fbH, f.fbW
	}
	return f.fbW, f.fbH
}

// Turn is how many quarter-turns the canvas is rotated from upright (0..3).
func (f *FB) Turn() int { return (f.rot - f.base + 4) % 4 }

// SetTurn rotates the logical canvas by quarter-turns from upright. The
// canvas is replaced (and its size swaps on odd turns): the caller repaints.
func (f *FB) SetTurn(k int) {
	k = ((k % 4) + 4) % 4
	if k == f.Turn() {
		return
	}
	f.rot = (f.base + k) % 4
	lw, lh := f.fbW, f.fbH
	if f.rot%2 == 1 {
		lw, lh = f.fbH, f.fbW
	}
	f.canvas = image.NewRGBA(image.Rect(0, 0, lw, lh))
	log.Printf("fb: turn=%d rot=%d logical=%dx%d", k, f.rot, lw, lh)
}

// FromBase maps a point in the upright canvas (what the touch reader is
// calibrated for) to the canvas as it is turned now.
func (f *FB) FromBase(x, y int) (int, int) {
	if f.rot == f.base {
		return x, y
	}
	nx, ny := f.native(f.base, x, y)
	switch f.rot {
	case 1:
		return ny, f.fbW - 1 - nx
	case 2:
		return f.fbW - 1 - nx, f.fbH - 1 - ny
	case 3:
		return f.fbH - 1 - ny, nx
	default:
		return nx, ny
	}
}

// toNative maps a logical point to native fb coords.
func (f *FB) toNative(lx, ly int) (int, int) { return f.native(f.rot, lx, ly) }

func (f *FB) native(rot, lx, ly int) (int, int) {
	switch rot {
	case 1:
		return f.fbW - 1 - ly, lx
	case 2:
		return f.fbW - 1 - lx, f.fbH - 1 - ly
	case 3:
		return ly, f.fbH - 1 - lx
	default:
		return lx, ly
	}
}

func (f *FB) blit(r image.Rectangle) image.Rectangle {
	r = r.Intersect(f.canvas.Bounds())
	if r.Empty() {
		return r
	}
	nMin := image.Pt(1<<30, 1<<30)
	nMax := image.Pt(-1, -1)
	for ly := r.Min.Y; ly < r.Max.Y; ly++ {
		si := f.canvas.PixOffset(r.Min.X, ly)
		for lx := r.Min.X; lx < r.Max.X; lx++ {
			cr, cg, cb := f.canvas.Pix[si], f.canvas.Pix[si+1], f.canvas.Pix[si+2]
			si += 4
			nx, ny := f.toNative(lx, ly)
			if nx < nMin.X {
				nMin.X = nx
			}
			if ny < nMin.Y {
				nMin.Y = ny
			}
			if nx > nMax.X {
				nMax.X = nx
			}
			if ny > nMax.Y {
				nMax.Y = ny
			}
			off := ny*f.stride + nx*(f.bpp/8)
			switch f.bpp {
			case 8:
				f.mem[off] = uint8((299*int(cr) + 587*int(cg) + 114*int(cb)) / 1000)
			case 16:
				v := uint16(cr>>3)<<11 | uint16(cg>>2)<<5 | uint16(cb>>3)
				binary.LittleEndian.PutUint16(f.mem[off:], v)
			case 32:
				// Libra Colour panel is RGBA (per FBInk detection), not BGRA.
				f.mem[off] = cr
				f.mem[off+1] = cg
				f.mem[off+2] = cb
				f.mem[off+3] = 0xff
			}
		}
	}
	return image.Rect(nMin.X, nMin.Y, nMax.X+1, nMax.Y+1)
}

func (f *FB) Refresh(r image.Rectangle, mode RefreshMode) {
	nr := f.blit(r)
	if nr.Empty() {
		return
	}
	countRefresh(nr.Dx()*nr.Dy(), mode == RefreshFull || mode == RefreshColorFull || mode == RefreshAutoFull || mode == RefreshDUFull)
	wf, um, flags := uint32(wfModeAuto), uint32(updateModePartial), uint32(0)
	a2 := uint32(wfModeDU) // A2 waveform code; on non-hwtcon fall back to DU
	if f.isHwtcon {
		a2 = hwtconWfA2
	}
	switch mode {
	case RefreshFast:
		wf = wfModeDU
	case RefreshFull:
		wf, um = wfModeGC16, updateModeFull
	case RefreshPen:
		wf = a2
		if f.isHwtcon {
			flags = hwtconFlagForceA2
		}
	case RefreshA2:
		wf = a2
	case RefreshDUFull:
		wf, um = wfModeDU, updateModeFull
	case RefreshGC16Part:
		wf = wfModeGC16
	case RefreshAutoFull:
		wf, um = wfModeAuto, updateModeFull
	case RefreshColor:
		wf = wfModeGCC16
		if f.isHwtcon {
			flags = hwtconFlagCFAG2
		}
	case RefreshColorFull:
		wf, um = wfModeGCC16, updateModeFull
		if f.isHwtcon {
			flags = hwtconFlagCFAG2
		}
	}
	f.marker++
	f.sendUpdate(nr, wf, um, flags)
	if f.marker <= 5 {
		log.Printf("eink: update #%d sent: region=%v wf=%d mode=%d", f.marker, nr, wf, um)
	}
}

func (f *FB) sendV2(nr image.Rectangle, wf, um uint32, temp int32) error {
	var buf [18]uint32
	buf[0], buf[1], buf[2], buf[3] = uint32(nr.Min.Y), uint32(nr.Min.X), uint32(nr.Dx()), uint32(nr.Dy())
	buf[4], buf[5], buf[6] = wf, um, f.marker
	buf[7] = uint32(temp)
	return ioctl(f.fd, mxcfbSendUpdateV2, unsafe.Pointer(&buf[0]))
}

func (f *FB) sendV1(nr image.Rectangle, wf, um uint32, temp int32) error {
	var buf [17]uint32
	buf[0], buf[1], buf[2], buf[3] = uint32(nr.Min.Y), uint32(nr.Min.X), uint32(nr.Dx()), uint32(nr.Dy())
	buf[4], buf[5], buf[6] = wf, um, f.marker
	buf[7] = uint32(temp)
	return ioctl(f.fd, mxcfbSendUpdateV1, unsafe.Pointer(&buf[0]))
}

// sendHwtcon issues the MTK 36-byte hwtcon_update_data:
// region, waveform_mode, update_mode, update_marker, flags, dither_mode.
func (f *FB) sendHwtcon(nr image.Rectangle, wf, um, flags uint32) error {
	var buf [9]uint32
	buf[0], buf[1], buf[2], buf[3] = uint32(nr.Min.Y), uint32(nr.Min.X), uint32(nr.Dx()), uint32(nr.Dy())
	buf[4], buf[5], buf[6] = wf, um, f.marker
	buf[7], buf[8] = flags, 0 // flags, dither_mode
	return ioctl(f.fd, hwtconSendUpdate, unsafe.Pointer(&buf[0]))
}

func (f *FB) sendUpdate(nr image.Rectangle, wf, um, flags uint32) {
	if f.isHwtcon {
		if err := f.sendHwtcon(nr, wf, um, flags); err != nil {
			log.Printf("eink: hwtcon update failed: %v", err)
		}
		return
	}
	if !f.useV1 {
		err := f.sendV2(nr, wf, um, tempUseAmbient)
		if err == nil {
			return
		}
		if errno, ok := errnoOf(err); ok && (errno == syscall.ENOTTY || errno == syscall.EINVAL) {
			log.Printf("eink: v2 update rejected (%v), falling back to v1", err)
			f.useV1 = true
		} else {
			log.Printf("eink: v2 update failed: %v", err)
			return
		}
	}
	if err := f.sendV1(nr, wf, um, tempUseAmbient); err != nil {
		log.Printf("eink: v1 update failed too: %v", err)
	}
}

// ioctl retries on EINTR (EPD updates spend ~100ms in the kernel and get
// interrupted routinely) but with a deadline, so an interrupt storm can never
// wedge the app.
func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
		if errno == 0 {
			return nil
		}
		if errno != syscall.EINTR {
			return os.NewSyscallError("ioctl", errno)
		}
		if time.Now().After(deadline) {
			return os.NewSyscallError("ioctl (EINTR storm)", errno)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func errnoOf(err error) (syscall.Errno, bool) {
	var sysErr *os.SyscallError
	if errors.As(err, &sysErr) {
		if errno, ok := sysErr.Err.(syscall.Errno); ok {
			return errno, true
		}
	}
	return 0, false
}
