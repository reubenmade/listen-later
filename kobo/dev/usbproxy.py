#!/usr/bin/env python3
"""ssh ProxyCommand: carry an ssh connection over the Kobo's USB serial port.

usage (from ssh):  -o ProxyCommand="python3 usbproxy.py /dev/cu.usbmodemros*"

kobod (-usb) speaks ssh on the gadget tty after a one-line handshake; see
dev/kobod/usb_linux.go. A serial line has no connect/disconnect, so the hello
is retried: the first one may land inside a dead previous session and merely
knock the server back to its waiting state.
"""
import glob, os, select, sys, termios, time

HELLO, READY = b"KOBOD-USB-HELLO\n", b"KOBOD-USB-READY\n"

ports = sorted(p for a in sys.argv[1:] for p in glob.glob(a))
if not ports:
    sys.exit("usbproxy: no Kobo serial port (cable in? Nickel not running?)")
fd = os.open(ports[0], os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
a = termios.tcgetattr(fd)
a[0] = a[1] = a[3] = 0
a[2] |= termios.CS8 | termios.CLOCAL | termios.CREAD
termios.tcsetattr(fd, termios.TCSANOW, a)


def write_all(f, data):
    while data:
        try:
            n = os.write(f, data)
            data = data[n:]
        except BlockingIOError:
            select.select([], [f], [], 1)


rest = b""
for attempt in range(8):
    write_all(fd, b"\n" + HELLO)
    seen, end = b"", time.time() + 1.0
    while time.time() < end and READY not in seen:
        if select.select([fd], [], [], 0.1)[0]:
            try:
                seen += os.read(fd, 65536)
            except BlockingIOError:
                pass
    if READY in seen:
        rest = seen.split(READY, 1)[1]
        break
else:
    sys.exit("usbproxy: no answer from kobod on " + ports[0])

out = sys.stdout.fileno()
inp = sys.stdin.fileno()
if rest:
    write_all(out, rest)
while True:
    r, _, _ = select.select([fd, inp], [], [])
    if fd in r:
        try:
            data = os.read(fd, 65536)
        except BlockingIOError:
            data = None
        except OSError:
            break
        if data == b"":
            break
        if data:
            write_all(out, data)
    if inp in r:
        data = os.read(inp, 65536)
        if not data:
            break
        write_all(fd, data)
