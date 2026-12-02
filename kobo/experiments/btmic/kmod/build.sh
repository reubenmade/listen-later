#!/bin/sh
# Rebuild btcvsd.ko inside the Lima VM "kbuild" (container "kb", Ubuntu 18.04,
# arm-linux-gnueabihf-gcc 7.5) against the Kobo 4.9.77 tree configured with
# the device's /proc/config.gz and built at ~/k/out (/k/out in the container).
# See ../README.md for setting that environment up from scratch.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
vm() { limactl shell --workdir / kbuild -- bash -c "$1"; }
limactl list kbuild 2>/dev/null | grep -q Running || limactl start kbuild
vm 'nerdctl start kb >/dev/null 2>&1 || true'
vm 'rm -rf ~/k/btcvsd && mkdir -p ~/k/btcvsd'
limactl copy "$here/btcvsd.c" "$here/Kbuild" kbuild:k/btcvsd/
vm 'nerdctl exec kb make -C /k/linux/v4.9 O=/k/out ARCH=arm \
	CROSS_COMPILE=arm-linux-gnueabihf- M=/k/btcvsd modules'
limactl copy kbuild:k/btcvsd/btcvsd.ko "$here/btcvsd.ko"
echo "built $here/btcvsd.ko"
