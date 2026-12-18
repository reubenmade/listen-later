#!/bin/sh
# Build and run the Kobo app simulator, dumping PNG snapshots.
# Usage: kobo/dev/sim.sh [OUTDIR]   (default /tmp/simout)
# Timeout guards against scenario hangs; snapshots land in OUTDIR.
set -e
cd "$(dirname "$0")/../app"
export PATH="$HOME/workspace/tools/go/bin:$PATH"
OUT="${1:-/tmp/simout}"
go build -tags sim -o /tmp/ll-sim .
timeout 120 /tmp/ll-sim "$OUT"
echo "snapshots: $OUT"
ls "$OUT"/*.png | wc -l
