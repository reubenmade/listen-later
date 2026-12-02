#!/bin/sh
# Bring Wi-Fi up from any state, with Nickel dead. Three cases:
#   already up            -> nothing
#   chip powered down     -> Nickel does this as it dies / we do it for suspend
#   cold (Nickel never ran this boot) -> the MediaTek modules aren't even
#                            loaded; Nickel normally insmods them on demand
# Known networks come from Nickel's own wpa_supplicant.conf; the app's Wi-Fi
# panel adds to it through wpa_cli.
IF=wlan0
up() { [ "$(cat /sys/class/net/$IF/operstate 2>/dev/null)" = up ]; }
up && exit 0

# Step trace to the rootfs, synced per line: a cold bring-up that resets the
# device leaves no other evidence (FAT loses the session log).
tr_() { [ -n "${ROS_TRACE:-}" ] && { echo "$(date '+%T') wifi: $*" >> "$ROS_TRACE"; sync; }; return 0; }

if [ ! -e /dev/wmtWifi ]; then
    # Nickel's own sequence (from its strings): insmod wmt_drv, wmt_loader
    # (chip detect), wmt_launcher (firmware patch daemon), then the wifi/bt
    # char devices and the wlan driver, then the wmt_dbg poke.
    M=/drivers/mt8113t-ntx/mt66xx
    ins() { grep -q "^$1 " /proc/modules || { tr_ "insmod $1"; insmod "$M/$1.ko" || echo "wifi: insmod $1 failed"; }; }
    ins wmt_drv
    tr_ "wmt_loader"
    timeout 10 /usr/bin/wmt_loader >/dev/null 2>&1
    tr_ "wmt_launcher"
    pidof wmt_launcher >/dev/null || /usr/bin/wmt_launcher -p /lib/firmware >/dev/null 2>&1 &
    sleep 1
    ins wmt_chrdev_wifi
    ins wmt_cdev_bt
    ins wlan_drv_gen4m
    if [ -e /proc/driver/wmt_dbg ]; then
        tr_ "wmt_dbg poke"
        echo "0xDB9DB9" > /proc/driver/wmt_dbg; echo "7 9 0" > /proc/driver/wmt_dbg
        sleep 1
        echo "0xDB9DB9" > /proc/driver/wmt_dbg; echo "7 9 1" > /proc/driver/wmt_dbg
    fi
    t=0
    while [ ! -e /dev/wmtWifi ] && [ $t -lt 10 ]; do sleep 1; t=$((t + 1)); done
    echo "wifi: cold start, modules loaded (waited ${t}s for /dev/wmtWifi)"
fi
[ -e /dev/wmtWifi ] || { echo "wifi: no /dev/wmtWifi — giving up"; exit 1; }

tr_ "power on chip"
echo 1 > /dev/wmtWifi
t=0
while [ ! -e /sys/class/net/$IF ] && [ $t -lt 10 ]; do sleep 1; t=$((t + 1)); done
sleep 1
tr_ "ifconfig up + wpa_supplicant + dhcpcd"
# Mark the radio as OURS: these are not the processes Nickel would have started
# (it runs dhcpcd under dhcpcd-dbus and tracks state itself), and a Nickel
# handed our half of the stack hangs in its Wi-Fi menu. nickel.sh tears this
# down before starting Nickel.
mkdir -p /tmp/reubenos && touch /tmp/reubenos/wifi-ours
ifconfig $IF up
pkill -0 wpa_supplicant 2>/dev/null ||
    wpa_supplicant -D nl80211,wext -s -i $IF -c /etc/wpa_supplicant/wpa_supplicant.conf -C /var/run/wpa_supplicant -B
pkill -0 dhcpcd 2>/dev/null || dhcpcd -b $IF || udhcpc -S -i $IF -t15 -T10 -A3 -b -q

t=0
while ! up && [ $t -lt 30 ]; do sleep 1; t=$((t + 1)); done
tr_ "associated=$(cat /sys/class/net/$IF/operstate 2>/dev/null) after ${t}s"
if up; then
    echo "wifi: up after ${t}s"
    # Nobody else sets the clock without Nickel.
    ( timeout 20 ntpd -n -q -p pool.ntp.org >/dev/null 2>&1 && hwclock -w -u ) &
else
    echo "wifi: not associated after ${t}s (no known network in range?)"
fi
