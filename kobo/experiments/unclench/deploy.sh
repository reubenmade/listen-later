#!/bin/sh
# Build + copy How to Unclench to a USB-connected Kobo. The Nickel-takeover
# scripts are generated from the shared kit templates (kit/scripts/*.tmpl).
# Assets (doc.json + images, ~4MB) are copied every time; run `go run ./prep`
# first if the essay content needs regenerating.
set -eu

APP=unclench
KOBO="${1:-/Volumes/KOBOeReader}"
HERE="$(cd "$(dirname "$0")" && pwd)"
KIT="$HERE/../../kit"

if [ ! -d "$KOBO/.kobo" ]; then
    echo "error: no Kobo found at $KOBO (plugged in + tapped Connect?)" >&2
    exit 1
fi
if [ ! -f "$HERE/assets/doc.json" ]; then
    echo "error: assets/doc.json missing — run: go run ./prep" >&2
    exit 1
fi

echo "building $APP (arm)…"
cd "$HERE"
mkdir -p build
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o build/$APP .

sed "s/@APP@/$APP/g" "$KIT/scripts/run.sh.tmpl" > build/run.sh
sed "s/@APP@/$APP/g" "$KIT/scripts/restart-nickel.sh.tmpl" > build/restart-nickel.sh

DEST="$KOBO/.adds/$APP"
mkdir -p "$DEST/assets/img"
cp build/$APP "$DEST/$APP"
cp build/run.sh "$DEST/run.sh"
cp build/restart-nickel.sh "$DEST/restart-nickel.sh"
chmod +x "$DEST/$APP" "$DEST/run.sh" "$DEST/restart-nickel.sh"
cp assets/doc.json "$DEST/assets/doc.json"
# Clear stale assets first: a file left behind under an importable extension
# (.jpg) gets picked up by Nickel's scan and shows up as a book.
rm -f "$DEST/assets/img/"*
cp assets/img/*.dat "$DEST/assets/img/"
# Don't clobber an existing (possibly calibrated) config, or reading state.
[ -f "$DEST/config.cfg" ] || cp config.txt.example "$DEST/config.cfg"

mkdir -p "$KOBO/.adds/nm"
cp "$HERE/nm-$APP" "$KOBO/.adds/nm/$APP"

echo "deployed to $DEST"
echo "eject with: diskutil eject '$KOBO'"
echo "wait ~30s (Nickel is mid content-import), then: NickelMenu -> 'How to Unclench'"
