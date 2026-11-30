# Odyssey — watching it on the platform it was meant for

The "watching [movie] on the device it was clearly meant for" bit, aimed at a
Kobo Libra Colour. Plays a clip in full colour, badly, because colour on this
panel only exists via the GCC16 waveform — which is always a full-screen flash
and slow. This is a very deliberate slideshow, not a bug.

## How it works

- `prep.sh` extracts a clip from `../../oddessy.mp4` with ffmpeg: scaled to the
  full panel width (1264px — the source is 1920×960, 2:1, so it comes out
  1264×632 with no distortion), downsampled to a low stored frame rate, and
  dumped as a flat RGB24 blob (`assets/odyssey.rgb`, gitignored — it's ~65MB).
  No video codec ships on-device; the Go binary just reads raw pixel rows.
- `player.go` (`Player`) is portable (no build tags) — decodes one frame at a
  time straight into the canvas at a centred, letterboxed rect, and paces
  itself to `color_paint_ms` (config, default 900ms) rather than the source
  frame rate, so playback can't out-issue the panel and queue updates. Same
  code runs in the sim and on-device, reading the same `assets/odyssey.rgb`.
- `main_device.go` wires `Player` into `kit.Handler`: `Start` shows frame 0,
  `Step` advances playback, tap toggles play/pause, page buttons jump ~1s.
- Added `kit.RefreshColor` (kit/display.go, kit/fb_linux.go) — maps to the
  GCC16 waveform (code 10), always a full update. This is new, unverified
  territory for the kit; **watch `log.log` on first run** (marker timestamps
  between "update sent" lines) and tune `color_paint_ms` in `config.cfg` to
  match reality.

## Build & verify off-device (do this first)

```
./prep.sh                                       # writes assets/odyssey.rgb
go build -tags sim -o build/odyssey-sim .
./build/odyssey-sim simout                      # writes PNG snapshots
```

`simout/` shows the first, middle, and last frame (decode + letterbox, for
real) plus the sleep/exit splashes.

## Deploy

Plug in the Kobo, tap Connect, then:

```
./prep.sh            # only if assets/odyssey.rgb isn't built yet
./deploy.sh
diskutil eject /Volumes/KOBOeReader
```

Wait ~30s after eject, then launch **Odyssey** from NickelMenu. The frame data
copy is the slow part (~65MB over USB), not the binary.

## Tuning the clip

Edit `START`/`DUR`/`FPS` in `prep.sh`, re-run it, then update
`frame_count`/`fps` in `config.cfg` (or `config.txt.example`) to match what
`prep.sh` prints. `frame_w`/`frame_h` only need to change if you change the
scale filter.

## Controls

- **Tap** — play/pause.
- **Page buttons** — jump ~1s of stored frames forward/back (pauses).
- **3 taps in a top corner** — exit (same as every kit experiment).
- **Power button / cover** — sleep/wake.
