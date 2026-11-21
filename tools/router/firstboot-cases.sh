#!/bin/sh
# The first-boot cases of brief RT-1043a3 9.4 (owner decisions 2026-11-20), run by
# hotplug-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace), all under
# the image's own uci. /etc/board.json is written by the image's own board_detect and board.d
# scripts for the board name tplink,tl-wr1043nd-v1 (on the device the name comes from the kernel's
# device tree; no flash here, so the file has no MAC addresses); the stock configuration is what
# the image's config_generate and firewall file give for it. /etc/uci-defaults/90-nmb-identity
# runs the way /lib/functions.sh uci_apply_defaults runs it: sourced in a subshell inside its
# folder, removed when it ends with 0, then "uci commit".
# The rule under test (third check, M3): the router's only way in is ssh over the LAN ports, so
# after a failure at ANY uci call the LAN must still carry a fixed address (static_on_lan), the
# owner's settings must be untouched once both markers are set, and the next boot without a
# failure must end at: lan DHCP, lanfix, both markers (converged). The walks fail every uci call
# of a boot in turn, by its number, in four ways (see t_uci).
# Fourth check (M2): the lanfix marker set and no lanfix in flash is repaired (c_repair: the
# three states the check found, an owner's removal that must stay, a guessed bridge name), and a
# boot that does not finish says why in one line of the system log (c_log; logger is recorded).
# Usage: firstboot-cases.sh [SCRIPT [CASE...]]   (SCRIPT: a planted copy; CASE: only these)
# Prints PASS or FAIL per case; exit 1 when one failed.
# shellcheck shell=sh disable=SC3040,SC2015,SC1091,SC2317 # busybox ash has pipefail; "check && pass ||
# fail": pass is an echo and never fails; the sourced script is the one under test, and it reaches
# t_uci through the function uci that boot defines for it
set -euo pipefail

readonly SCRIPT="${1:-/test/identity.orig}"
[ "$#" -eq 0 ] || shift
readonly ONLY=" $* "
readonly KEPT=/etc/uci-defaults/90-nmb-identity
readonly NL='
'
failed=0
T_MODE=none
T_AT=0

pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}
want() { [ "$ONLY" = '  ' ] || case "$ONLY" in *" $1 "*) true ;; *) false ;; esac }

