#!/bin/sh
# NickelMenu -> "Dev SSH". Starts (or upgrades) kobod, the dev ssh agent, and
# prints where to reach it. Safe to tap repeatedly.
#
# kobod runs from a tmpfs COPY, never from /mnt/onboard: a process executing
# off the onboard partition would stop Nickel unmounting it for USB storage.
D=/mnt/onboard/.adds/kobodev
RUN=/tmp/kobod

# A boot-installed agent (./dev install-boot) owns the port; leave it alone.
if [ ! -x /usr/local/kobodev/kobod ] || ! pidof kobod >/dev/null; then
    if pidof kobod >/dev/null && [ "$D/kobod" -nt "$RUN" ]; then
        killall kobod
        sleep 1
    fi
    if ! pidof kobod >/dev/null; then
        cp "$D/kobod" "$RUN" && chmod +x "$RUN"
        "$RUN" serve -dir "$D" -usb -daemon 2>/tmp/kobod.err ||
            { RUN="$D/kobod"; "$RUN" serve -dir "$D" -usb -daemon 2>>/tmp/kobod.err; }
        sleep 1
    fi
fi

IP=$(ifconfig wlan0 2>/dev/null | awk '/inet addr/{print substr($2,6)}')
if pidof kobod >/dev/null; then
    echo "Dev SSH is up."
    echo "ssh root@kobo.local"
    echo "ip: ${IP:-none - connect Wi-Fi}"
else
    echo "kobod failed to start:"
    cat /tmp/kobod.err 2>/dev/null
    tail -n 3 /tmp/kobod.log 2>/dev/null
fi
