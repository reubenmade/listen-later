#!/bin/sh
# Build + copy Odyssey to a USB-connected Kobo. The Nickel-takeover scripts are
# generated from the shared kit templates (kit/scripts/*.tmpl), same as every
# other experiment. Also ships the (large, ~65MB) pre-extracted frame blob —
# run prep.sh first if assets/odyssey.rgb doesn't exist yet.
set -eu

# Stop macOS from littering the FAT card with AppleDouble ._foo sidecar files —
# on this vfat driver they can collide with the real file's short name and get
# read INSTEAD of it (silently: os.Open succeeds, config parses as empty, every
# setting falls back to defaults). Cost a whole debugging round-trip once.
export COPYFILE_DISABLE=1

APP=odyssey
KOBO="${1:-/Volumes/KOBOeReader}"
HERE="$(cd "$(dirname "$0")" && pwd)"
KIT="$HERE/../../kit"

if [ ! -d "$KOBO/.kobo" ]; then
    echo "error: no Kobo found at $KOBO (plugged in + tapped Connect?)" >&2
    exit 1
fi

if [ ! -f "$HERE/assets/odyssey.rgb" ]; then
    echo "error: assets/odyssey.rgb missing — run ./prep.sh first" >&2
    exit 1
fi

echo "building $APP (arm)…"
cd "$HERE"
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o build/$APP .

mkdir -p build
sed "s/@APP@/$APP/g" "$KIT/scripts/run.sh.tmpl" > build/run.sh
sed "s/@APP@/$APP/g" "$KIT/scripts/restart-nickel.sh.tmpl" > build/restart-nickel.sh

DEST="$KOBO/.adds/$APP"
mkdir -p "$DEST"
cp build/$APP "$DEST/$APP"
cp build/run.sh "$DEST/run.sh"
cp build/restart-nickel.sh "$DEST/restart-nickel.sh"
chmod +x "$DEST/$APP" "$DEST/run.sh" "$DEST/restart-nickel.sh"
[ -f "$DEST/config.cfg" ] || cp config.txt.example "$DEST/config.cfg"

echo "copying frame data (~$(du -h assets/odyssey.rgb | cut -f1))…"
cp assets/odyssey.rgb "$DEST/odyssey.rgb"

mkdir -p "$KOBO/.adds/nm"
cp "$HERE/nm-$APP" "$KOBO/.adds/nm/$APP"

echo "deployed to $DEST"
echo "eject with: diskutil eject '$KOBO'"
echo "wait ~30s (Nickel is mid content-import), then: NickelMenu -> 'Odyssey'"
