#!/bin/sh
# patch-rcs.sh install|remove — wire boot.sh into /etc/init.d/rcS.
# rcS IS the boot: a broken one needs a factory recovery. So: exact-match the
# two stock lines, build the result beside it, syntax-check, atomic rename.
# A firmware update rewrites rcS and so silently reverts this.
RC=/etc/init.d/rcS
L1='/usr/local/Kobo/hindenburg &'
L2='LIBC_FATAL_STDERR_=1 /usr/local/Kobo/nickel -platform kobo -skipFontLoad &'

case "$1" in
remove)
    grep -q reubenos "$RC" || { echo "rcS is stock already"; exit 0; }
    awk '/reubenOS boot selector/ {next} /\/usr\/local\/reubenos\/boot.sh/ {next} $0=="fi # reubenos" {next} {print}' "$RC" > "$RC.new"
    ;;
install)
    grep -q reubenos "$RC" && { echo "rcS already patched"; exit 0; }
    [ "$(grep -cxF "$L1" "$RC")" = 1 ] && [ "$(grep -cxF "$L2" "$RC")" = 1 ] ||
        { echo "rcS doesn't contain the expected Nickel launch lines — NOT patching"; exit 1; }
    cp -p "$RC" "$RC.stock"
    awk -v l1="$L1" -v l2="$L2" '
        $0==l1 { print "# reubenOS boot selector: anything but a clean \"app started\" falls through to stock Nickel"
                 print "if [ -x /usr/local/reubenos/boot.sh ] && /usr/local/reubenos/boot.sh; then :; else"
                 print; next }
        $0==l2 { print; print "fi # reubenos"; next }
        { print }' "$RC" > "$RC.new"
    [ "$(grep -c reubenos "$RC.new")" = 2 ] || { echo "patch produced something unexpected — aborting"; rm -f "$RC.new"; exit 1; }
    ;;
*) echo "usage: patch-rcs.sh install|remove"; exit 2 ;;
esac

sh -n "$RC.new" || { echo "patched rcS fails syntax check — aborting"; rm -f "$RC.new"; exit 1; }
[ "$(grep -cxF "$L1" "$RC.new")" = 1 ] && [ "$(grep -cxF "$L2" "$RC.new")" = 1 ] ||
    { echo "result lost the Nickel launch lines — aborting"; rm -f "$RC.new"; exit 1; }
chmod 755 "$RC.new"
sync
mv "$RC.new" "$RC"
sync
echo "rcS $1: ok"
