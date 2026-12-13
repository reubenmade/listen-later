#!/bin/sh
# reubenOS boot selector. Called from the patched tail of /etc/init.d/rcS in
# place of "start Nickel". Exit 0 = "I started the app, don't start Nickel";
# ANY other outcome (non-zero, missing, syntax error) falls through to the
# stock Nickel lines in rcS. Must return quickly — init is waiting on rcS.
#
# Guards, in order:
#   1. default != app            -> Nickel
#   2. app binary missing        -> Nickel
#   3. a page button is held     -> Nickel (the manual escape hatch). Tap
#      power, LET GO, then hold the page button: page button + power held
#      together from off is the Libra Colour's factory-reset combo.
#   4. 2 boots in a row where the app didn't survive 60s -> Nickel, and it
#      stays Nickel until an app session runs healthily again
#   5. trial mode (`dev os trial`): boot the app, but revert the default to
#      Nickel and reboot unless someone confirms over ssh within 150s
R=/usr/local/reubenos
S=/tmp/reubenos
ADDS=/mnt/onboard/.adds
mkdir -p "$S"

# Nickel needs rcS's environment (dbus address, NICKEL_HOME, WIFI_MODULE…).
# Save it so nickel.sh can start a correct Nickel later, from any context.
export -p > "$S/nickel.env"

say() { echo "$(date '+%F %T') boot: $*" >> "$R/boot.log"; }
# keep the log bounded (rootfs)
[ -f "$R/boot.log" ] && tail -n 200 "$R/boot.log" > "$S/boot.log.t" && cat "$S/boot.log.t" > "$R/boot.log"

# "Switch to Kobo" from an app-booted device is a reboot into Nickel, once.
if [ -f "$R/nickel-once" ]; then
    rm -f "$R/nickel-once"
    sync
    say "one-shot boot into nickel (switch to Kobo)"
    exit 1
fi

[ "$(cat "$R/default" 2>/dev/null)" = app ] || { say "default is nickel"; exit 1; }
APP="$(cat "$R/app" 2>/dev/null)"
[ -n "$APP" ] && [ -f "$ADDS/$APP/$APP" ] || { say "app '$APP' not installed -> nickel"; exit 1; }

if /usr/local/kobodev/kobod keyheld 193 194 2>/dev/null; then
    say "page button held -> nickel"
    exit 1
fi

n="$(cat "$R/boot-attempts" 2>/dev/null)"
case "$n" in ''|*[!0-9]*) n=0 ;; esac
if [ "$n" -ge 2 ]; then
    say "app failed $n boots running -> nickel (cleared by the next healthy app session)"
    exit 1
fi
echo $((n + 1)) > "$R/boot-attempts"
say "starting $APP (attempt $((n + 1)))"
sync

if [ -f "$R/trial" ]; then
    rm -f "$R/trial"
    say "TRIAL boot: reverting to nickel in 150s unless $S/trial-ok appears"
    (
        sleep 150
        if [ ! -f "$S/trial-ok" ]; then
            echo "$(date '+%F %T') boot: trial not confirmed -> default=nickel, rebooting" >> "$R/boot.log"
            echo nickel > "$R/default"
            sync
            reboot
        fi
    ) &
fi
# Bisect knob: `echo 25 > $R/wifi-delay` holds the radio back at boot.
ROS_WIFI_DELAY="$(cat "$R/wifi-delay" 2>/dev/null)" /bin/sh "$R/session.sh" "$APP" --boot &
exit 0
