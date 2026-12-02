//go:build linux && !sim

package main

import (
	"image"
	"log"
	"os"
	"path/filepath"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Odyssey: "watching it on the platform it was meant for" — plays a clip of
// The Odyssey, badly, on an e-ink colour panel. Frames are pre-extracted by
// prep.sh into a raw RGB24 blob (no video codec on-device); the kit's GCC16
// colour waveform (RefreshColor, partial — no per-frame flash, ghosts instead;
// ~unverified paint time) is the only path to colour on this hardware, so this
// is a slow, ghosty slideshow by construction, not a bug.

type handler struct {
	rt     *kit.Runtime
	p      *Player
	origFL int
	hadFL  bool
}

func (h *handler) Start() {
	// The Kaleido colour filter array is physically dim on its own; cranking
	// the frontlight makes a real difference to how readable the colour is.
	// Restored to whatever it was on exit — suspend/wake already saves and
	// restores around itself (kit/power_linux.go), so this only needs to
	// handle the awake-the-whole-time case.
	if fl, ok := kit.FrontlightPercent(); ok {
		h.origFL, h.hadFL = fl, true
	}
	kit.SetFrontlight(h.rt.Cfg.Int("frontlight_pct", 100))

	kit.FillRect(h.rt.Canvas(), h.rt.Bounds(), kit.BLACK)
	h.p.Seek(h.rt.Canvas(), 0) // draw frame 0 into the canvas; refreshed below
	// One full-CANVAS flash (not just the video rect) — this is what actually
	// paints the letterbox bars black on the panel. Refresh-ing only the video
	// rect (as every frame after this does) never touches the bars, so
	// whatever was on screen before launch (the Nickel home page) stays
	// showing there forever.
	h.rt.RefreshAll(kit.RefreshColorFull)
	h.p.Play()
}

func (h *handler) Touch(t kit.Touch) {
	if t.Kind != kit.TouchDown {
		return
	}
	h.p.TogglePlay()
}

func (h *handler) Key(code int) {
	jump := h.rt.Cfg.Int("fps", 2) // ~1 second of stored frames per press
	switch code {
	case kit.KeyPageForward:
		if r, ok := h.p.Seek(h.rt.Canvas(), jump); ok {
			h.rt.Refresh(r, kit.RefreshColor)
		}
	case kit.KeyPageBack:
		if r, ok := h.p.Seek(h.rt.Canvas(), -jump); ok {
			h.rt.Refresh(r, kit.RefreshColor)
		}
	}
}

func (h *handler) Step() {
	if r, ok := h.p.Step(h.rt.Canvas()); ok {
		h.rt.Refresh(r, kit.RefreshColor)
	}
}

func (h *handler) SleepScreen(c *image.RGBA) {
	DrawSplash(c, h.rt.Bounds(), "Odyssey sleeps", "press power or open the cover to wake")
}

func (h *handler) ExitScreen(c *image.RGBA) {
	if h.hadFL {
		kit.SetFrontlight(h.origFL)
	}
	DrawSplash(c, h.rt.Bounds(), "Odyssey closed", "the Kobo home returns in a moment")
}

func main() {
	base := "/mnt/onboard/.adds/odyssey"
	if len(os.Args) > 1 {
		base = os.Args[1]
	}
	cfgPath := filepath.Join(base, "config.cfg")
	cfg := kit.LoadConfig(cfgPath)
	kit.Run(cfg, base, func(rt *kit.Runtime) kit.Handler {
		// Logged here (not in main, before kit.Run) because kit.Run only
		// redirects the `log` package to log.log partway through its own
		// setup — anything logged earlier goes to the process's default
		// stderr, which may or may not land in the same file depending on
		// how run.sh's redirection and the FAT append semantics interact.
		w := rt.Cfg.Int("frame_w", 1264)
		h := rt.Cfg.Int("frame_h", 632)
		frames := rt.Cfg.Int("frame_count", 30)
		paintMs := rt.Cfg.Int("color_paint_ms", 900)
		log.Printf("odyssey: config path=%s rot=%d frame_w=%d frame_h=%d frame_count=%d color_paint_ms=%d canvas=%v",
			cfgPath, rt.Cfg.Rot, w, h, frames, paintMs, rt.Bounds())
		p, err := OpenPlayer(filepath.Join(base, "odyssey.rgb"), w, h, frames, paintMs, rt.Bounds())
		if err != nil {
			log.Fatalf("odyssey: %v", err)
		}
		return &handler{rt: rt, p: p}
	})
}
