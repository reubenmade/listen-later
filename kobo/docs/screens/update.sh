#!/bin/sh
# Regenerate the curated Kobo screenshots referenced from FEATURES.md.
#
#   docs/screens/update.sh
#
# Builds the simulator (app/ is its own Go module), runs its scripted scenario
# into a temporary directory, and copies exactly the screens listed below here,
# downscaled to 632 px wide (half the 1264 x 1680 panel) to keep the repository
# small. The simulator numbers its snapshots in order (NN-name.png); the
# numbers move whenever the scenario changes, so screens are matched by name.
#
# Always the simulator's own sample library and feed: KOBO_LIBRARY is unset so
# a copy of the real (private) library can never end up in these images.
set -eu

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

cd "$ROOT/app"
go build -tags sim -o build/ll-sim .
env -u KOBO_LIBRARY ./build/ll-sim "$OUT/simout" >"$OUT/sim.log" 2>&1 || {
    cat "$OUT/sim.log" >&2
    exit 1
}
if grep -q "sim: FAIL" "$OUT/sim.log"; then
    grep "sim: FAIL" "$OUT/sim.log" >&2
fi

# simulator snapshot name -> committed file name
SHOTS="
summary:home-feed
summary-p2:home-feed-p2
summary-few:home-feed-quiet
summary-habit:home-feed-habit
stats:stats
stats-goal-done:stats-goal-done
stats-p2:stats-long-view
summary-stats-empty:stats-band-empty
index-cover:queue-desk
paper-clock-running:paper-clock
paper-find-typed:paper-find
paper-para-note:paper-paragraph
paper-check:paper-page-numbers
groups-length:queue-groups-length
groups-threads:queue-threads-uncatalogued
group-list:queue-group-list
index-p1:queue-everything
article-p1:reader-page
doc-menu:reader-doc-menu
layout-panel:reader-layout
layout-bionic:reader-layout-bionic
reader-bionic:reader-bionic
agent-note:reader-agent-note
article-margin-ink:reader-annotations
note-empty:note-empty
note-typing:note-text-ink-keys
sleep:sleep-screen
footnote:reader-footnote
index-shortest:queue-sorted
article-finger-highlight:reader-finger-highlight
scratchpad:scratchpad
keys-small-right:keys-half-width
lookup-card:reader-lookup
lookup-wikipedia:reader-lookup-wikipedia
note-lookup-control:note-lookup
reflect:reader-reflect
builder:builder-threads
builder-thread:builder-thread
battery:battery
battery-landscape:battery-landscape
instants-page:instants-page
instants-empty:instants-empty
instant-prompt:instant-prompt
instant-note-back:instant-note-back
reactive-page1:reactive-page
reactive-page3:reactive-charts
reactive-scrubbed:reactive-scrubbed
reactive-slider:reactive-slider
"

missing=0
for pair in $SHOTS; do
    src="${pair%%:*}"
    dst="${pair##*:}"
    # exactly one NN-<src>.png is expected
    # (two or three digits: the scenario passed 99 snapshots on 2026-12-03)
    file="$(ls "$OUT/simout" | grep -E "^[0-9]+-$src\.png\$" | head -n 1 || true)"
    [ -n "$file" ] && file="$OUT/simout/$file"
    if [ -z "$file" ]; then
        echo "missing simulator snapshot: $src (did the scenario in app/main_sim.go change?)" >&2
        missing=1
        continue
    fi
    sips --resampleWidth 632 "$file" --out "$HERE/$dst.png" >/dev/null
    echo "docs/screens/$dst.png  <-  $(basename "$file")"
done
exit $missing
