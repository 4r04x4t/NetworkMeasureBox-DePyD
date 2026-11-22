#!/usr/bin/env bash
# The tethering hook, the boot guard and the boot text (brief RT-1043u 6.4; U-R26 to U-R30):
#   in a rootfs copy   mob-cases.sh (etc/hotplug.d/net/50-nmb-mob) and guard-cases.sh
#                      (usr/libexec/nmb-ssh-guard) under the 22.03.7 rootfs's busybox and uci,
#                      chroot in a user namespace, MIPS binaries through the host's qemu-mips
#                      binfmt entry; then /etc/init.d/nmb-guard enable there: its rc.d link
#   on the PC          the boot text test over every file of image-files that runs at boot or
#                      from hotplug (U-R29) and the START numbers (U-R30)
# Then planted copies, each of which must fail exactly the cases named for it: the hook of
# RT-1043a3-3 put back, the driver check removed; each of the five guard checks removed; a key
# repair that overwrites the owner's lines; a reboot in a copy of an init script.
# Run by hotplug-selftest.sh and on its own.
# Usage: tools/router/guard-selftest.sh --rootfs DIR
# Exit: 0 all cases passed, 1 a case failed, 2 usage or environment.
# shellcheck disable=SC2016,SC2015,SC2012 # sed texts are lines of the scripts; "a && b || c"; rc.d names are fixed
set -euo pipefail

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || { echo 'usage: guard-selftest.sh --rootfs DIR' >&2; exit 2; }
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS HERE
readonly FILES="$HERE/image-files"
readonly HOOK="$FILES/etc/hotplug.d/net/50-nmb-mob"
readonly GUARD="$FILES/usr/libexec/nmb-ssh-guard"
[ -x "$ROOTFS/bin/busybox" ] && [ -x "$ROOTFS/sbin/uci" ] || { echo "$ROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }
unshare --map-auto --map-root-user true 2>/dev/null || { echo 'unshare --map-auto (subuid range) is needed' >&2; exit 2; }

T=$(mktemp -d)
trap 'unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
R="$T/r"

in_root() { unshare --map-auto --map-root-user chroot "$R" "$@"; }

# plant NAME SRC SEDEXPR: /test/NAME, a copy of SRC the sed must change
plant() {
	sed "$3" "$2" >"$R/test/$1"
	if cmp -s -- "$2" "$R/test/$1"; then
		echo "plant $1 changed nothing" >&2
		exit 2
	fi
}

# stubs: recording logger, ip, uci, ubus, ifup, ifdown in /test/stub; the network init script
stubs() {
	mkdir -p -- "$R/test/stub"
	cat >"$R/test/stub/logger" <<'EOF'
#!/bin/sh
echo "logger $*" >>/test/mob.rec
[ "$1" = -t ] && shift 2
echo "$*" >>/test/guard.log
EOF
	cat >"$R/test/stub/ip" <<'EOF'
#!/bin/sh
echo "ip $*" >>/test/mob.rec
[ "$(cat /test/ip.mode)" = ok ] || exit 2
[ "$1 $2 $3 $5" = 'link set dev name' ] && [ -d "/sys/class/net/$4" ] && [ ! -e "/sys/class/net/$6" ] || exit 2
mv "/sys/class/net/$4" "/sys/class/net/$6"
EOF
	local c
	for c in uci ubus ifup ifdown; do
		printf '#!/bin/sh\necho "%s $*" >>/test/mob.rec\n' "$c" >"$R/test/stub/$c.rec"
	done
	printf '#!/bin/sh\necho "init network $*" >>/test/mob.rec\n' >"$R/test/network.rec"
	chmod 0755 -- "$R"/test/stub/* "$R/test/network.rec"
}

# cases KIND SCRIPT [CASE...]: mob or guard cases with SCRIPT (a name under /test)
cases() {
	local kind=$1 script=$2 rc=0
	shift 2
	if [ "$kind" = mob ]; then
		# the recording uci, ubus, ifup, ifdown and network script only for the hook's cases
		in_root /bin/sh -c 'for c in uci ubus ifup ifdown; do cp /test/stub/$c.rec /test/stub/$c; done
			cp /etc/init.d/network /test/network.real && cp /test/network.rec /etc/init.d/network
			sh /test/mob.sh "$@"; rc=$?
			cp /test/network.real /etc/init.d/network
			rm -f /test/stub/uci /test/stub/ubus /test/stub/ifup /test/stub/ifdown
			exit $rc' sh "/test/$script" "$@" || rc=$?
	else
		in_root /bin/sh /test/guard.sh "/test/$script" "$@" || rc=$?
	fi
	return "$rc"
}

# planted KIND NAME RUN WANT: the cases RUN with the plant NAME: exactly WANT must fail
planted() {
	local out got
	# shellcheck disable=SC2086 # RUN is a list of case names
	out=$(cases "$1" "$2" $3) || true
	got=$(printf '%s\n' "$out" | sed -n 's/^FAIL \([^:]*\):.*/\1/p' | LC_ALL=C sort | paste -sd' ' -)
	if [ "$got" = "$4" ]; then
		echo "PASS plant-$2 (fails, as it must: $4)"
	else
		printf '%s\nFAIL plant-%s: failed: %s; wanted: %s\n' "$out" "$2" "${got:-none}" "$4"
		return 1
	fi
}

# boot_text DIR: lines of the boot and hotplug files under DIR that reboot, restart or reload the
# network, call out to the network, or sleep (U-R29); the data-stick hook and worker may sleep
boot_text() {
	local d=$1 f
	local cmd='(^|[;&|({]|then|do|else)[[:space:]]*'
	for f in "$d"/etc/init.d/* "$d"/etc/uci-defaults/* "$d"/etc/hotplug.d/*/* "$d"/usr/libexec/* "$d"/usr/sbin/*; do
		[ -f "$f" ] || continue
		grep -nHE "${cmd}(reboot|poweroff|halt|reload_config|wget|uclient-fetch|curl|nc|ping|ping6|nslookup|/etc/init\.d/network|/sbin/reboot)([[:space:]]|$)" -- "$f" | grep -vE '^[^:]*:[0-9]+:[[:space:]]*#' || true
		# the data stick hook and worker, and nmb-wifi (its bounded wait in set; never run at boot)
		case "$f" in */etc/hotplug.d/block/50-nmb-data | */usr/libexec/* | */usr/sbin/*) continue ;; esac
		grep -nHE "${cmd}sleep([[:space:]]|$)" -- "$f" | grep -vE '^[^:]*:[0-9]+:[[:space:]]*#' || true
	done
	for f in "$d"/etc/init.d/*; do
		[ -f "$f" ] || continue
		local s
		s=$(sed -n 's/^START=\([0-9]*\)$/\1/p' "$f")
		case "${f##*/}" in nmb-guard) [ -n "$s" ] && [ "$s" -lt 19 ] || echo "$f: START=${s:-none}, not below 19" ;; esac
	done
}

