#!/bin/sh
# The tethering hook cases of brief RT-1043u 6.4 (U-R26, U-R27; findings F-2, F-3), run by
# guard-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace) with its
# busybox. /sys/class/net is a fake tree in the copy: each device a folder whose device/driver is
# a link to a driver folder. ip is a recording stub that renames the fake entry (mode in
# /test/ip.mode: ok, or fail: the call fails, as for a device that is up); uci, ubus, ifup, ifdown,
# logger and /etc/init.d/network are recording stubs too. The hook is sourced in a subshell, the
# way hotplug-call runs the files of /etc/hotplug.d/net.
# Usage: mob-cases.sh [HOOK [CASE...]]   (HOOK: a planted hook; CASE: only these)
# Prints PASS or FAIL per case and "DONE all" at the end; exit 1 when one failed.
# shellcheck shell=sh disable=SC3040,SC2015,SC1090 # busybox ash has pipefail; "check && pass || fail";
# the sourced file is the one under test
set -euo pipefail

readonly HOOK="${1:-/test/mob.orig}"
[ "$#" -eq 0 ] || shift
readonly ONLY=" $* "
readonly NET=/sys/class/net
readonly REC=/test/mob.rec
readonly RESULT=/tmp/mob.result
export PATH="/test/stub:$PATH"

pass() { echo "PASS $1"; }
want() { [ "$ONLY" = '  ' ] || case "$ONLY" in *" $1 "*) true ;; *) false ;; esac; }
fail() { echo "FAIL $1: $2"; }

# dev NAME DRIVER: a fake device made by DRIVER (the link is absolute: NAME may hold ../ or /)
dev() {
	mkdir -p "$NET/$1/device" "/sys/bus/usb/drivers/$2"
	ln -s "/sys/bus/usb/drivers/$2" "$NET/$1/device/driver"
}
reset() {
	rm -rf /sys/class /sys/bus "$REC"
	mkdir -p "$NET"
	: >"$REC"
	echo ok >/test/ip.mode
	dev eth0 ag71xx
}
# hook ACTION NAME: the hook as hotplug-call runs it; prints its exit status
hook() {
	rc=0
	(
		ACTION=$1 INTERFACE=$2
		export ACTION INTERFACE
		. "$HOOK"
	) >/dev/null 2>&1 || rc=$?
	echo "$rc"
}
# forbidden: a call the hook must never make (U-R26)
forbidden() { grep -E '^(uci|ubus|ifup|ifdown|init) ' "$REC" || true; }
calls() { grep -c "^$1 " "$REC" || true; }

# mob_case NAME CHECK [ARG]: the function CHECK (with ARG) holds after the steps the case made, no
# forbidden call was made, the hook ended with 0 every time
mob_case() {
	f=$(forbidden)
	if [ -n "$f" ]; then
		fail "$1" "forbidden calls: $(echo "$f" | tr '\n' ';')"
	elif [ "$rcs" != 0 ]; then
		fail "$1" "exit $rcs"
	elif "$2" "${3:-}"; then
		pass "$1"
	else
		fail "$1" "state: $2 ${3:-} (calls: $(tr '\n' ';' <"$REC"))"
	fi
}

renamed() { [ -d "$NET/mob0" ] && [ ! -e "$NET/$1" ] && [ "$(calls ip)" = 1 ] && grep -qx "ip link set dev $1 name mob0" "$REC"; }
untouched() { [ -d "$NET/$1" ] && [ "$(calls ip)" = 0 ]; }

k_quiet() { renamed usb0 && [ "$(calls logger)" = 0 ]; }
k_second() { untouched usb1 && [ -d "$NET/mob0" ]; }
k_logged() { [ -d "$NET/usb0" ] && [ "$(calls logger)" = 1 ] && grep -qx "logger -t nmb-mob tethering device not renamed to mob0, left unused" "$REC"; }
k_nothing() { untouched usb0 && [ ! -s "$REC" ]; }
k_true() { true; }

cases() {
	for d in rndis_host cdc_ether cdc_ncm; do
		reset; dev usb0 "$d"; rcs=$(hook add usb0)
		mob_case "renamed-$d" k_quiet
	done
	reset; dev enx0a0b0c0d0e0f cdc_ncm; rcs=$(hook add enx0a0b0c0d0e0f)
	mob_case renamed-long-kernel-name renamed enx0a0b0c0d0e0f
	reset; dev usb0 qmi_wwan; rcs=$(hook add usb0)
	mob_case other-driver-untouched untouched usb0
	reset; dev eth1 r8152; rcs=$(hook add eth1)
	mob_case usb-ethernet-untouched untouched eth1
	reset; mkdir -p "$NET/usb0"; rcs=$(hook add usb0)
	mob_case no-driver-link-untouched untouched usb0
	reset; dev mob0 rndis_host; dev usb1 cdc_ether; rcs=$(hook add usb1)
	mob_case second-device-stays-unconfigured k_second
	reset; dev mob0 rndis_host; rcs=$(hook add mob0)
	mob_case mob0-itself-no-call untouched mob0
	reset; dev usb0 rndis_host; echo fail >/test/ip.mode; rcs=$(hook add usb0)
	mob_case rename-fails-one-log-line k_logged
	# each odd name has a device with a tethering driver at the path it names, so that only the
	# name check stands between it and a rename
	# shellcheck disable=SC2016 # the names are literal
	for n in 'us b0' 'usb0;x' '$(x)' 'a/b' '../x' 'u*'; do
		reset; dev "$n" rndis_host; rcs=$(hook add "$n")
		[ "$(calls ip)" = 0 ] || rcs=renamed
		mob_case "odd-name-refused:$n" k_true
	done
	reset; dev abcdefghijklmnop rndis_host; rcs=$(hook add abcdefghijklmnop)
	[ "$(calls ip)" = 0 ] || rcs=renamed
	mob_case name-of-16-bytes-refused k_true
	reset; dev usb0 rndis_host; rcs=$(hook add ''); mob_case empty-name-refused untouched usb0
	reset; dev usb0 rndis_host; rcs=$(hook remove usb0); mob_case remove-does-nothing k_nothing
	reset; dev usb0 rndis_host; rcs=$(hook move usb0); mob_case move-does-nothing k_nothing
	reset; dev usb0 rndis_host; rcs=$(hook add usb0); r=$(hook add usb0); [ "$r" = 0 ] || rcs=$r
	mob_case add-twice-one-rename renamed usb0
}

: >"$RESULT"
cases >"$RESULT.all"
while IFS= read -r line; do
	name=${line#* }
	name=${name%%: *}
	name=${name%% (*}
	case "$name" in odd-name-refused:*) name=odd-names-refused ;; esac
	! want "$name" || printf '%s\n' "$line" >>"$RESULT"
done <"$RESULT.all"
echo 'DONE all' >>"$RESULT"
cat "$RESULT"
! grep -q '^FAIL' "$RESULT" || exit 1
