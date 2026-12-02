#!/bin/sh
# Start stock Nickel from any context (after an app session, from ssh, at
# boot). Distilled from KOReader's platform/kobo/nickel.sh (AGPL), plus the
# environment rcS would have given it: boot.sh / session.sh save that to
# /tmp/reubenos/nickel.env, because a Nickel started from an ssh or udev
# context otherwise has no dbus session address, NICKEL_HOME or WIFI_MODULE.
S=/tmp/reubenos
R=/usr/local/reubenos
if [ -s "$S/nickel.env" ]; then
    . "$S/nickel.env"
else
    export NICKEL_HOME=/mnt/onboard/.kobo LANG=en_US.UTF-8
    export PLATFORM=mt8113t-ntx PRODUCT=monza INTERFACE=wlan0 WIFI_MODULE=wlan_drv_gen4m
    export QT_GSTREAMER_PLAYBIN_AUDIOSINK=mtkbtmwrpcaudiosink
    export QT_GSTREAMER_PLAYBIN_AUDIOSINK_DEVICE_PARAMETER=bluealsa:DEV=00:00:00:00:00:00
fi
export PATH="/sbin:/bin:/usr/sbin:/usr/bin:/usr/lib:"
export LD_LIBRARY_PATH="/usr/local/Kobo"
cd /
unset OLDPWD

if pkill -0 nickel 2>/dev/null; then
    echo "nickel.sh: nickel already running"
    exit 0
fi

# If wifi.sh brought the radio up (cold boot into the app), hand Nickel a
# clean "Wi-Fi off" state: it cannot adopt a wpa_supplicant/dhcpcd pair it
# didn't start (seen 2026-11-30: Wi-Fi menu hung, device crawled, password
# re-prompt). Nickel's own processes — left running by a takeover — are fine
# and are NOT touched. Nickel reconnects by itself on start.
# A bring-up still in flight (app died seconds after boot) must finish or be
# stopped first: tearing down underneath a half-run wifi.sh left Nickel with
# a radio it could not turn on at all.
if [ -f "$S/wifi.pid" ]; then
    wp="$(cat "$S/wifi.pid")"
    t=0
    while kill -0 "$wp" 2>/dev/null && [ $t -lt 45 ]; do sleep 1; t=$((t + 1)); done
    kill "$wp" 2>/dev/null
    [ $t -gt 0 ] && echo "nickel.sh: waited ${t}s for wifi bring-up to finish"
    rm -f "$S/wifi.pid"
fi
# ...and after two tries at handing a radio we brought up over to a freshly
# started Nickel (2026-11-30: once fine, once with the chip's Bluetooth side
# stuck in a reset loop and the load at 7), the reliable way to give Nickel a
# device it understands is the one it was built for: a boot. boot.sh honours
# a one-shot flag and starts Nickel; the next boot is ours again.
if [ -e "$S/wifi-ours" ] && [ -x "$R/boot.sh" ]; then
    echo "nickel.sh: radio was started by us - rebooting into Nickel (one shot)"
    touch "$R/nickel-once"
    sync
    reboot
    exit 0
fi
if [ -e "$S/wifi-ours" ]; then
    echo "nickel.sh: tearing down our wifi before starting nickel"
    killall -q wpa_supplicant dhcpcd udhcpc ntpd 2>/dev/null
    ifconfig wlan0 down 2>/dev/null
    [ -e /dev/wmtWifi ] && echo 0 > /dev/wmtWifi
    # Nickel always starts its OWN wmt_launcher when it enables Wi-Fi; a second
    # one can't open the WMT device (EIO every 2s) and the radio associates,
    # drops after ~6s and never authenticates again.
    killall -q wmt_launcher 2>/dev/null
    rm -f "$S/wifi-ours"
    sleep 1
fi

# Heal a stranded NickelMenu quarantine (see FIELD-NOTES.md).
NM=/usr/local/Kobo/imageformats/libnm.so
if [ -e "$NM.failsafe" ] && [ ! -e "$NM" ]; then
    mv "$NM.failsafe" "$NM" && echo "nickel.sh: healed stranded NickelMenu failsafe"
fi

# boot spinner; nickel kills it once it's up
pkill -0 on-animator.sh 2>/dev/null || /etc/init.d/on-animator.sh &

# recreate Nickel's hardware-status FIFO (udev writes into it)
rm -f /tmp/nickel-hardware-status
mkfifo /tmp/nickel-hardware-status

sync

/usr/local/Kobo/hindenburg &
LIBC_FATAL_STDERR_=1 /usr/local/Kobo/nickel -platform kobo -skipFontLoad &
udevadm trigger &

exit 0
