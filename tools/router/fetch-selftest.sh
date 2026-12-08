#!/bin/bash
# shellcheck disable=SC2016 # sh -c programs get their paths as $1..$3 on purpose
# fetch-selftest.sh (RTHTTPS): image-files/usr/libexec/nmb-fetch run by the 22.03.7 rootfs's own
# busybox (qemu-mips through binfmt) in a copy of the rootfs entered with chroot inside a user
# namespace; the cases are fetch-cases.sh, uclient-fetch is a fake that never touches the network.
# RTFIX1: the init script's spool_ready runs there too, by the same busybox.
# RTUI2: /usr/libexec/nmb-sysop and its init script (sysop-cases.sh).
# RTFIX2: nmbd's init script too: both booted in START order (the spool after nmbd's tmpfs).
# Usage: tools/router/fetch-selftest.sh --rootfs DIR. Exit 0 all passed, 1 a case failed, 2 usage.
set -uo pipefail
if [ "$#" -ne 2 ] || [ "$1" != --rootfs ]; then
	echo 'usage: fetch-selftest.sh --rootfs DIR' >&2
	exit 2
fi
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "$0")" && pwd)
readonly ROOTFS HERE
[ -x "$ROOTFS/bin/busybox" ] || {
	echo "$ROOTFS is not the 22.03.7 rootfs" >&2
	exit 2
}
T=$(mktemp -d)
trap 'unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
R=$T/r
A=$T/add
mkdir -p -- "$A/test" "$A/usr/libexec" "$A/etc/nmb" "$A/etc/init.d"
cp -- "$HERE/image-files/usr/libexec/nmb-fetch" "$A/usr/libexec/nmb-fetch"
cp -- "$HERE/image-files/etc/init.d/nmb-fetch" "$A/etc/init.d/nmb-fetch"
cp -- "$HERE/files/etc/init.d/nmbd" "$A/etc/init.d/nmbd"
mkdir -p -- "$A/usr/sbin" && cp -- "$HERE/image-files/usr/sbin/nmb-speedtest" "$A/usr/sbin/nmb-speedtest"
cp -- "$HERE/image-files/etc/nmb/ca.pem" "$A/etc/nmb/ca.pem"
cp -- "$HERE/fetch-cases.sh" "$A/test/cases.sh"
# RTUI2: the system operations helper and its init script, cases in sysop-cases.sh
cp -- "$HERE/image-files/usr/libexec/nmb-sysop" "$A/usr/libexec/nmb-sysop"
cp -- "$HERE/image-files/etc/init.d/nmb-sysop" "$A/etc/init.d/nmb-sysop"
cp -- "$HERE/sysop-cases.sh" "$A/test/sysop-cases.sh"
cat >"$A/test/fake-fetch" <<'E'
#!/bin/sh
# the fake uclient-fetch: argv joined by "|", then the answer of /test/mode
for a in "$@"; do printf '%s|' "$a"; done >/test/argv
case "$(cat /test/mode)" in
ok) printf hello ;;
huge) head -c 6000000 /dev/zero ;;
big) i=0; while [ $i -lt 40 ]; do printf '%0100d' 0; i=$((i + 1)); done ;;
slow) sleep 30 ;;
err) exit 4 ;;
esac
E
chmod 0755 -- "$A/test/fake-fetch"
# the rootfs's files belong to uids of the namespace: copy it from inside
unshare --map-auto --map-root-user sh -c 'cp -a -- "$1" "$2" && cp -a -- "$3/." "$2/"' sh "$ROOTFS" "$R" "$A" || exit 2
out=$(unshare --map-auto --map-root-user --mount sh -c 'mount --rbind /dev "$1/dev" && mount --rbind /proc "$1/proc" && chroot "$1" /bin/sh -c "/bin/sh /test/cases.sh; /bin/sh /test/sysop-cases.sh"' sh "$R" 2>&1)
printf '%s\n' "$out"
if printf '%s\n' "$out" | grep -q '^FAIL' || [ "$(printf '%s\n' "$out" | grep -c '^PASS')" -lt 52 ]; then
	echo 'fetch-selftest: FAILED'
	exit 1
fi
echo 'fetch-selftest: ok'
