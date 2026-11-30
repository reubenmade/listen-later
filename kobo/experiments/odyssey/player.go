package main

import (
	"fmt"
	"image"
	"os"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Player decodes a flat RGB24 frame sequence (no codec — see prep.sh) and
// blits it into a fixed letterboxed rect on the panel, paced to the colour
// waveform's paint time rather than the source frame rate. GCC16 (the colour
// waveform) is always a full-screen flash and its real paint time is
// unverified — ColorPaintMs is a starting guess to tune on-device (watch
// log.log timestamps between "update sent" lines).
type Player struct {
	f          *os.File
	frameSize  int
	frameCount int
	w, h       int
	rect       image.Rectangle // where the video sits on the (bigger) canvas
	row        []byte          // one decoded RGB24 row, reused

	idx        int
	playing    bool
	lastPaint  time.Time
	paintEvery time.Duration
}

// OpenPlayer opens the raw frame file and centres a w×h video rect inside
// canvas bounds (letterboxed — the source is landscape, the panel portrait).
func OpenPlayer(path string, w, h, frameCount int, paintMs int, canvasBounds image.Rectangle) (*Player, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	frameSize := w * h * 3
	if fi, err := f.Stat(); err == nil {
		want := int64(frameSize) * int64(frameCount)
		if fi.Size() < want {
			return nil, fmt.Errorf("%s is %d bytes, want >= %d (w=%d h=%d frames=%d) — re-run prep.sh?", path, fi.Size(), want, w, h, frameCount)
		}
	}
	x0 := canvasBounds.Min.X + (canvasBounds.Dx()-w)/2
	y0 := canvasBounds.Min.Y + (canvasBounds.Dy()-h)/2
	return &Player{
		f:          f,
		frameSize:  frameSize,
		frameCount: frameCount,
		w:          w,
		h:          h,
		rect:       image.Rect(x0, y0, x0+w, y0+h),
		row:        make([]byte, w*3),
		paintEvery: time.Duration(paintMs) * time.Millisecond,
	}, nil
}

func (p *Player) Close() { p.f.Close() }

func (p *Player) Rect() image.Rectangle { return p.rect }

func (p *Player) Play()  { p.playing = true }
func (p *Player) Pause() { p.playing = false }
func (p *Player) TogglePlay() {
	p.playing = !p.playing
}
func (p *Player) Playing() bool { return p.playing }
func (p *Player) AtEnd() bool   { return p.idx >= p.frameCount }

// drawFrame reads frame idx and blits it into canvas at p.rect.
func (p *Player) drawFrame(canvas *image.RGBA, idx int) error {
	if idx < 0 || idx >= p.frameCount {
		return fmt.Errorf("frame %d out of range [0,%d)", idx, p.frameCount)
	}
	if _, err := p.f.Seek(int64(idx)*int64(p.frameSize), 0); err != nil {
		return err
	}
	for y := 0; y < p.h; y++ {
		if _, err := readFull(p.f, p.row); err != nil {
			return err
		}
		di := canvas.PixOffset(p.rect.Min.X, p.rect.Min.Y+y)
		si := 0
		for x := 0; x < p.w; x++ {
			canvas.Pix[di], canvas.Pix[di+1], canvas.Pix[di+2], canvas.Pix[di+3] =
				p.row[si], p.row[si+1], p.row[si+2], 0xff
			di += 4
			si += 3
		}
	}
	return nil
}

func readFull(f *os.File, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := f.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// Step draws the next frame if it's playing and the pacing window has
// elapsed. Returns the rect to refresh and true if a frame was drawn.
func (p *Player) Step(canvas *image.RGBA) (image.Rectangle, bool) {
	if !p.playing || p.AtEnd() {
		return image.Rectangle{}, false
	}
	if !p.lastPaint.IsZero() && time.Since(p.lastPaint) < p.paintEvery {
		return image.Rectangle{}, false
	}
	if err := p.drawFrame(canvas, p.idx); err != nil {
		p.playing = false
		return image.Rectangle{}, false
	}
	p.idx++
	p.lastPaint = time.Now()
	if p.AtEnd() {
		p.playing = false
	}
	return p.rect, true
}

// Seek pauses and immediately draws the frame at idx+delta (clamped) — for
// page-button scrubbing. Resets the pacing clock so autoplay, if resumed,
// doesn't treat the manual jump as overdue and burst-issue updates.
func (p *Player) Seek(canvas *image.RGBA, delta int) (image.Rectangle, bool) {
	p.playing = false
	target := kit.Clamp(p.idx+delta, 0, p.frameCount-1)
	if err := p.drawFrame(canvas, target); err != nil {
		return image.Rectangle{}, false
	}
	p.idx = target + 1 // next Step (if resumed) continues past the frame just shown
	p.lastPaint = time.Now()
	return p.rect, true
}
