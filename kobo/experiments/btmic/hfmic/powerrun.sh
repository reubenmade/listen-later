#!/bin/sh
# powerrun.sh: battery current per Bluetooth state (needs micd running via mictest.sh)
D=$(cd "$(dirname "$0")" && pwd); P="sh $D/power.sh ${SECS:-60}"
echo "frontlight: $(cat /sys/class/backlight/*/brightness 2>/dev/null | tr '\n' ' ')"
echo listen > /tmp/mic.in; sleep 15; $P "listening (eSCO open, mSBC)"
echo idle > /tmp/mic.in; sleep 15; $P "service connection, audio closed"
echo quit > /tmp/mic.in; sleep 4
$D/hfmic --scan none >/dev/null 2>&1; sleep 5; $P "powered, not connectable, no link"
dbus-send --system --print-reply --dest=com.kobo.mtk.bluedroid /org/bluez/hci0 org.freedesktop.DBus.Properties.Set string:org.bluez.Adapter1 string:Powered variant:boolean:false >/dev/null 2>&1
dbus-send --system --print-reply --dest=com.kobo.mtk.bluedroid / com.kobo.bluetooth.BluedroidManager1.Off >/dev/null 2>&1
sleep 1; killall mtkbtd btservice; sleep 5; $P "Bluetooth off, daemons stopped"
echo DONE
