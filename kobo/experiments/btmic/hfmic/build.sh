#!/bin/sh
# Build hfmic + libhfag.so for the Kobo (ARMv7 hard-float). The device's glibc
# is 2.11; zig's oldest stubs are 2.17 but on ARM every symbol used here is
# versioned GLIBC_2.4, so the result runs. The MediaTek client library is
# loaded with dlopen at run time (its old symbol tables can't be linked by lld).
set -eu
cd "$(dirname "$0")"
mkdir -p build
T="-target arm-linux-gnueabihf.2.17 -mcpu=cortex_a7 -O2 -s -Wall"
zig cc $T -o build/hfmic hfmic.c -ldl
# -z lazy: glibc 2.11 with BIND_NOW assumes .rel.plt directly follows
# .rel.dyn and reads .ARM.exidx as relocations ("unexpected reloc type")
zig cc $T -shared -fPIC -Wl,-z,lazy -o build/libhfag.so hfag.c -ldl -lpthread
echo built build/hfmic build/libhfag.so
