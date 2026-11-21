#!/bin/sh
# The tethering hook cases of brief RT-1043u 6.4 (U-R26, U-R27; findings F-2, F-3), run by
# guard-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace) with its
# busybox. /sys/class/net is a fake tree in the copy: each device a folder whose device/driver is
# a link to a driver folder. ip is a recording stub that renames the fake entry (mode in
# /test/ip.mode: ok, or fail: the call fails, as for a device that is up); uci, ubus, ifup, ifdown,
# logger and /etc/init.d/network are recording stubs too. The hook is sourced in a subshell, the
# way hotplug-call runs the files of /etc/hotplug.d/net.
# Usage: mob-cases.sh [HOOK [CASE...]]   (HOOK: a planted hook; CASE: only these)
# Prints PASS or FAIL per case; exit 1 when one failed.
# shellcheck shell=sh disable=SC2015,SC1090,SC2016 # "check && pass || fail"; the sourced file is under
# test; the checks are single-quoted texts run by eval
set -eu

readonly HOOK="${1:-/test/mob.orig}"
[ "$#" -eq 0 ] || shift
readonly ONLY=" $* "
readonly NET=/sys/class/net
readonly REC=/test/mob.rec
export PATH="/test/stub:$PATH"

pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }

# dev NAME DRIVER: a fake device made by DRIVER
dev() {
	mkdir -p "$NET/$1/device" "/sys/bus/usb/drivers/$2"
	ln -s "../../../../bus/usb/drivers/$2" "$NET/$1/device/driver"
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

# mob_case NAME CHECK: CHECK holds after the steps the case made, no forbidden call was made, the
# hook ended with 0 every time
mob_case() {
	f=$(forbidden)
	if [ -n "$f" ]; then
		fail "$1" "forbidden calls: $(echo "$f" | tr '\n' ';')"
	elif [ "$rcs" != 0 ]; then
		fail "$1" "exit $rcs"
	elif eval "$2"; then
		pass "$1"
	else
		fail "$1" "state: $2 (calls: $(tr '\n' ';' <"$REC"))"
	fi
}

renamed() { [ -d "$NET/mob0" ] && [ ! -e "$NET/$1" ] && [ "$(calls ip)" = 1 ] && grep -qx "ip link set dev $1 name mob0" "$REC"; }
untouched() { [ -d "$NET/$1" ] && [ "$(calls ip)" = 0 ]; }

cases() {
	for d in rndis_host cdc_ether cdc_ncm; do
		reset; dev usb0 "$d"; rcs=$(hook add usb0)
		mob_case "renamed-$d" 'renamed usb0 && [ "$(calls logger)" = 0 ]'
	done
	reset; dev enx0a0b0c0d0e0f cdc_ncm; rcs=$(hook add enx0a0b0c0d0e0f)
	mob_case renamed-long-kernel-name 'renamed enx0a0b0c0d0e0f'
	reset; dev usb0 qmi_wwan; rcs=$(hook add usb0)
	mob_case other-driver-untouched 'untouched usb0'
	reset; dev eth1 r8152; rcs=$(hook add eth1)
	mob_case usb-ethernet-untouched 'untouched eth1'
	reset; mkdir -p "$NET/usb0"; rcs=$(hook add usb0)
	mob_case no-driver-link-untouched 'untouched usb0'
	reset; dev mob0 rndis_host; dev usb1 cdc_ether; rcs=$(hook add usb1)
	mob_case second-device-stays-unconfigured 'untouched usb1 && [ -d "$NET/mob0" ]'
	reset; dev mob0 rndis_host; rcs=$(hook add mob0)
	mob_case mob0-itself-no-call 'untouched mob0'
	reset; dev usb0 rndis_host; echo fail >/test/ip.mode; rcs=$(hook add usb0)
	mob_case rename-fails-one-log-line '[ -d "$NET/usb0" ] && [ "$(calls logger)" = 1 ] && grep -qx "logger -t nmb-mob tethering device not renamed to mob0, left unused" "$REC"'
	rcs=0
	for n in 'us b0' 'usb0;x' '$(x)' 'a/b' '../x' 'abcdefghijklmnop'; do
		reset; dev odd rndis_host
		r=$(hook add "$n"); [ "$r" = 0 ] || rcs=$r
		[ "$(calls ip)" = 0 ] || rcs=calls
	done
	mob_case odd-names-refused 'true'
	reset; dev usb0 rndis_host; rcs=$(hook add ''); mob_case empty-name-refused 'untouched usb0'
	reset; dev usb0 rndis_host; rcs=$(hook remove usb0); mob_case remove-does-nothing 'untouched usb0 && [ ! -s "$REC" ]'
	reset; dev usb0 rndis_host; rcs=$(hook move usb0); mob_case move-does-nothing 'untouched usb0 && [ ! -s "$REC" ]'
	reset; dev usb0 rndis_host; rcs=$(hook add usb0); r=$(hook add usb0); [ "$r" = 0 ] || rcs=$r
	mob_case add-twice-one-rename 'renamed usb0'
	echo 'DONE all'
}

cases | while read -r st name rest; do
	if [ "$st" = DONE ] || [ "$ONLY" = '  ' ] || case "$ONLY" in *" ${name%:} "*) true ;; *) false ;; esac; then
		echo "$st $name${rest:+ $rest}"
	fi
done | tee /tmp/mob.result
! grep -q '^FAIL' /tmp/mob.result && grep -qx 'DONE all' /tmp/mob.result || { echo 'cases: one failed, or they did not run to their end'; exit 1; }
