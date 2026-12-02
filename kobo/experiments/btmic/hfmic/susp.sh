#!/bin/sh
# susp.sh DOZE_S CYCLES AWAKE_S — Bluetooth-through-suspend experiment.
# Takes Wi-Fi down (the wmt driver refuses suspend while it is up), runs
# CYCLES x (suspend DOZE_S with an RTC alarm, stay awake AWAKE_S), then brings
# Wi-Fi back with /usr/local/reubenos/wifi.sh. A background failsafe runs
# wifi.sh as well if the loop has not finished in time. Log: /tmp/susp.log.
DOZE=${1:-4}; N=${2:-5}; AWAKE=${3:-1}
exec >>/tmp/susp.log 2>&1
up() { cut -d' ' -f1 /proc/uptime; }
B=/sys/class/power_supply/bd71827_bat
RTC=/sys/class/rtc/rtc0/wakealarm
wifi_up() { [ "$(cat /sys/class/net/wlan0/operstate 2>/dev/null)" = up ]; }
echo "=== $(date) susp.sh doze=$DOZE cycles=$N awake=$AWAKE"
( sleep $(( N * (DOZE + AWAKE + 4) + 90 )); wifi_up || { echo "FAILSAFE wifi.sh"; sh /usr/local/reubenos/wifi.sh; }; sync ) &
echo "pre: btservice=$(pidof btservice) helper=$(tail -1 /tmp/mic.out 2>/dev/null) bgf_irq=$(grep BTIF_WAKEUP /proc/interrupts | awk '{print $2}')"
sync
echo 0 > /dev/wmtWifi; sleep 3
echo "wifi: $(cat /sys/class/net/wlan0/operstate 2>/dev/null)"
q0=$(cat $B/charge_now); t0=$(up); ok=0; slept=0
i=0
while [ $i -lt $N ]; do
	i=$((i+1))
	a=$(up)
	if [ "$DOZE" = 0 ]; then rc=awake; else
		echo 0 > /sys/power/state-extended
		echo 0 > $RTC; echo +$DOZE > $RTC
		echo mem > /sys/power/state; rc=$?
	fi
	b=$(up)
	s=$(echo "$b $a" | awk '{printf "%.2f", $1-$2}')
	[ $rc = 0 ] && ok=$((ok+1))
	slept=$(echo "$slept $s" | awk '{print $1+$2}')
	echo "cycle $i rc=$rc wall=${s}s wake_irq=$(cat /sys/power/pm_wakeup_irq 2>/dev/null) bgf_irq=$(grep BTIF_WAKEUP /proc/interrupts | awk '{print $2}') helper=$(tail -1 /tmp/mic.out 2>/dev/null | cut -c1-60)"
	sleep $AWAKE
done
echo 0 > $RTC
if [ -n "${POST_CMD:-}" ]; then echo "post-cmd: $POST_CMD"; sh -c "$POST_CMD"; fi
q1=$(cat $B/charge_now); t1=$(up)
echo "charge: $q0 -> $q1 uAh over $(echo "$t1 $t0" | awk '{printf "%.0f", $1-$2}')s => avg $(echo "$q0 $q1 $t1 $t0" | awk '{printf "%.0f", ($1-$2)/1000/(($3-$4)/3600)}') mA; suspends ok $ok/$N, wall in suspend+resume ${slept}s"
grep -E "success|fail:" /sys/kernel/debug/suspend_stats | tr '\n' ' '; echo
echo "post: btservice=$(pidof btservice) helper=$(tail -2 /tmp/mic.out | tr '\n' ' ')"
dmesg | grep -i -E "btif|bgf|stp.*(err|fail|assert)|wmt.*(err|fail)" | tail -8
sh /usr/local/reubenos/wifi.sh
echo "wifi after: $(cat /sys/class/net/wlan0/operstate 2>/dev/null)"
echo "=== done"
sync
