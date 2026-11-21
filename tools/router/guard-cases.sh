#!/bin/sh
# The boot guard cases of brief RT-1043u 6.4 (U-R28; finding F-4), run by guard-selftest.sh inside
# a copy of the 22.03.7 rootfs (chroot in a user namespace) under the image's own uci and busybox.
# Each case writes a fixture of /etc/config (network, firewall, dropbear, wireless), /etc/dropbear
# and a fake /rom, runs the guard, and asks for its result: exit 0, exactly the repair words it
# wants in /var/run/nmb-guard/repaired, the state after it, and that a second run changes nothing
# (no file of /etc/config or /etc/dropbear differs by checksum, mode, owner or modification time,
# and no word is added). logger is a recording stub (/test/stub).
# Usage: guard-cases.sh [SCRIPT [CASE...]]   (SCRIPT: a planted guard; CASE: only these)
# Prints PASS or FAIL per case; exit 1 when one failed.
# shellcheck shell=sh disable=SC3040,SC2015,SC2016,SC2034 # busybox ash has pipefail; "check && pass || fail";
# the checks are single-quoted texts run by eval, which also reads the values they name
set -eu

readonly SCRIPT="${1:-/test/guard.orig}"
[ "$#" -eq 0 ] || shift
readonly ONLY=" $* "
readonly KEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGd1YXJkdGVzdGtleWd1YXJkdGVzdGtleWd1YXJk nmb-image'
readonly OWNERKEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIG93bmVyb3duZXJvd25lcm93bmVyb3duZXJv owner-extra'
readonly RUNW=/var/run/nmb-guard/repaired
readonly LOG=/test/guard.log
export PATH="/test/stub:$PATH"

pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }
# want NAME: the case is to be run (all of them when none is named)
want() { [ "$ONLY" = '  ' ] || case "$ONLY" in *" $1 "*) true ;; *) false ;; esac; }

net_good() {
	cat >/etc/config/network <<'EOF'
config interface 'loopback'
	option device 'lo'
	option proto 'static'
	option ipaddr '127.0.0.1'
	option netmask '255.0.0.0'

config device
	option name 'br-lan'
	option type 'bridge'
	list ports 'eth0.1'

config interface 'lan'
	option device 'br-lan'
	option proto 'dhcp'
	option metric '10'

config interface 'lanfix'
	option device 'br-lan'
	option proto 'static'
	option ipaddr '192.168.243.1'
	option netmask '255.255.255.0'
	option metric '900'

config interface 'wan'
	option device 'eth0.2'
	option proto 'dhcp'
EOF
}

fw_good() {
	cat >/etc/config/firewall <<'EOF'
config defaults
	option input 'ACCEPT'
	option output 'ACCEPT'
	option forward 'REJECT'

config zone
	option name 'lan'
	list network 'lan'
	list network 'lan6'
	list network 'lanfix'
	option input 'ACCEPT'
	option output 'ACCEPT'
	option forward 'ACCEPT'
	list device 'br-lan'

config zone
	option name 'wan'
	list network 'wan'
	option input 'REJECT'
	option output 'ACCEPT'
	option forward 'REJECT'
	list device 'eth0.2'

config zone 'nmb_mob'
	option input 'REJECT'
	option output 'ACCEPT'
	option forward 'REJECT'
	list network 'mob'
	list device 'mob0'
	option name 'mob'
EOF
}