pc_cases() {
	local out p="$T/plant-files"
	out=$(boot_text "$FILES")
	[ -z "$out" ] && echo 'PASS boot-text' || { printf 'FAIL boot-text:\n%s\n' "$out"; return 1; }
	cp -a -- "$FILES" "$p"
	sed -i 's|^\t/usr/libexec/nmb-ssh-guard$|&\n\treboot|' "$p/etc/init.d/nmb-guard"
	[ -n "$(boot_text "$p")" ] && echo 'PASS plant-reboot-in-init-script' || { echo 'FAIL plant-reboot-in-init-script: not seen'; return 1; }
	cp -- "$FILES/etc/init.d/nmb-guard" "$p/etc/init.d/nmb-guard"
	sed -i 's/^START=11$/START=50/' "$p/etc/init.d/nmb-guard"
	[ -n "$(boot_text "$p")" ] && echo 'PASS plant-guard-start-50' || { echo 'FAIL plant-guard-start-50: not seen'; return 1; }
	cp -- "$FILES/etc/init.d/nmb-guard" "$p/etc/init.d/nmb-guard"
	sed -i 's|^\[ "\$ACTION" = add \] \|\| exit 0$|&\nsleep 2|' "$p/etc/hotplug.d/net/50-nmb-mob"
	[ -n "$(boot_text "$p")" ] && echo 'PASS plant-sleep-in-hook' || { echo 'FAIL plant-sleep-in-hook: not seen'; return 1; }
}

