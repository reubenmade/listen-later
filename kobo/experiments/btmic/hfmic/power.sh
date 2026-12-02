#!/bin/sh
# power.sh SECONDS LABEL — average battery current over SECONDS (1 Hz samples
# of current_now, µA, negative = discharging), with Wi-Fi/BT state noted.
B=/sys/class/power_supply/bd71827_bat
n=${1:-60}; sum=0; k=0; min=0; max=-99999999
while [ $k -lt $n ]; do
	c=$(cat $B/current_now); sum=$((sum + c)); k=$((k+1))
	[ $c -lt $min ] && min=$c; [ $c -gt $max ] && max=$c
	sleep 1
done
echo "$2: avg $((sum / k / 1000)) mA over ${n}s (min $((min/1000)) max $((max/1000))) status=$(cat $B/status) wlan0=$(cat /sys/class/net/wlan0/operstate) bt=$(pidof btservice >/dev/null && echo daemons-up || echo off) load=$(cut -d' ' -f1 /proc/loadavg)"