# fixture: everything as a converged image leaves it
fixture() {
	rm -rf /etc/config/wireless /etc/dropbear /rom /var/run/nmb-guard "$LOG"
	net_good
	fw_good
	mkdir -p /rom/etc/config /rom/etc/dropbear
	cp /test/dropbear.orig /rom/etc/config/dropbear
	cp /test/dropbear.orig /etc/config/dropbear
	printf '%s\n' "$KEY" >/rom/etc/dropbear/authorized_keys
	mkdir -m 0700 /etc/dropbear
	printf '%s\n' "$KEY" >/etc/dropbear/authorized_keys
	chmod 0600 /etc/dropbear/authorized_keys
	chmod 0644 /etc/config/network /etc/config/firewall /etc/config/dropbear
	chown -R 0:0 /etc/config /etc/dropbear
	touch -d '2026-01-01 00:00:00' /etc/config/* /etc/dropbear /etc/dropbear/*
}

# snap: checksum, mode, owner and time of every file the guard may write
snap() {
	for f in /etc/config/* /etc/dropbear /etc/dropbear/*; do
		[ -e "$f" ] || [ -L "$f" ] || continue
		if [ -f "$f" ]; then s=$(md5sum <"$f" | cut -d' ' -f1); else s=dir; fi
		# shellcheck disable=SC2012 # ls -lnd --full-time is the busybox way to mode, owner and time
		echo "$f $s $(ls -lnd --full-time "$f" 2>/dev/null | awk '{ print $1, $3, $4, $6, $7 }')"
	done
}

words() { if [ -f "$RUNW" ]; then sort "$RUNW" | xargs; fi; }

# run: the guard; prints its exit status
run() {
	rc=0
	sh "$SCRIPT" >/dev/null 2>&1 || rc=$?
	echo "$rc"
}

# guard_case NAME WORDS CHECK: after the fixture changes the case made, the guard runs: it must end
# with 0, repair exactly WORDS (sorted, blank-joined; "" for none), leave CHECK true, and a second
# run must change nothing at all
guard_case() {
	name=$1 wanted=$2 check=$3
	want "$name" || return 0
	rc=$(run)
	[ "$rc" = 0 ] || { fail "$name" "exit $rc"; return 0; }
	got=$(words)
	[ "$got" = "$wanted" ] || { fail "$name" "repaired '$got', wanted '$wanted'"; return 0; }
	eval "$check" || { fail "$name" "state after the run: $check"; return 0; }
	[ -z "$wanted" ] || [ "$(grep -c "^repaired " "$LOG" 2>/dev/null)" = "$(echo "$wanted" | wc -w)" ] ||
		{ fail "$name" 'not one log line per repair'; return 0; }
	before=$(snap)
	sleep 1
	rc=$(run)
	[ "$rc" = 0 ] && [ "$(snap)" = "$before" ] && [ "$(words)" = "$got" ] ||
		{ fail "$name" 'the second run changed something'; return 0; }
	pass "$name"
}

u() { uci -q get "$1" 2>/dev/null || true; }
fixok() {
	[ "$(u network.lanfix)" = interface ] && [ "$(u network.lanfix.proto)" = static ] &&
		[ "$(u network.lanfix.device)" = br-lan ] && [ -z "$(u network.lanfix.gateway)" ] &&
		[ -n "$(u network.lanfix.ipaddr)" ] && [ -n "$(u network.lanfix.netmask)" ]
}
lan_untouched() { [ "$(u network.lan.proto)" = dhcp ] && [ "$(u network.lan.device)" = br-lan ] && [ "$(u network.wan.device)" = eth0.2 ]; }
# key_ok: the image's line is there, the modes are right
key_ok() {
	grep -qxF "$KEY" /etc/dropbear/authorized_keys && [ ! -L /etc/dropbear/authorized_keys ] &&
		[ -n "$(find /etc/dropbear -maxdepth 0 -user 0 -group 0 -perm 0700)" ] &&
		[ -n "$(find /etc/dropbear/authorized_keys -maxdepth 0 -user 0 -group 0 -perm 0600)" ]
}
db_is_rom() { cmp -s /etc/config/dropbear /rom/etc/config/dropbear; }

c_all_good() {
	fixture
	before=$(snap)
	sleep 1
	rc=$(run)
	if [ "$rc" = 0 ] && [ "$(snap)" = "$before" ] && [ ! -e "$RUNW" ] && [ ! -s "$LOG" ]; then
		pass all-good-writes-nothing
	else
		fail all-good-writes-nothing "exit $rc; repaired '$(words)'; a file changed or a line was logged"
	fi
}

c_lanfix() {
	fixture; uci -q delete network.lanfix; uci commit network
	guard_case lanfix-missing-is-made-again lanfix 'fixok && [ "$(u network.lanfix.ipaddr)" = 192.168.243.1 ] && [ "$(u network.lanfix.netmask)" = 255.255.255.0 ] && lan_untouched'
	fixture; uci set network.lanfix.proto=dhcp; uci commit network
	guard_case lanfix-wrong-proto lanfix 'fixok && [ "$(u network.lanfix.ipaddr)" = 192.168.243.1 ]'
	fixture; uci set network.lanfix.gateway=192.168.243.254; uci commit network
	guard_case lanfix-with-gateway lanfix 'fixok'
	fixture; uci set network.lanfix.device=eth0.2; uci commit network
	guard_case lanfix-on-another-device lanfix 'fixok && lan_untouched'
	fixture; uci -q delete network.lanfix.device; uci commit network
	guard_case lanfix-without-device lanfix 'fixok'
	fixture; uci set network.lanfix.ipaddr=10.9.8.1; uci set network.lanfix.netmask=255.255.0.0
	uci set network.lanfix.device=eth9; uci commit network
	guard_case lanfix-owner-address-kept lanfix 'fixok && [ "$(u network.lanfix.ipaddr)" = 10.9.8.1 ] && [ "$(u network.lanfix.netmask)" = 255.255.0.0 ]'
	fixture; uci -q delete network.lanfix.netmask; uci commit network
	guard_case lanfix-without-netmask lanfix 'fixok && [ "$(u network.lanfix.netmask)" = 255.255.255.0 ]'
	fixture; uci set network.lanfix.ipaddr=10.1.1.1; uci set network.lanfix.netmask=255.0.0.0; uci commit network
	guard_case lanfix-owner-address-is-good '' 'fixok && [ "$(u network.lanfix.ipaddr)" = 10.1.1.1 ]'
}

zone_with() { uci -q show firewall | grep -q "^firewall\.$1\.$2=.*'$3'"; }
c_zone() {
	fixture; uci del_list firewall.@zone[0].network=lanfix; uci commit firewall
	guard_case lanfix-in-no-zone zone 'zone_with "@zone\[0\]" network lanfix && ! uci -q get firewall.nmb_fix >/dev/null'
	fixture; uci del_list firewall.@zone[0].device=br-lan; uci commit firewall
	guard_case lan-zone-without-the-device zone 'zone_with "@zone\[0\]" device br-lan && [ "$(uci -q show firewall | grep -c "device=.*br-lan")" = 1 ]'
	fixture; uci set firewall.@zone[0].input=REJECT; uci commit firewall
	guard_case lanfix-in-a-reject-zone zone '[ "$(u firewall.nmb_fix.name)" = nmbfix ] && [ "$(u firewall.nmb_fix.input)" = ACCEPT ] && [ "$(u firewall.nmb_fix.forward)" = REJECT ] && zone_with nmb_fix device br-lan && zone_with nmb_fix network lanfix && [ "$(u firewall.@zone[0].input)" = REJECT ]'
	fixture; uci set firewall.@zone[0].name=inside; uci del_list firewall.@zone[0].network=lanfix; uci commit firewall
	guard_case no-zone-lan zone '[ "$(u firewall.nmb_fix.name)" = nmbfix ] && zone_with nmb_fix network lanfix && [ "$(u firewall.@zone[0].name)" = inside ]'
	fixture; uci del_list firewall.@zone[0].network=lanfix
	uci batch <<'EOF'
set firewall.own=zone
set firewall.own.input='ACCEPT'
add_list firewall.own.network='lanfix'
add_list firewall.own.device='br-lan'
set firewall.own.name='own'
commit firewall
EOF
	guard_case lanfix-in-an-owner-zone '' '! uci -q get firewall.nmb_fix >/dev/null'
	fixture; uci -q delete firewall.@zone[0].network; uci set firewall.@zone[0].network='lan lanfix'; uci commit firewall
	guard_case lanfix-in-an-old-space-list '' 'true'
}

c_dropbear() {
	fixture; uci set dropbear.@dropbear[0].Interface=lan; uci commit dropbear
	guard_case dropbear-with-interface dropbear 'db_is_rom'
	fixture; uci set dropbear.@dropbear[0].enable=0; uci commit dropbear
	guard_case dropbear-disabled dropbear 'db_is_rom'
	fixture; uci set dropbear.@dropbear[0].PasswordAuth=on; uci commit dropbear
	guard_case dropbear-password-on dropbear 'db_is_rom'
	fixture; uci set dropbear.@dropbear[0].RootPasswordAuth=on; uci commit dropbear
	guard_case dropbear-root-password-on dropbear 'db_is_rom'
	fixture; uci set dropbear.@dropbear[0].Port=2222; uci commit dropbear
	guard_case dropbear-other-port dropbear 'db_is_rom'
	fixture; uci set dropbear.@dropbear[0].RootLogin=0; uci commit dropbear
	guard_case dropbear-no-root-login dropbear 'db_is_rom'
	fixture; rm /etc/config/dropbear
	guard_case dropbear-file-missing dropbear 'db_is_rom'
	fixture; uci add dropbear dropbear >/dev/null; uci set dropbear.@dropbear[1].Port=2022
	uci set dropbear.@dropbear[1].Interface=wan; uci commit dropbear
	guard_case dropbear-owner-second-section-kept '' '[ "$(u dropbear.@dropbear[1].Port)" = 2022 ]'
}

c_key() {
	fixture; rm /etc/dropbear/authorized_keys
	guard_case key-file-missing key 'key_ok'
	fixture; : >/etc/dropbear/authorized_keys
	guard_case key-file-empty key 'key_ok && [ "$(wc -l </etc/dropbear/authorized_keys)" = 1 ]'
	fixture; printf '%s\n' "$OWNERKEY" >/etc/dropbear/authorized_keys
	guard_case key-without-the-image-line key 'key_ok && grep -qxF "$OWNERKEY" /etc/dropbear/authorized_keys'
	fixture; printf '%s' "$OWNERKEY" >/etc/dropbear/authorized_keys
	guard_case key-owner-line-without-newline key 'key_ok && grep -qxF "$OWNERKEY" /etc/dropbear/authorized_keys && [ "$(wc -l </etc/dropbear/authorized_keys)" = 2 ]'
	fixture; printf '%s\n' "$OWNERKEY" >>/etc/dropbear/authorized_keys
	guard_case key-extra-owner-line-kept '' 'grep -qxF "$OWNERKEY" /etc/dropbear/authorized_keys && key_ok'
	fixture; chmod 0644 /etc/dropbear/authorized_keys
	guard_case key-file-mode key 'key_ok'
	fixture; chown 372:372 /etc/dropbear/authorized_keys
	guard_case key-file-owner key 'key_ok'
	fixture; chmod 0755 /etc/dropbear
	guard_case key-folder-mode key 'key_ok'
	fixture; rm -rf /etc/dropbear
	guard_case key-folder-missing key 'key_ok'
	fixture; printf '%s\n' "$OWNERKEY" >/test/keys.elsewhere; rm /etc/dropbear/authorized_keys
	ln -s /test/keys.elsewhere /etc/dropbear/authorized_keys
	guard_case key-file-a-link key 'key_ok && grep -qxF "$OWNERKEY" /etc/dropbear/authorized_keys && [ "$(cat /test/keys.elsewhere)" = "$OWNERKEY" ]'
}

c_wireless() {
	fixture; printf "config wifi-device 'radio0'\n\toption disabled '1'\n" >/etc/config/wireless; chmod 0644 /etc/config/wireless
	guard_case wireless-0644 wireless '[ -n "$(find /etc/config/wireless -perm 0600 -user 0)" ]'
	fixture; printf "config wifi-device 'radio0'\n" >/etc/config/wireless; chmod 0600 /etc/config/wireless; chown 372:372 /etc/config/wireless
	guard_case wireless-other-owner wireless '[ -n "$(find /etc/config/wireless -perm 0600 -user 0 -group 0)" ]'
	fixture
	guard_case wireless-absent-stays-absent '' '[ ! -e /etc/config/wireless ]'
}

c_never_stops() {
	fixture; printf 'config interface lan\n\toption device "br-lan\n' >/etc/config/network
	n=$(md5sum </etc/config/network)
	guard_case network-unreadable-repairs-nothing '' '[ "$(md5sum </etc/config/network)" = "$n" ] && ! uci -q get firewall.nmb_fix >/dev/null'
	fixture; uci -q delete network.lan.device; uci -q delete network.lanfix; uci commit network
	guard_case no-lan-device-leaves-lanfix-alone '' '! uci -q get network.lanfix >/dev/null'
	fixture; uci set network.lan.device='br lan'; uci -q delete network.lanfix; uci commit network
	guard_case odd-lan-device-leaves-lanfix-alone '' '! uci -q get network.lanfix >/dev/null'
	fixture; rm -rf /rom; rm /etc/config/dropbear /etc/dropbear/authorized_keys
	rc=$(run)
	[ "$rc" = 0 ] && [ ! -e /etc/config/dropbear ] && grep -q '^could not repair dropbear$' "$LOG" &&
		grep -q '^could not repair key$' "$LOG" && pass no-rom-ends-with-0 || fail no-rom-ends-with-0 "exit $rc"
	fixture; uci -q delete network.lanfix; uci commit network; rm /etc/config/dropbear; chmod 0644 /etc/dropbear/authorized_keys
	guard_case all-at-once 'dropbear key lanfix' 'fixok && db_is_rom && key_ok'
}

{
for c in all_good lanfix zone dropbear key wireless never_stops; do
	"c_$c"
done
echo 'DONE all'
} | while read -r st name rest; do
	if [ "$st" = DONE ] || [ "$ONLY" = '  ' ] || case "$ONLY" in *" ${name%:} "*) true ;; *) false ;; esac; then
		echo "$st $name${rest:+ $rest}"
	fi
done | tee /tmp/guard.result
! grep -q '^FAIL' /tmp/guard.result && grep -qx 'DONE all' /tmp/guard.result || { echo 'cases: one failed, or they did not run to their end'; exit 1; }
