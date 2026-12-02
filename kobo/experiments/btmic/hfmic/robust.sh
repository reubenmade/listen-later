#!/bin/sh
# robust.sh: helper robustness checks (uses mictest.sh)
D=$(cd "$(dirname "$0")" && pwd); T="sh $D/mictest.sh"
n() { grep -c "$1" /tmp/mic.out; }
$T start >/dev/null; $T wait "connected\|error" 60 >/dev/null
echo listen > /tmp/mic.in; $T wait listening 20 >/dev/null; sleep 1
echo listen > /tmp/mic.in; sleep 2
echo "listen twice -> listening lines: $(n listening) (want 1)"
echo idle > /tmp/mic.in; sleep 2; echo idle > /tmp/mic.in; sleep 2
echo "idle twice -> connected lines: $(n 'STATE connected') (want 2)"
echo listen > /tmp/mic.in; $T wait "listening" 20 >/dev/null; sleep 1
P=$(pidof hfmic); kill -9 $P; sleep 1
echo "SIGKILL while listening; btservice still $(pidof btservice)"
$T start >/dev/null; $T wait "connected\|listening\|error" 30 >/dev/null; sleep 2
echo "restart -> $(tr '\n' '|' < /tmp/mic.out)"
grep adopted /tmp/micd.log | tail -1
echo listen > /tmp/mic.in; $T wait listening 20 >/dev/null
echo "listen after restart -> $(tail -1 /tmp/mic.out)"
P=$(pidof hfmic); kill -TERM $P; sleep 3
echo "SIGTERM -> $(tail -1 /tmp/mic.out); hfmic left: $(pidof hfmic)"
echo RDONE
