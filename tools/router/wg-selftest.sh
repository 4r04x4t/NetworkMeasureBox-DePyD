#!/bin/bash
# shellcheck disable=SC2016 # sh -c programs get their paths as $1..$3 on purpose
# wg-selftest.sh (RTHTTPS-2): image-files/usr/sbin/nmb-wg run by the 22.03.7 rootfs's own busybox
# and uci (qemu-mips through binfmt) in a copy of the rootfs entered with chroot inside a user
# namespace; the cases are wg-cases.sh; wg is a fake that makes fixed-looking keys.
# The firewall (RTFINAL): the first-boot firewall of uplink-first-boot.want is loaded with uci, the
# image's fw4 prints it before nmb-wg apply (must equal fw-render.golden: the fixture is the image's)
# and after it; the second print is loaded with the PC's nft by fw-netns.sh --wg, whose fifth cable
# nmbwg0 must give the matrix of fw-netns-wg.want (zone nmbwg: input ACCEPT, forward REJECT).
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
# uci show lines of the first-boot firewall to uci batch lines (a value of several words a list)
awk '/^firewall\./ {
	eq = index($0, "="); key = substr($0, 1, eq - 1); val = substr($0, eq + 1)
	n = split(key, p, ".")
	if (n == 2) {
		if (p[2] ~ /^@/) print "add firewall " val; else print "set " key "=" val
		next
	}
	sec = p[2]; if (sec ~ /^@/) sub(/\[[0-9]+\]$/, "[-1]", sec)
	k = "firewall." sec "." p[3]
	if (val ~ /\047 \047/) {
		m = split(substr(val, 2, length(val) - 2), v, "\047 \047")
		for (i = 1; i <= m; i++) print "add_list " k "=\047" v[i] "\047"
	} else print "set " k "=" val
}' "$HERE/uplink-first-boot.want" >"$A/test/fw.batch"
# fw_check OUT: the print before apply is the golden one; the print after it, as enforced
fw_check() {
	local rc=0
	if cmp -s -- "$1/fw-before.nft" "$HERE/fw-render.golden"; then
		echo 'PASS fw-fixture-is-golden'
	else
		echo 'FAIL fw-fixture-is-golden: the print before nmb-wg apply is not fw-render.golden:'
		diff -- "$HERE/fw-render.golden" "$1/fw-before.nft" | grep '^[<>]' | head -20
		return 1
	fi
	"$HERE/fw-netns.sh" --wg --want "$HERE/fw-netns-wg.want" "$1/fw-wg.nft" >"$T/wg-matrix" 2>&1 || rc=$?
	if [ "$rc" -eq 0 ]; then
		echo 'PASS fw-netns-wg'
	else
		echo "FAIL fw-netns-wg: fw-netns.sh ended with $rc"
		cat -- "$T/wg-matrix"
		return 1
	fi
	rc=0
	"$HERE/fw-netns.sh" --wg --want "$HERE/fw-netns-wg.want" "$1/fw-wg-plant.nft" >"$T/wg-plant" 2>&1 || rc=$?
	if [ "$rc" -eq 1 ] && grep -q '^> in nmbwg0 tcp/22 from public-v4: closed$' -- "$T/wg-plant"; then
		echo 'PASS fw-netns-wg-plant (zone nmbwg with input REJECT closes TCP 22 on nmbwg0)'
	else
		echo "FAIL fw-netns-wg-plant: the plant was not seen (exit $rc)"
		return 1
	fi
}
unshare --map-auto --map-root-user sh -c 'cp -a -- "$1" "$2" && cp -a -- "$3/." "$2/"' sh "$ROOTFS" "$R" "$A" || exit 2
out=$(unshare --map-auto --map-root-user --mount sh -c 'mount --rbind /dev "$1/dev" && chroot "$1" /bin/sh /test/cases.sh' sh "$R" 2>&1)
printf '%s\n' "$out"
fwrc=0
fw_check "$R/test/out" || fwrc=1
if [ "$fwrc" -ne 0 ] || printf '%s\n' "$out" | grep -q '^FAIL' || [ "$(printf '%s\n' "$out" | grep -c '^PASS')" -lt 15 ]; then
	echo 'wg-selftest: FAILED'
	exit 1
fi
echo 'wg-selftest: ok'
