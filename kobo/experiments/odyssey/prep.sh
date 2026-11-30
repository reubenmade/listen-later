#!/bin/sh
# Extracts a clip from ../../oddessy.mp4 into a raw RGB24 frame sequence the
# device player reads directly (no codec on-device — the Kobo just decodes a
# flat array of pixels). Re-run after tweaking START/DUR/FPS, then update the
# matching defaults in config.txt.example.
set -eu

HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="${1:-$HERE/../../oddessy.mp4}"
OUT="$HERE/assets/odyssey.rgb"

START=56   # seconds — the recognisable bit
DUR=15     # seconds
FPS=2      # stored frame rate; playback paces to the panel, not this
# Landscape: the app rotates 90 degrees (config.cfg `rot`), so the logical
# canvas is 1680x1264 (native fb is 1264x1680 portrait, rotated). Full logical
# width -> the source's 2:1 aspect gives 1680x840, letterboxed top/bottom.
W=1680
H=840
# The Kaleido colour filter array eats a lot of brightness/contrast on its own
# (this is a physically dim panel), and this clip is a dark firelit scene to
# begin with — grade it aggressively brighter/punchier so anything reads once
# it's actually on the panel. Tune by eye against the sim PNGs; these are
# starting guesses, not measured against real hardware.
EQ="contrast=1.35:brightness=0.10:gamma=1.5:saturation=1.6"

[ -f "$SRC" ] || { echo "error: no source video at $SRC" >&2; exit 1; }

ffmpeg -y -i "$SRC" -ss "$START" -t "$DUR" \
    -vf "fps=$FPS,scale=${W}:${H}:flags=lanczos,eq=$EQ,format=rgb24" \
    -f rawvideo -pix_fmt rgb24 "$OUT"

FRAMES=$(( $(stat -f%z "$OUT" 2>/dev/null || stat -c%s "$OUT") / (W * H * 3) ))
echo "wrote $OUT: ${W}x${H}, $FRAMES frames @ ${FPS}fps"
echo "set these in config.txt.example / player defaults: frame_w=$W frame_h=$H frame_count=$FRAMES fps=$FPS"
