#!/bin/sh
# session.sh [APP] [--boot] — the reubenOS app supervisor. One script for every
# way an app session starts:
#   boot        boot.sh, Nickel never started          (session.sh APP --boot)
#   NickelMenu  "reubenOS" entry, takes over from Nickel
#   dev         ./dev/dev run APP over ssh
#
# Taking over from a live Nickel follows kit/scripts/run.sh.tmpl step for step
# (KEEP THEM IN SYNC — every line is a FIELD-NOTES.md lesson). Once Nickel is
# gone it stays gone: relaunching is swap-binary + exec, well under a second.
#
#   /tmp/reubenos/session.pid  this supervisor
#   /tmp/reubenos/app          app currently running      app.pid  its pid
#   /tmp/reubenos/next         "relaunch this app when the current one exits"
#                              (written by ./dev/dev run before it signals)
#
# How a session ends -> Nickel starts (nickel.sh):
#   - the app exits 0 (its own "switch to Kobo", corner-exit, computer plugged in)
#   - the app crashes within 30s of launch, or 3 times in a session
# A crash after 30s of healthy running just relaunches the app.
R=/usr/local/reubenos
S=/tmp/reubenos
ADDS=/mnt/onboard/.adds
APP="${1:-$(cat "$R/app" 2>/dev/null)}"
MODE="${2:-}"
mkdir -p "$S" "$ADDS/reubenos"
LOG="$ADDS/reubenos/session.log"
say() { echo "$(date '+%F %T') $*" >> "$LOG"; }

# Boot sessions also trace each step to the rootfs, synced: if something here
# resets the device, the FAT-side session log dies with it.
tr_() { [ -n "${ROS_TRACE:-}" ] && { echo "$(date '+%T') session: $*" >> "$ROS_TRACE"; sync; }; return 0; }
[ "$MODE" = "--boot" ] && export ROS_TRACE="$R/boot.log"

[ -n "$APP" ] || { say "no app given and $R/app empty"; exit 1; }
if [ -f "$S/session.pid" ] && kill -0 "$(cat "$S/session.pid")" 2>/dev/null; then
    say "session already running; ignoring start of $APP"
    exit 0
fi
echo $$ > "$S/session.pid"
[ -f "$LOG" ] && tail -n 400 "$LOG" > "$S/session.log.t" && cat "$S/session.log.t" > "$LOG"
say "---- session start ($APP${MODE:+ $MODE}) ----"

if pkill -0 nickel 2>/dev/null; then
    # Capture Nickel's environment before killing it (see nickel.sh). The copy
    # boot.sh saved from rcS wins if it exists.
    if [ ! -s "$S/nickel.env" ]; then
        tr '\0' '\n' < "/proc/$(pidof nickel | cut -d' ' -f1)/environ" |
            sed -n "s/'/'\\\\''/g; s/^\([A-Za-z_][A-Za-z0-9_]*\)=\(.*\)$/export \1='\2'/p" > "$S/nickel.env"
    fi

    t=0
    while [ -e /usr/local/Kobo/imageformats/libnm.so.failsafe ]; do
        t=$((t + 1))
        [ "$t" -ge 30 ] && break
        sleep 1
    done
    [ "$t" -gt 0 ] && say "waited ${t}s for NickelMenu failsafe"

    killall -q -TERM nickel hindenburg sickel fickel strickel fontickel adobehost foxitpdf iink bluealsa bluetoothd fmon nanoclock.lua 2>/dev/null

    t=0
    while pkill -0 nickel 2>/dev/null; do
        t=$((t + 1))
        [ "$t" -ge 20 ] && break
        usleep 250000
    done
    say "nickel gone (waited $((t * 250))ms)"
fi

# The status LED's kernel default trigger is "timer" — it blinks forever.
# Nickel normally takes it over; without Nickel that is our job. Lit while
# charging or full, dark otherwise (what you'd expect of a charge light).
LED=/sys/class/leds/LED
if [ -w "$LED/trigger" ]; then
    echo bd71827_bat-charging-or-full > "$LED/trigger" 2>/dev/null || echo none > "$LED/trigger"
fi

# At boot rcS left its spinner looping on the panel; nothing else will stop it.
if [ "$MODE" = "--boot" ]; then
    tr_ "stopping boot animation"
    killall -q on-animator.sh 2>/dev/null
    usleep 300000
fi

# Wi-Fi in the background: the app paints first, the radio takes seconds.
# ROS_WIFI_DELAY (seconds) exists to bisect boot problems: app first, radio later.
( sleep "${ROS_WIFI_DELAY:-0}"; /bin/sh "$R/wifi.sh" >> "$LOG" 2>&1 ) &
echo $! > "$S/wifi.pid"

crashes=0
while :; do
    BASE="$ADDS/$APP"
    # Swap in a pushed build (dev push only ever leaves a verified, synced
    # .new), keeping the build it replaces for the rollback below.
    swapped=0
    if [ -f "$BASE/$APP.new" ]; then
        [ -f "$BASE/$APP" ] && mv -f "$BASE/$APP" "$BASE/$APP.prev"
        mv -f "$BASE/$APP.new" "$BASE/$APP"
        swapped=1
        sync &
    fi
    chmod +x "$BASE/$APP" 2>/dev/null
    rm -f "$S/next"
    echo "$APP" > "$S/app"
    say "launching $APP"
    tr_ "launching $APP"
    t0=$(date +%s)
    REUBENOS=1 "$BASE/$APP" "$BASE" >> "$BASE/log.log" 2>&1 &
    pid=$!
    echo $pid > "$S/app.pid"
    # Survived a minute = healthy: clear the boot crash-loop counter.
    ( sleep 60; kill -0 $pid 2>/dev/null && rm -f "$R/boot-attempts" ) &
    wait $pid
    rc=$?
    ran=$(($(date +%s) - t0))
    rm -f "$S/app.pid"
    say "$APP exited rc=$rc after ${ran}s"
    tr_ "$APP exited rc=$rc after ${ran}s"
    if [ -f "$S/next" ]; then
        APP="$(cat "$S/next")"
        continue
    fi
    if [ "$rc" -eq 0 ]; then
        rm -f "$R/boot-attempts" # a deliberate exit is not a failed boot
        break
    fi
    # A build that dies within 5s of being swapped in never worked: put the
    # previous one back instead of handing the device to Nickel.
    if [ "$swapped" = 1 ] && [ "$ran" -lt 5 ] && [ -f "$BASE/$APP.prev" ]; then
        say "new build crashed at launch (rc=$rc) — rolling back to the previous build"
        tr_ "rollback to previous build"
        mv -f "$BASE/$APP" "$BASE/$APP.bad"
        mv -f "$BASE/$APP.prev" "$BASE/$APP"
        sync
        continue
    fi
    crashes=$((crashes + 1))
    if [ "$ran" -ge 30 ] && [ "$crashes" -lt 3 ]; then
        say "crash #$crashes after a healthy run — relaunching"
        continue
    fi
    say "crash #$crashes (ran ${ran}s) — giving the device back to Nickel"
    break
done

rm -f "$S/session.pid" "$S/app" "$S/next"
say "session over - starting nickel"
sync
exec /bin/sh "$R/nickel.sh" >> "$LOG" 2>&1
