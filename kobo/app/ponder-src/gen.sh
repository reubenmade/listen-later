#!/bin/sh
# Render the pondering cards + sticky headers to PNGs embedded in the app.
# Requires typst (brew install typst). Output size: cards 1264x1500,
# headers 1264x200 — the Libra panel is 1264x1680 at ~300ppi.
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
OUT="$HERE/../assets"
mkdir -p "$OUT"
for i in 1 2 3 4 5; do
    typst compile --ppi 300 "$HERE/card$i.typ" "$OUT/card$i.png"
    typst compile --ppi 300 "$HERE/head$i.typ" "$OUT/head$i.png"
    echo "rendered card$i + head$i"
done
