#!/bin/bash
# nmb-cli-selftest.sh (RTDONE): image-files/usr/sbin/nmb (root's busybox command line) run by the
# 22.03.7 rootfs's own busybox (qemu-mips through binfmt) in a copy of the rootfs entered with
# chroot inside a user namespace; the cases are nmb-cli-cases.sh.
# Usage: tools/router/nmb-cli-selftest.sh --rootfs DIR. Exit 0 all passed, 1 a case failed, 2 usage.
set -uo pipefail
if [ "$#" -ne 2 ] || [ "$1" != --rootfs ]; then
	echo 'usage: nmb-cli-selftest.sh --rootfs DIR' >&2
	exit 2
fi
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "$0")" && pwd)
readonly ROOTFS HERE
if [ ! -x "$ROOTFS/bin/busybox" ]; then
	echo "$ROOTFS is not the 22.03.7 rootfs" >&2
	exit 2
fi
T=$(mktemp -d)
trap 'unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
R=$T/r
A=$T/add
mkdir -p -- "$A/test" "$A/usr/sbin"
cp -- "$HERE/image-files/usr/sbin/nmb" "$A/usr/sbin/"
cp -- "$HERE/nmb-cli-cases.sh" "$A/test/cases.sh"
# shellcheck disable=SC2016 # the program gets its paths as $1..$3
unshare --map-auto --map-root-user sh -c 'cp -a -- "$1" "$2" && cp -a -- "$3/." "$2/"' sh "$ROOTFS" "$R" "$A" || exit 2
# shellcheck disable=SC2016 # the program gets its path as $1
out=$(unshare --map-auto --map-root-user --mount sh -c 'mount --rbind /dev "$1/dev" && chroot "$1" /bin/sh /test/cases.sh' sh "$R" 2>&1)
printf '%s\n' "$out"
if printf '%s\n' "$out" | grep -q '^FAIL' || [ "$(printf '%s\n' "$out" | grep -c '^PASS')" -lt 40 ]; then
	echo 'nmb-cli-selftest: FAILED'
	exit 1
fi
echo 'nmb-cli-selftest: ok'
