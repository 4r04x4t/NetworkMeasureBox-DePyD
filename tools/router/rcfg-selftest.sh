#!/bin/bash
# rcfg-selftest.sh (RTUI3): image-files/usr/libexec/nmb-rcfg (the web page's router settings
# helper) run by the 22.03.7 rootfs's own busybox and uci (qemu-mips through binfmt) in a copy
# of the rootfs entered with chroot inside a user namespace; the cases are rcfg-cases.sh and, for
# the firmware update and factory reset (nmb-rcfg-fw, RTUI2), rcfg-fw-cases.sh.
# Usage: tools/router/rcfg-selftest.sh --rootfs DIR. Exit 0 all passed, 1 a case failed, 2 usage.
set -uo pipefail
if [ "$#" -ne 2 ] || [ "$1" != --rootfs ]; then
	echo 'usage: rcfg-selftest.sh --rootfs DIR' >&2
	exit 2
fi
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "$0")" && pwd)
readonly ROOTFS HERE
if [ ! -x "$ROOTFS/bin/busybox" ] || [ ! -x "$ROOTFS/sbin/uci" ]; then
	echo "$ROOTFS is not the 22.03.7 rootfs" >&2
	exit 2
fi
T=$(mktemp -d)
trap 'unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
R=$T/r
A=$T/add
mkdir -p -- "$A/test" "$A/usr/libexec"
cp -- "$HERE/image-files/usr/libexec/nmb-rcfg" "$HERE/image-files/usr/libexec/nmb-rcfg-areas" "$HERE/image-files/usr/libexec/nmb-rcfg-fw" "$HERE/image-files/usr/libexec/nmb-wifi-state" "$A/usr/libexec/"
cp -- "$HERE/rcfg-cases.sh" "$A/test/cases.sh"
cp -- "$HERE/rcfg-fw-cases.sh" "$A/test/fwcases.sh"
# shellcheck disable=SC2016 # the program gets its paths as $1..$3
unshare --map-auto --map-root-user sh -c 'cp -a -- "$1" "$2" && cp -a -- "$3/." "$2/"' sh "$ROOTFS" "$R" "$A" || exit 2
# shellcheck disable=SC2016 # the program gets its path as $1
out=$(unshare --map-auto --map-root-user --mount sh -c 'mount --rbind /dev "$1/dev" && mount --rbind /proc "$1/proc" && chroot "$1" /bin/sh -c "${NMB_RCFG_CASES:-/bin/sh /test/cases.sh; /bin/sh /test/fwcases.sh}"' sh "$R" 2>&1)
printf '%s\n' "$out"
if printf '%s\n' "$out" | grep -q '^FAIL' || [ "$(printf '%s\n' "$out" | grep -c '^PASS')" -lt 40 ]; then
	echo 'rcfg-selftest: FAILED'
	exit 1
fi
echo 'rcfg-selftest: ok'
