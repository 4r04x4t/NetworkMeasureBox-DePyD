#!/bin/bash
# shellcheck disable=SC2016 # sh -c programs get their paths as $1..$3 on purpose
# wg-selftest.sh (RTHTTPS-2): image-files/usr/sbin/nmb-wg run by the 22.03.7 rootfs's own busybox
# and uci (qemu-mips through binfmt) in a copy of the rootfs entered with chroot inside a user
# namespace; the cases are wg-cases.sh; wg is a fake that makes fixed-looking keys.
# Usage: tools/router/wg-selftest.sh --rootfs DIR. Exit 0 all passed, 1 a case failed, 2 usage.
set -uo pipefail
if [ "$#" -ne 2 ] || [ "$1" != --rootfs ]; then
	echo 'usage: wg-selftest.sh --rootfs DIR' >&2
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
mkdir -p -- "$A/test" "$A/usr/sbin" "$A/etc/nmb"
cp -- "$HERE/image-files/usr/sbin/nmb-wg" "$A/usr/sbin/nmb-wg"
cp -- "$HERE/wg-cases.sh" "$A/test/cases.sh"
cat >"$A/test/wg" <<'E'
#!/bin/sh
# the fake wg: genkey a new 44-character key, pubkey "P" + the key read, show fails (no link)
case "$1" in
genkey) n=$(cat /test/n 2>/dev/null || echo 0); n=$((n + 1)); echo $n >/test/n; printf 'K%042dk=\n' "$n" ;;
pubkey) read -r k; printf 'P%s\n' "${k#K}" ;;
*) exit 1 ;;
esac
E
chmod 0755 -- "$A/test/wg"
unshare --map-auto --map-root-user sh -c 'cp -a -- "$1" "$2" && cp -a -- "$3/." "$2/"' sh "$ROOTFS" "$R" "$A" || exit 2
out=$(unshare --map-auto --map-root-user --mount sh -c 'mount --rbind /dev "$1/dev" && chroot "$1" /bin/sh /test/cases.sh' sh "$R" 2>&1)
printf '%s\n' "$out"
if printf '%s\n' "$out" | grep -q '^FAIL' || [ "$(printf '%s\n' "$out" | grep -c '^PASS')" -lt 12 ]; then
	echo 'wg-selftest: FAILED'
	exit 1
fi
echo 'wg-selftest: ok'
