#!/bin/sh
# Device-side driver for hfmic. Run as root on the Kobo:
#
#   sh run.sh [snoop] -- [hfmic args]     e.g.  sh run.sh snoop -- --hold 30
#   sh run.sh off                          Bluetooth off, daemons stopped,
#                                          bt_stack.conf restored if backed up
#
# hfmic's default role is audio gateway, which needs libhfag.so inside
# btservice: unless it is already there, the Bluetooth daemons are restarted
# with LD_PRELOAD set on mtkbtd (btservice is mtkbtd's child and inherits it).
# With "--role client" the daemons are used as they are.
#
# "snoop" backs up /etc/bluetooth/bt_stack.conf to bt_stack.conf.orig (once),
# switches on HCI snoop + stack logging into /tmp and restarts the Bluetooth
# daemons so btservice reads it. Without it the running daemons are reused.
# Bluetooth is powered on through Kobo's mtkbtd over D-Bus (as app/bt_device.go
# does) and left on afterwards; use "off" when done.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
HFMIC=${HFMIC:-$HERE/hfmic}
HFAG=/tmp/libhfag.so
CONF=/etc/bluetooth/bt_stack.conf
DEST=com.kobo.mtk.bluedroid
LOG=/tmp/hfmic.log

dbus() { dbus-send --system --print-reply --reply-timeout=25000 --dest=$DEST "$@"; }

bt_off() {
	dbus /org/bluez/hci0 org.freedesktop.DBus.Properties.Set \
		string:org.bluez.Adapter1 string:Powered variant:boolean:false >/dev/null 2>&1
	dbus / com.kobo.bluetooth.BluedroidManager1.Off >/dev/null 2>&1
	sleep 1
	killall mtkbtd btservice 2>/dev/null
	sleep 1
}

ag_loaded() { P=$(pidof btservice) && grep -q libhfag /proc/$P/maps; }

start_with_ag() { # mtkbtd as D-Bus activation would start it, plus LD_PRELOAD
	cp "$HERE/libhfag.so" $HFAG
	rm -f /tmp/hfag.log
	( cd / && LD_PRELOAD=$HFAG DBUS_STARTER_BUS_TYPE=system \
		DBUS_STARTER_ADDRESS=unix:path=//var/run/dbus/system_bus_socket \
		setsid /usr/local/Kobo/mtkbtd-launcher.sh </dev/null >/dev/null 2>&1 & )
	for i in 1 2 3 4 5 6 7 8 9 10; do
		dbus-send --system --print-reply --dest=org.freedesktop.DBus / \
			org.freedesktop.DBus.NameHasOwner string:$DEST 2>/dev/null | grep -q true && return 0
		sleep 1
	done
	return 1
}

bt_on() {
	dbus / com.kobo.bluetooth.BluedroidManager1.On >/dev/null || return 1
	for i in 1 2 3 4 5 6 7 8 9 10; do
		dbus /org/bluez/hci0 org.freedesktop.DBus.Properties.Set \
			string:org.bluez.Adapter1 string:Powered variant:boolean:true >/dev/null 2>&1 &&
		dbus /org/bluez/hci0 org.freedesktop.DBus.Properties.Get \
			string:org.bluez.Adapter1 string:Powered 2>/dev/null | grep -q true && return 0
		sleep 1
	done
	return 1
}

set_key() { # key value — rewrites in place (keeps the file's owner and mode)
	if grep -q "^$1=" $CONF; then
		sed "s|^$1=.*|$1=$2|" $CONF > /tmp/bt_stack.conf.new && cat /tmp/bt_stack.conf.new > $CONF
	else
		echo "$1=$2" >> $CONF
	fi
}

case "${1:-}" in
off)
	bt_off
	[ -f $CONF.orig ] && cat $CONF.orig > $CONF && touch -r $CONF.orig $CONF && rm $CONF.orig &&
		sync && echo "bt_stack.conf restored"
	echo "wlan0: $(cat /sys/class/net/wlan0/operstate)"
	exit 0
	;;
snoop)
	[ -f $CONF.orig ] || cp -p $CONF $CONF.orig
	set_key BtSnoopLogOutput true
	set_key BtSnoopFileName /tmp/btsnoop_hci.log
	set_key BtStackLog2File true
	set_key BtStackFileName /tmp/bt_stack.log
	set_key BtStackLogFileSize 30000000
	set_key TRC_MW_HFP 5
	set_key TRC_MW_GAP 4
	set_key TRC_BTM 5
	set_key TRC_HCI 5
	set_key TRC_BTIF 5
	set_key TRC_BTAPP 5
	set_key TRC_RFCOMM 4
	set_key TRC_SDP 4
	sync
	rm -f /tmp/btsnoop_hci.log* /tmp/bt_stack.log*
	bt_off
	shift
	;;
esac
[ "${1:-}" = "--" ] && shift

case " $* " in *" --role client "*) AG=0 ;; *) AG=1 ;; esac
if [ $AG = 1 ] && ! ag_loaded; then
	echo "restarting the Bluetooth daemons with libhfag"
	bt_off
	start_with_ag || { echo "mtkbtd did not come up"; exit 1; }
fi
pidof btservice >/dev/null && pidof mtkbtd >/dev/null || echo "starting Bluetooth"
bt_on || { echo "Bluetooth did not power on"; exit 1; }
echo "Bluetooth on; wlan0: $(cat /sys/class/net/wlan0/operstate)"
[ $AG = 1 ] && { ag_loaded && echo "libhfag is in btservice" || { echo "libhfag NOT loaded"; exit 1; }; }
cd /tmp
"$HFMIC" "$@" 2>&1 | tee $LOG
