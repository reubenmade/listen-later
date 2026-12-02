#!/bin/sh
# timing.sh cold|warm N : time helper start -> STATE listening (mictest.sh)
D=$(cd "$(dirname "$0")" && pwd)
up() { cut -d' ' -f1 /proc/uptime; }
off() {
	{ pidof hfmic >/dev/null && echo quit > /tmp/mic.in; }; sleep 2
	dbus-send --system --print-reply --dest=com.kobo.mtk.bluedroid /org/bluez/hci0 org.freedesktop.DBus.Properties.Set string:org.bluez.Adapter1 string:Powered variant:boolean:false >/dev/null 2>&1
	dbus-send --system --print-reply --dest=com.kobo.mtk.bluedroid / com.kobo.bluetooth.BluedroidManager1.Off >/dev/null 2>&1
	sleep 0.5; killall mtkbtd btservice 2>/dev/null; sleep 3
}
i=0
while [ $i -lt $2 ]; do
	i=$((i+1))
	if [ "$1" = cold ]; then off; else { pidof hfmic >/dev/null && echo quit > /tmp/mic.in; }; sleep 4; fi
	a=$(up); sh $D/mictest.sh start >/dev/null; echo listen > /tmp/mic.in
	sh $D/mictest.sh wait "listening\|error" 60 >/dev/null
	s=$(grep "STATE searching" /tmp/mic.out | head -1 | cut -d' ' -f1)
	c=$(grep "STATE connected" /tmp/mic.out | head -1 | cut -d' ' -f1)
	l=$(grep "STATE listening" /tmp/mic.out | head -1 | cut -d' ' -f1)
	echo "$1 $i: start->searching $(echo "$s $a" | awk '{printf "%.2f",$1-$2}') ->connected $(echo "$c $a" | awk '{printf "%.2f",$1-$2}') ->listening $(echo "$l $a" | awk '{printf "%.2f",$1-$2}')"
	sleep 3
done
