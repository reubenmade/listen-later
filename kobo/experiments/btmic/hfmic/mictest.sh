#!/bin/sh
# mictest.sh — drive micd.sh from a shell for testing/timing.
#   sh mictest.sh start [micd args]   start the helper (stdin = /tmp/mic.in)
#   sh mictest.sh send listen|idle|quit
#   sh mictest.sh wait PATTERN [SECS] wait until a STATE line matches
#   /tmp/mic.out: "<uptime> STATE ..." per line
DIR=$(cd "$(dirname "$0")" && pwd)
case "$1" in
start)
	shift
	rm -f /tmp/mic.in /tmp/mic.out; mkfifo /tmp/mic.in
	( exec 4<>/tmp/mic.in
	  sh "$DIR/micd.sh" "$@" <&4 | while read -r l; do
		echo "$(cut -d' ' -f1 /proc/uptime) $l"; done > /tmp/mic.out ) </dev/null >/dev/null 2>&1 &
	echo "$(cut -d' ' -f1 /proc/uptime) started" ;;
send) echo "$(cut -d' ' -f1 /proc/uptime) sent $2"; echo "$2" > /tmp/mic.in ;;
wait)
	n=$(( ${3:-60} * 10 ))
	while [ $n -gt 0 ]; do grep -q "$2" /tmp/mic.out 2>/dev/null && break; sleep 0.1; n=$((n-1)); done
	grep "$2" /tmp/mic.out | tail -1 ;;
esac