# t_uci ARGS...: the uci the script under test calls. Call number T_AT (or, with T_AT=/TEXT, the
# first batch whose lines hold TEXT) goes wrong the way T_MODE says: fail (status 1, nothing
# done), silent (status 0, nothing done, nothing printed), half (a batch: only the first half of
# its lines, so without its commit; status 0), nocommit (a batch without its commit line: the
# flash was not written). half and nocommit leave other calls than a batch alone.
t_uci() {
	read -r t_n </tmp/t-calls
	t_n=$((t_n + 1))
	echo "$t_n" >/tmp/t-calls
	t_batch=0
	case " $* " in
	*" batch "*)
		t_batch=1
		while IFS= read -r t_l; do printf '%s\n' "$t_l"; done >/tmp/t-batch.in
		;;
	esac
	[ "$t_batch" = 0 ] || echo "$t_n" >>/tmp/t-batches
	t_hit=0
	case "$T_AT" in
	/*) [ "$t_batch" = 1 ] && [ ! -e /tmp/t-hit ] && grep -qF -- "${T_AT#/}" /tmp/t-batch.in && t_hit=1 ;;
	*) [ "$t_n" = "$T_AT" ] && t_hit=1 ;;
	esac
	[ "$t_hit" = 0 ] || : >/tmp/t-hit
	case "$t_hit$T_MODE$t_batch" in
	1fail?) return 1 ;;
	1silent?) return 0 ;;
	1half1) head -n "$(($(wc -l </tmp/t-batch.in) / 2))" /tmp/t-batch.in | /sbin/uci "$@"; return 0 ;;
	1nocommit1) grep -v '^commit ' /tmp/t-batch.in | /sbin/uci "$@"; return 0 ;;
	?*1) /sbin/uci "$@" </tmp/t-batch.in ;;
	*) /sbin/uci "$@" ;;
	esac
}

# boot [MODE AT]: one boot. The device's boot script has no "set -e", "set -u" or pipefail: the
# script runs here without them too, so that it ends where its own lines end it. A sysupgrade
# brings the file again (bring). calls: how many uci calls the script made.
bring() { cp "$SCRIPT" "$KEPT"; }
boot() {
	T_MODE=${1:-none} T_AT=${2:-0}
	echo 0 >/tmp/t-calls
	rm -f /tmp/t-hit /tmp/t-batches
	: >/tmp/t-log
	[ ! -e "$KEPT" ] || {
		(
			set +eu +o pipefail
			uci() { t_uci "$@"; }
			logger() { echo "$*" >>/tmp/t-log; }
			cd /etc/uci-defaults && . ./90-nmb-identity
		) && rm -f "$KEPT"
	} || true
	/sbin/uci commit 2>/dev/null || true
	read -r calls </tmp/t-calls
	dump
}

# fresh: the stock configuration of a first boot, nothing waiting in /tmp/.uci.
fresh() {
	rm -rf /tmp/.uci "$KEPT"
	cp /test/stock/network /test/stock/system /test/stock/firewall /etc/config/
	cp /test/stock/board.json /etc/board.json
}

# dump: the three files as uci shows them (D_N, D_F, D_S); val TEXT KEY; zone NAME: its networks.
dump() {
	D_N=$(/sbin/uci -q show network) || D_N=''
	D_F=$(/sbin/uci -q show firewall) || D_F=''
	D_S=$(/sbin/uci -q show system) || D_S=''
}
# (in the shell itself: every tool started here is a MIPS program under emulation)
val() {
	v="$NL$1$NL"
	case "$v" in *"$NL$2="*) ;; *) return 0 ;; esac
	v=${v#*"$NL$2="}
	v=${v%%"$NL"*}
	v=${v#\'}
	v=${v%\'}
	while :; do
		case "$v" in *"' '"*) v="${v%%"' '"*} ${v#*"' '"}" ;; *) break ;; esac
	done
	printf '%s\n' "$v"
}
net() { val "$D_N" "network.$1"; }
sys() { val "$D_S" "system.$1"; }
zone() {
	z="$NL$D_F$NL"
	case "$z" in *"].name='$1'$NL"*) ;; *) return 0 ;; esac
	z=${z%%"].name='$1'$NL"*}
	z=${z##*"${NL}firewall.@zone["}
	case "$z" in '' | *[!0-9]*) return 0 ;; esac
	val "$D_F" "firewall.@zone[$z].network"
}
in_zone() { case " $(zone "$1") " in *" $2 "*) true ;; *) false ;; esac }
waiting() {
	for w in /tmp/.uci/*; do
		[ ! -s "$w" ] || return 0
	done
	return 1
}
hash_config() { md5sum /etc/config/network /etc/config/firewall /etc/config/system; ! waiting || echo waiting; }
state() { echo "lan $(net lan.proto)/$(net lan.ipaddr)@$(net lan.device) lanfix $(net lanfix.proto)/$(net lanfix.ipaddr)@$(net lanfix.device) zone '$(zone lan)' host $(sys '@system[0].hostname') markers id=$(sys nmb.identity) lanfix=$(sys nmb.lanfix) kept=$([ -e "$KEPT" ] && echo yes || echo no)"; }

# static_on_lan [DEVICE]: a fixed address somebody knows is configured on the LAN: lan itself is
# static with an address on the stock bridge, or lanfix is static with address and mask on the
# bridge (or DEVICE) AND in the firewall's lan zone (outside it the stock firewall rejects ssh).
static_on_lan() {
	if [ "$(net lan.proto)" = static ] && [ -n "$(net lan.ipaddr)" ] && [ "$(net lan.device)" = br-lan ]; then return 0; fi
	[ "$(net lanfix.proto)" = static ] && [ -n "$(net lanfix.ipaddr)" ] && [ -n "$(net lanfix.netmask)" ] &&
		[ "$(net lanfix.device)" = "${1:-br-lan}" ] && in_zone lan lanfix
}
lanfix_set() {
	[ "$(net lanfix)" = interface ] && [ "$(net lanfix.proto)" = static ] && [ "$(net lanfix.device)" = "${1:-br-lan}" ] &&
		[ "$(net lanfix.ipaddr)" = 192.168.243.1 ] && [ "$(net lanfix.netmask)" = 255.255.255.0 ] && in_zone lan lanfix
}
stock_lan() { [ "$(net lan.proto)" = static ] && [ "$(net lan.ipaddr)" = 192.168.1.1 ] && [ "$(net lan.netmask)" = 255.255.255.0 ]; }
converged() {
	lanfix_set && [ "$(net lan.proto)" = dhcp ] && [ -z "$(net lan.ipaddr)" ] && [ -z "$(net lan.netmask)" ] &&
		[ "$(net mob.proto)$(net mob.metric)" = dhcp20 ] && [ "$(net wwan.proto)$(net wwan.metric)" = dhcp30 ] &&
		[ "$(zone wan)" = 'wan wan6 mob wwan' ] && [ "$(zone lan)" = 'lan lanfix' ] && [ "$(sys '@system[0].hostname')" = nmb ] &&
		[ "$(sys nmb.identity)$(sys nmb.lanfix)" = 11 ] && [ ! -e "$KEPT" ] && ! waiting
}
# owner: the owner's own settings on a probe that is set up
owner() {
	/sbin/uci -q batch <<'UCI'
set network.lan.proto='static'
set network.lan.ipaddr='192.168.7.9'
set network.lan.netmask='255.255.255.0'
set network.mob.metric='5'
set network.lanfix.ipaddr='192.168.250.1'
set system.@system[0].hostname='cellar'
UCI
	/sbin/uci commit
}

c_stock() {
	fresh
	dump
	stock_lan && [ "$(net lan.device)" = br-lan ] && [ "$(zone lan)" = lan ] &&
		grep -q '"lan": {' /etc/board.json && tr -d ' \t\n' </etc/board.json | grep -q '"network":{"lan":{"device":"eth0.1","protocol":"static"}' &&
		pass stock-config || fail stock-config "config_generate gave: $(state); board.json: $(tr -d ' \t\n' </etc/board.json | cut -c1-600)"
}

c_first() {
	fresh
	bring
	boot
	converged && pass first-boot-identity || fail first-boot-identity "$(state) wan zone '$(zone wan)'"
	[ "$(printf '%s\n' "$D_N" | grep -c '^network\.lanfix')" = 5 ] && lanfix_set &&
		pass lan-fixed-address || fail lan-fixed-address "$(printf '%s\n' "$D_N" | grep '^network\.lanfix' | tr '\n' ' ') zone: $(zone lan)"
	[ -z "$(/sbin/uci -q get dhcp.lanfix || true)" ] && ! grep -qs lanfix /etc/config/dhcp && [ -z "$(net lanfix.gateway)" ] &&
		[ -z "$(net lanfix.dns)" ] && pass lanfix-no-dhcp-server-gateway-dns ||
		fail lanfix-no-dhcp-server-gateway-dns 'a DHCP section, a gateway or a DNS server is set for lanfix'
}

# the owner's own settings, then the boot after a sysupgrade that kept them: nothing changes
c_second() {
	fresh
	bring
	boot
	owner
	before=$(hash_config)
	bring
	boot
	[ "$(hash_config)" = "$before" ] && [ ! -e "$KEPT" ] && [ "$calls" = 1 ] && pass second-run-changes-nothing ||
		fail second-run-changes-nothing "$(state), $calls uci calls"
}

# network.lan.device is missing (third check, M3). The stock bridge's device section is there:
# lanfix is set on br-lan, but the stock address stays, nothing is marked and the script stays,
# boot after boot; when the name is there the next boot does everything. Without the device
# section: the same on the lan device board.json names. Without board.json too: nothing changes.
c_no_lan_device() {
	bad=''
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci commit
	bring
	for b in 1 2 3; do
		boot
		static_on_lan && lanfix_set && stock_lan && [ -z "$(sys nmb.identity)$(sys nmb.lanfix)" ] && [ -e "$KEPT" ] || bad="$bad boot$b($(state))"
	done
	/sbin/uci set network.lan.device='br-lan'
	/sbin/uci commit
	boot
	converged || bad="$bad with-the-name($(state))"
	[ -z "$bad" ] && pass no-lan-device-stock-bridge || fail no-lan-device-stock-bridge "$bad"
	bad=''
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci -q delete 'network.@device[0]'
	/sbin/uci commit
	bring
	boot
	static_on_lan eth0.1 && lanfix_set eth0.1 && stock_lan && [ -z "$(sys nmb.identity)$(sys nmb.lanfix)" ] && [ -e "$KEPT" ] || bad="$(state)"
	[ -z "$bad" ] && pass no-lan-device-board-json || fail no-lan-device-board-json "$bad"
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci -q delete 'network.@device[0]'
	/sbin/uci commit
	rm -f /etc/board.json
	dump
	before=$(hash_config)
	bring
	boot
	[ "$(hash_config)" = "$before" ] && stock_lan && [ -e "$KEPT" ] && pass no-lan-device-no-name-changes-nothing ||
		fail no-lan-device-no-name-changes-nothing "$(state)"
}

# the lanfix marker is set but lanfix has no address (or is not in the lan zone) and the identity
# part is still to do: the stock address must stay. (Until the fourth check a third kind was here,
# lanfix gone altogether; that state is now repaired: lanfix-remade-after-network-file-made-anew.)
c_gate() {
	bad=''
	for kind in no-address not-in-zone; do
		fresh
		bring
		boot fail '/system.nmb.identity'
		case "$kind" in
		no-address) /sbin/uci -q delete network.lanfix.ipaddr ;;
		not-in-zone) /sbin/uci -q del_list 'firewall.@zone[0].network=lanfix' ;;
		esac
		/sbin/uci -q batch <<'UCI'
set network.lan.proto='static'
set network.lan.ipaddr='192.168.1.1'
set network.lan.netmask='255.255.255.0'
UCI
		/sbin/uci commit
		boot
		static_on_lan && stock_lan && [ -z "$(sys nmb.identity)" ] && [ -e "$KEPT" ] || bad="$bad $kind($(state))"
	done
	[ -z "$bad" ] && pass stock-address-kept-without-lanfix || fail stock-address-kept-without-lanfix "$bad"
}

# half_done: a first boot that did everything but its last batch (the identity marker): lan is a
# DHCP client, lanfix is there and marked, the script is kept.
half_done() {
	fresh
	bring
	boot fail '/system.nmb.identity'
}
# no_fixed: what the fourth check found: the lanfix marker alone, lan a DHCP client, no lanfix:
# no fixed address on the LAN at all.
no_fixed() {
	dump
	[ "$(net lan.proto)" = dhcp ] && [ -z "$(net lanfix)" ] && ! static_on_lan && [ "$(sys nmb.lanfix)" = 1 ] && [ -z "$(sys nmb.identity)" ]
}
# repaired NAME PRE: PRE says whether the state before the boot was the one meant; then one boot
# must end converged (lanfix 192.168.243.1/24 on the bridge, in the lan zone, both markers).
repaired() {
	boot
	[ "$2" = 1 ] && converged && pass "$1" || fail "$1" "the state before the boot was $([ "$2" = 1 ] && echo right || echo WRONG); after it: $(state)"
}

# (1) the network file loses its tail (lanfix, mob, wwan) after lan became a DHCP client and
# before the identity marker was written
c_repair_tail() {
	half_done
	sed -i "/^config interface 'lanfix'\$/,\$d" /etc/config/network
	pre=0
	no_fixed && [ -z "$(net mob)" ] && [ -n "$(net wan)" ] && pre=1
	repaired lanfix-remade-after-network-file-lost-its-tail "$pre"
}
# (2) the network file is emptied and the image's config_generate makes the stock one again,
# with the lanfix marker set
c_repair_regenerated() {
	half_done
	: >/etc/config/network
	/bin/config_generate >/dev/null
	dump
	pre=0
	stock_lan && [ -z "$(net lanfix)" ] && [ "$(sys nmb.lanfix)" = 1 ] && [ -z "$(sys nmb.identity)" ] && cmp -s /etc/config/network /test/stock/network && pre=1
	repaired lanfix-remade-after-network-file-made-anew "$pre"
}
# (3) lanfix and the identity marker are removed while lan is a DHCP client
c_repair_removed() {
	fresh
	bring
	boot
	/sbin/uci -q delete network.lanfix
	/sbin/uci -q delete system.nmb.identity
	/sbin/uci commit
	bring
	pre=0
	no_fixed && pre=1
	repaired lanfix-remade-after-removal-with-the-identity-marker "$pre"
}
# the exception: both markers set (the probe is set up) and the owner removed lanfix: it stays
# removed, nothing is written, one uci call
c_repair_owner() {
	fresh
	bring
	boot
	/sbin/uci -q delete network.lanfix
	/sbin/uci -q del_list 'firewall.@zone[0].network=lanfix'
	/sbin/uci commit
	before=$(hash_config)
	bring
	boot
	[ "$(hash_config)" = "$before" ] && [ -z "$(net lanfix)" ] && [ ! -e "$KEPT" ] && [ "$calls" = 1 ] &&
		pass lanfix-removed-by-owner-stays-removed || fail lanfix-removed-by-owner-stays-removed "$(state), $calls uci calls"
}
# the repair with a guessed bridge name (the stock network file again, without network.lan.device):
# lanfix is made on the guess, the marker is taken back, the stock address stays, boot after boot;
# with the name the next boot does everything
c_repair_guessed() {
	bad=''
	half_done
	cp /test/stock/network /etc/config/network
	/sbin/uci -q delete network.lan.device
	/sbin/uci commit
	dump
	stock_lan && [ -z "$(net lanfix)" ] && [ "$(sys nmb.lanfix)" = 1 ] || bad="before($(state))"
	for b in 1 2; do
		boot
		static_on_lan && lanfix_set && stock_lan && [ -z "$(sys nmb.identity)$(sys nmb.lanfix)" ] && [ -e "$KEPT" ] || bad="$bad boot$b($(state))"
	done
	/sbin/uci set network.lan.device='br-lan'
	/sbin/uci commit
	boot
	converged || bad="$bad with-the-name($(state))"
	[ -z "$bad" ] && pass lanfix-remade-on-a-guessed-name-not-marked || fail lanfix-remade-on-a-guessed-name-not-marked "$bad"
}

# logged TEXT: the boot wrote exactly one line to the system log, with the tag and with TEXT
logged() {
	[ "$(wc -l </tmp/t-log)" = 1 ] && grep -q '^-t nmb-identity not finished, the next boot tries again: ' /tmp/t-log && grep -qF -- "$1" /tmp/t-log
}
# a boot that ends without both parts done says why, in one line; a boot that finishes, and a
# boot with both markers set, say nothing
c_log() {
	bad=''
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci -q delete 'network.@device[0]'
	/sbin/uci commit
	rm -f /etc/board.json
	bring
	boot
	logged 'no name for the LAN bridge' || bad="$bad no-name($(cat /tmp/t-log))"
	fresh
	printf "config broken 'x\n" >>/etc/config/system
	bring
	boot
	logged 'the system configuration cannot be read' || bad="$bad unparsable($(cat /tmp/t-log))"
	half_done
	logged 'the identity marker' || bad="$bad identity-marker($(cat /tmp/t-log))"
	/sbin/uci -q delete network.lanfix.ipaddr
	/sbin/uci commit
	boot
	logged 'lanfix has no address; the stock address stays' || bad="$bad no-address($(cat /tmp/t-log))"
	fresh
	bring
	boot
	[ ! -s /tmp/t-log ] && converged || bad="$bad first-boot($(cat /tmp/t-log))"
	bring
	boot
	[ ! -s /tmp/t-log ] && [ ! -e "$KEPT" ] || bad="$bad both-markers($(cat /tmp/t-log))"
	[ -z "$bad" ] && pass ends-unfinished-with-one-log-line || fail ends-unfinished-with-one-log-line "$bad"
}

# one_fault NAME MODE TEXT WANT: the batch that holds TEXT goes wrong; right after that boot WANT
# (a function) must hold with a fixed address on the LAN and the script kept; the next boot converges.
one_fault() {
	fresh
	bring
	boot "$2" "/$3"
	first=$(state)
	ok=1
	[ -e /tmp/t-hit ] && static_on_lan && "$4" && [ -e "$KEPT" ] || ok=0
	boot
	[ "$ok" = 1 ] && converged && pass "$1" || fail "$1" "after the failing boot: $first; after the next: $(state)"
}
no_lanfix_marker() { [ -z "$(sys nmb.lanfix)" ] && stock_lan; }
no_identity_marker() { [ -z "$(sys nmb.identity)" ]; }

# /etc/config/system cannot be parsed (a hand edit): the markers cannot be read, which is not "not
# set". Nothing is changed and the script stays; with the file repaired the owner's settings are
# as they were and the script goes.
c_unparsable() {
	fresh
	printf "config broken 'x\n" >>/etc/config/system
	before=$(hash_config)
	bring
	boot
	[ "$(hash_config)" = "$before" ] && [ -e "$KEPT" ] && pass unparsable-system-first-boot-changes-nothing ||
		fail unparsable-system-first-boot-changes-nothing "$(state)"
	fresh
	bring
	boot
	owner
	cp /etc/config/system /tmp/t-system
	printf "config broken 'x\n" >>/etc/config/system
	before=$(hash_config)
	bring
	boot
	ok=1
	[ "$(hash_config)" = "$before" ] && [ -e "$KEPT" ] || ok=0
	cp /tmp/t-system /etc/config/system
	before=$(hash_config)
	boot
	[ "$ok" = 1 ] && [ "$(hash_config)" = "$before" ] && [ ! -e "$KEPT" ] && [ "$(net lanfix.ipaddr)" = 192.168.250.1 ] &&
		pass unparsable-system-owner-settings-kept || fail unparsable-system-owner-settings-kept "$(state)"
}

# walk_fresh MODE: a first boot from the stock configuration with uci call N going wrong, for
# every N the boot has (half and nocommit: every batch); after it a fixed address is on the LAN
# and the script is kept unless all is done; the next boot converges.
walk_fresh() {
	bad='' count=0
	fresh
	bring
	boot
	total=$calls
	list=$(seq 1 "$total")
	case "$1" in half | nocommit) list=$(cat /tmp/t-batches) ;; esac
	for n in $list; do
		fresh
		bring
		boot "$1" "$n"
		count=$((count + 1))
		[ -e /tmp/t-hit ] || bad="$bad N=$n(call-not-reached)"
		static_on_lan || bad="$bad N=$n(no-fixed-address:$(state))"
		[ -e "$KEPT" ] || converged || bad="$bad N=$n(script-gone-though-not-done:$(state))"
		boot
		converged || bad="$bad N=$n(next-boot-not-converged:$(state))"
	done
	[ -z "$bad" ] && [ "$count" -ge 5 ] && pass "walk-first-boot-$1 ($count of $total uci calls)" || fail "walk-first-boot-$1" "$count walked:$bad"
}

# walk_owner MODE: both markers set and the owner's settings: whatever call goes wrong, nothing
# changes, and the next boot changes nothing either.
walk_owner() {
	bad='' n=0
	fresh
	bring
	boot
	owner
	before=$(hash_config)
	while :; do
		n=$((n + 1))
		bring
		boot "$1" "$n"
		[ -e /tmp/t-hit ] || break
		[ "$(hash_config)" = "$before" ] && static_on_lan || bad="$bad N=$n($(state))"
		boot
		[ "$(hash_config)" = "$before" ] && [ ! -e "$KEPT" ] || bad="$bad N=$n(next-boot:$(state))"
	done
	[ -z "$bad" ] && [ "$n" -ge 2 ] && pass "walk-owner-settings-$1 ($((n - 1)) uci calls)" || fail "walk-owner-settings-$1" "$bad"
}

# walk_identity_only: the identity marker alone (lanfix is still to do) and the owner's lan and
# hostname: whatever call goes wrong, those stay; the next boot sets lanfix and both markers.
walk_identity_only() {
	bad='' n=0
	while :; do
		n=$((n + 1))
		fresh
		bring
		boot
		/sbin/uci -q batch <<'UCI'
delete system.nmb.lanfix
delete network.lanfix
del_list firewall.@zone[0].network='lanfix'
set network.lan.proto='static'
set network.lan.ipaddr='192.168.7.9'
set network.lan.netmask='255.255.255.0'
set system.@system[0].hostname='cellar'
UCI
		/sbin/uci commit
		bring
		boot fail "$n"
		[ -e /tmp/t-hit ] || break
		static_on_lan && [ "$(net lan.ipaddr)" = 192.168.7.9 ] && [ "$(sys '@system[0].hostname')" = cellar ] || bad="$bad N=$n($(state))"
		boot
		lanfix_set && [ "$(net lan.ipaddr)" = 192.168.7.9 ] && [ "$(sys '@system[0].hostname')" = cellar ] &&
			[ "$(sys nmb.identity)$(sys nmb.lanfix)" = 11 ] && [ ! -e "$KEPT" ] || bad="$bad N=$n(next-boot:$(state))"
	done
	[ -z "$bad" ] && [ "$n" -ge 5 ] && pass "walk-identity-marker-only ($((n - 1)) uci calls)" || fail walk-identity-marker-only "$bad"
}

# the stock files, once: board.json by the image's board_detect, the configuration by its config_generate
mkdir -p /tmp/lock /tmp/run /tmp/sysinfo /test/stock
if [ ! -e /test/stock/network ]; then
	echo 'tplink,tl-wr1043nd-v1' >/tmp/sysinfo/board_name
	echo 'TP-Link TL-WR1043ND v1' >/tmp/sysinfo/model
	rm -f /etc/board.json /etc/config/network /etc/config/system "$KEPT"
	/bin/board_detect
	cp /test/firewall.orig /etc/config/firewall
	/bin/config_generate >/dev/null
	cp /etc/board.json /etc/config/network /etc/config/system /etc/config/firewall /test/stock/
fi

! want stock-config || c_stock
! want first-boot || c_first
! want second-run || c_second
! want no-lan-device || c_no_lan_device
! want gate || c_gate
! want repair-tail || c_repair_tail
! want repair-regenerated || c_repair_regenerated
! want repair-removed || c_repair_removed
! want repair-owner || c_repair_owner
! want repair-guessed || c_repair_guessed
! want log || c_log
! want zone-fault || one_fault lanfix-not-marked-without-zone-entry fail "network='lanfix'" no_lanfix_marker
! want half-fault || one_fault lanfix-half-written-not-accepted half network.lanfix.ipaddr no_lanfix_marker
! want identity-fault || one_fault identity-not-marked-when-its-batch-fails silent "network.lan.proto='dhcp'" no_identity_marker
! want unparsable || c_unparsable
! want walk-identity-only || walk_identity_only
for m in fail silent half nocommit; do
	! want "walk-fresh-$m" || walk_fresh "$m"
done
for m in fail silent; do
	! want "walk-owner-$m" || walk_owner "$m"
done
exit "$failed"