# rcd: the image's rc.common makes the guard's link S11 and it sorts before firewall, dropbear, network
rcd() {
	local l
	in_root /etc/init.d/nmb-guard enable || { echo 'FAIL guard-rc-link: enable failed'; return 1; }
	l=$(cd "$R/etc/rc.d" && ls S??nmb-guard 2>/dev/null || true)
	if [ "$l" = S11nmb-guard ] && [ "$(cd "$R/etc/rc.d" && ls S* | LC_ALL=C sort | sed -n '/^S..nmb-guard$/q;/^S..\(firewall\|dropbear\|network\)$/p')" = '' ]; then
		echo 'PASS guard-rc-link (S11nmb-guard, before S19firewall, S19dropbear, S20network)'
	else
		echo "FAIL guard-rc-link: ${l:-none}"
		return 1
	fi
}

cp -a -- "$ROOTFS" "$R"
chmod -R u+w -- "$R"
cp -a -- "$FILES/." "$R/"
mkdir -p -- "$R/test" "$R/tmp/run" "$R/dev" "$R/proc" "$R/sys"
stubs
cp -- "$HERE/mob-cases.sh" "$R/test/mob.sh"
cp -- "$HERE/guard-cases.sh" "$R/test/guard.sh"
cp -- "$HOOK" "$R/test/mob.orig"
cp -- "$GUARD" "$R/test/guard.orig"
cp -- "$FILES/etc/config/dropbear" "$R/test/dropbear.orig"
cp -- "$HERE/mob-a33.plant" "$R/test/mob.a33"
plant mob.nodriver "$HOOK" '/^case "\${drv##\*\/}" in$/,/^esac$/d'
plant guard.nolanfix "$GUARD" 's/^\t\tcheck_lanfix "\$net" "\$dev"$/\t\t:/'
plant guard.nozone "$GUARD" 's/^\t\tcheck_zone "\$dev"$/\t\t:/'
plant guard.nodropbear "$GUARD" 's/^\tcheck_dropbear$/\t:/'
plant guard.nokey "$GUARD" 's/^\tcheck_key$/\t:/'
plant guard.nowireless "$GUARD" 's/^\tcheck_wireless$/\t:/'
plant guard.keyoverwrite "$GUARD" 's/^\t\tprintf .%s\\n. "\$line" >>"\$G_KEYS" || ok=0$/\t\tprintf "%s\\n" "$line" >"$G_KEYS" || ok=0/'
plant guard.stops "$GUARD" 's/^exit 0$/exit 1/'

rc=0
cases mob mob.orig || rc=1
cases guard guard.orig || rc=1
rcd || rc=1
pc_cases || rc=1
[ "$rc" = 0 ] || { echo 'guard-selftest: FAILED'; exit 1; }
planted mob mob.a33 'renamed-rndis_host renamed-cdc_ether add-twice-one-rename' 'add-twice-one-rename renamed-cdc_ether renamed-rndis_host' || rc=1
planted mob mob.nodriver 'other-driver-untouched usb-ethernet-untouched no-driver-link-untouched renamed-cdc_ncm' 'no-driver-link-untouched other-driver-untouched usb-ethernet-untouched' || rc=1
planted guard guard.nolanfix 'all-good-writes-nothing lanfix-missing-is-made-again lanfix-with-gateway lanfix-owner-address-kept all-at-once' 'all-at-once lanfix-missing-is-made-again lanfix-owner-address-kept lanfix-with-gateway' || rc=1
planted guard guard.nozone 'all-good-writes-nothing lanfix-in-no-zone lanfix-in-a-reject-zone no-zone-lan' 'lanfix-in-a-reject-zone lanfix-in-no-zone no-zone-lan' || rc=1
planted guard guard.nodropbear 'all-good-writes-nothing dropbear-with-interface dropbear-password-on dropbear-file-missing' 'dropbear-file-missing dropbear-password-on dropbear-with-interface' || rc=1
planted guard guard.nokey 'all-good-writes-nothing key-file-missing key-file-mode key-extra-owner-line-kept' 'key-file-missing key-file-mode' || rc=1
planted guard guard.nowireless 'all-good-writes-nothing wireless-0644 wireless-absent-stays-absent' 'wireless-0644' || rc=1
planted guard guard.keyoverwrite 'key-file-missing key-without-the-image-line key-owner-line-without-newline' 'key-owner-line-without-newline key-without-the-image-line' || rc=1
planted guard guard.stops 'all-good-writes-nothing network-unreadable-repairs-nothing' 'all-good-writes-nothing network-unreadable-repairs-nothing' || rc=1
[ "$rc" = 0 ] || { echo 'guard-selftest: FAILED (plants)'; exit 1; }
echo 'guard-selftest: all cases passed'
