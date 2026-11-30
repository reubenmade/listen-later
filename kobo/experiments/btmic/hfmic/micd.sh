#!/bin/sh
# micd.sh — the on-demand Bluetooth microphone helper. Started by the reader
# app; stdin/stdout belong to `hfmic --serve` (see hfmic.c for the protocol:
# stdin listen|idle|quit, stdout "STATE ..." lines only).
#
#   sh micd.sh [hfmic --serve options, e.g. --addr-file PATH | --cvsd]
#
# Before handing over it makes sure that
#   - Kobo's Bluetooth daemons run with libhfag.so injected into btservice
#     (restarted only if the library is not already there),
#   - the adapter is powered,
#   - btcvsd.ko is loaded (in parallel with the above).
# Logs go to $MICD_LOG (default /tmp/micd.log); MICD_LOG=- keeps stderr.
# Leaves Bluetooth powered when hfmic exits; the app decides when to power off.
DIR=$(cd "$(dirname "$0")" && pwd)
HFAG=/tmp/libhfag.so
DEST=com.kobo.mtk.bluedroid
LOG=${MICD_LOG:-/tmp/micd.log}
[ "$LOG" = "-" ] || exec 2>>"$LOG"
exec 3>&1 1>&2          # nothing but hfmic may write to the app's stdout

up() { cut -d' ' -f1 /proc/uptime; }
T0=$(up)
log() { echo "micd $(up) (+$(echo "$(up) $T0" | awk '{printf "%.2f", $1-$2}')s): $*" >&2; }
dbus() { dbus-send --system --print-reply --reply-timeout=20000 --dest=$DEST "$@"; }
owned() {
	dbus-send --system --print-reply --dest=org.freedesktop.DBus / \
		org.freedesktop.DBus.NameHasOwner string:$DEST 2>/dev/null | grep -q true
}
# mtkbtd was started with LD_PRELOAD=libhfag (btservice, its child, inherits it)
preloaded() { P=$(pidof mtkbtd) && tr '\0' '\n' < /proc/$P/environ | grep -q '^LD_PRELOAD=.*libhfag'; }
ag_loaded() { P=$(pidof btservice) && grep -q libhfag /proc/$P/maps; }
powered() {
	dbus /org/bluez/hci0 org.freedesktop.DBus.Properties.Get \
		string:org.bluez.Adapter1 string:Powered 2>/dev/null | grep -q true
}

log "start"

# kernel module, in the background (it needs nothing from Bluetooth)
(
	if ! grep -q '^btcvsd ' /proc/modules; then
		insmod "$DIR/btcvsd.ko" ${BTCVSD_ARGS:-} && log "btcvsd loaded" || log "btcvsd insmod failed"
	fi
) &
MOD=$!

if ! preloaded; then
	if pidof mtkbtd >/dev/null || pidof btservice >/dev/null; then
		log "daemons running without libhfag: restarting them"
		owned && dbus / com.kobo.bluetooth.BluedroidManager1.Off >/dev/null 2>&1
		killall mtkbtd btservice 2>/dev/null
		for i in 1 2 3 4 5 6 7 8 9 10; do
			pidof btservice >/dev/null || pidof mtkbtd >/dev/null || break
			sleep 0.2
		done
		killall -9 mtkbtd btservice 2>/dev/null
	fi
	cp "$DIR/libhfag.so" $HFAG
	( cd / && LD_PRELOAD=$HFAG DBUS_STARTER_BUS_TYPE=system \
		DBUS_STARTER_ADDRESS=unix:path=//var/run/dbus/system_bus_socket \
		setsid /usr/local/Kobo/mtkbtd-launcher.sh </dev/null >/dev/null 2>&1 3>&- & )
	# (3>&-: the daemons must not inherit the app's stdout pipe, or the app never
	# sees end-of-file when the helper exits)
	i=0
	until owned; do
		i=$((i+1)); [ $i -gt 100 ] && { log "mtkbtd did not come up"; break; }
		sleep 0.1
	done
	log "mtkbtd on the bus"
fi

if ! powered; then
	dbus / com.kobo.bluetooth.BluedroidManager1.On >/dev/null 2>&1
	log "On returned"
	i=0
	until dbus /org/bluez/hci0 org.freedesktop.DBus.Properties.Set \
		string:org.bluez.Adapter1 string:Powered variant:boolean:true >/dev/null 2>&1 && powered; do
		i=$((i+1)); [ $i -gt 50 ] && { log "adapter did not power on"; break; }
		sleep 0.2
	done
	log "adapter powered"
fi
ag_loaded && log "libhfag in btservice" || log "libhfag NOT in btservice"
wait $MOD
log "exec hfmic"
exec 1>&3 3>&-
exec "$DIR/hfmic" --serve "$@"
