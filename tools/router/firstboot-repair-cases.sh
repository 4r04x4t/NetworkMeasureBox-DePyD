#!/bin/sh
# The second part of firstboot-cases.sh (sourced by it, inside the copy of the 22.03.7 rootfs; its
# helpers boot, fresh, bring, dump, net, sys, the predicates and want are used here): the findings
# of the fourth and fifth check on /etc/uci-defaults/90-nmb-identity (M2).
# The lanfix marker set, the identity marker not, and lanfix missing or NOT COMPLETE in flash:
# lanfix is written again whole (c_repair_*: the network file cut at every line boundary of the
# lanfix section, emptied and made anew, lanfix removed, the repair's own batch cut and then
# committed by the boot); the stock address goes only when lanfix is complete
# (c_gate_netmask); an owner's removal with both markers set stays; on a guessed bridge name the
# marker is taken back before lanfix is written and lan is never touched (c_repair_guessed,
# c_guessed_complete, and walk_guessed: the script killed before every uci call of that repair).
# A boot that does not finish says why, and what lan is then, in one line of the system log
# (c_log; logger is a recording function in boot).
# shellcheck shell=sh disable=SC3040,SC2015,SC2154,SC2034 # busybox ash has pipefail; "check && pass
# || fail": pass is an echo and never fails; sourced: the helpers and their variables are
# firstboot-cases.sh's
set -euo pipefail

readonly SAVED=/tmp/t-saved

# save NAME / restore NAME: the three configuration files of a state, kept and put back (nothing
# waiting in /tmp/.uci, the script brought again), so that a walk does not boot to its start
# every time.
save() {
	mkdir -p "$SAVED/$1"
	cp /etc/config/network /etc/config/system /etc/config/firewall "$SAVED/$1/"
}
restore() {
	rm -rf /tmp/.uci
	cp "$SAVED/$1/network" "$SAVED/$1/system" "$SAVED/$1/firewall" /etc/config/
	cp /test/stock/board.json /etc/board.json
	bring
}

# half_done: a first boot that did everything but its last batch (the identity marker): lan is a
# DHCP client, lanfix is there and marked, the script is kept.
half_done() {
	fresh
	bring
	boot fail '/system.nmb.identity'
}
# lanfix_only: a first boot that stopped after the lanfix part: lanfix is there and marked, lan
# still has the stock address.
lanfix_only() {
	fresh
	bring
	boot fail '/network.mob=interface'
}
# no_fixed: the lanfix marker alone, lan a DHCP client, no complete lanfix: no fixed address on
# the LAN at all.
no_fixed() {
	dump
	[ "$(net lan.proto)" = dhcp ] && ! static_on_lan && [ "$(sys nmb.lanfix)" = 1 ] && [ -z "$(sys nmb.identity)" ]
}
# repaired NAME PRE: PRE says whether the state before the boot was the one meant; then one boot
# must end converged (lanfix 192.168.243.1/24 on the bridge, in the lan zone, both markers).
repaired() {
	boot
	[ "$2" = 1 ] && converged && pass "$1" || fail "$1" "the state before the boot was $([ "$2" = 1 ] && echo right || echo WRONG); after it: $(state)"
}
# keep_lanfix_lines STATE K: the network file of the saved STATE, cut after the K-th line of its
# lanfix section (0: before the section; 1: its header alone; 2: proto; 3: device; 4: ipaddr; 5:
# netmask, the whole section) - what a file that lost its tail at a line boundary holds
keep_lanfix_lines() {
	restore "$1"
	at=$(grep -n "^config interface 'lanfix'\$" "$SAVED/$1/network")
	at=${at%%:*}
	head -n "$((at - 1 + $2))" "$SAVED/$1/network" >/etc/config/network
}

# (1) the network file loses its tail after lan became a DHCP client and before the identity
# marker was written: cut before the lanfix section and after each of its five lines. With less
# than the whole section there is no fixed address before the boot; one boot converges.
c_repair_tail() {
	bad=''
	half_done
	save half
	[ "$(sed -n "/^config interface 'lanfix'\$/,/^\$/p" "$SAVED/half/network" | grep -c .)" = 5 ] || bad=' the-lanfix-section-is-not-five-lines'
	for k in 0 1 2 3 4 5; do
		keep_lanfix_lines half "$k"
		if [ "$k" = 5 ]; then
			dump
			static_on_lan && [ -z "$(net mob)" ] || bad="$bad cut$k(before:$(state))"
		else
			no_fixed || bad="$bad cut$k(before:$(state))"
		fi
		boot
		converged || bad="$bad cut$k($(state))"
	done
	[ -z "$bad" ] && pass 'lanfix-remade-after-network-file-lost-its-tail (6 cuts)' || fail lanfix-remade-after-network-file-lost-its-tail "$bad"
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
	no_fixed && [ -z "$(net lanfix)" ] && pre=1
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

# the gate (fifth check): lan still has the stock address, lanfix is marked and lost its netmask
# line (the file cut after ipaddr). After every boot a fixed address must be on the LAN: the
# stock one, or a COMPLETE lanfix in the lan zone. (With the repair the first boot converges; with
# the repair planted away the gate alone must hold the stock address: see the plants.)
c_gate_netmask() {
	bad=''
	lanfix_only
	save lanfix-only
	keep_lanfix_lines lanfix-only 4
	dump
	stock_lan && [ "$(net lanfix.ipaddr)" = 192.168.243.1 ] && [ -z "$(net lanfix.netmask)" ] && [ "$(sys nmb.lanfix)" = 1 ] || bad="before($(state))"
	for b in 1 2; do
		boot
		static_on_lan && { stock_lan || lanfix_set; } || bad="$bad boot$b($(state) netmask '$(net lanfix.netmask)')"
	done
	[ -z "$bad" ] && pass stock-address-not-removed-while-lanfix-has-no-netmask || fail stock-address-not-removed-while-lanfix-has-no-netmask "$bad"
}

# the repair's own batch is cut after its 4th of 6 lines (interface, proto, device, ipaddr: no
# netmask, no commit) and the boot's "uci commit" then writes that half to flash. From the stock
# network file (lan static) and from the file that lost its tail (lan DHCP): the cut boot keeps
# the script and, where it was there, the stock address; the next boot ends with a complete lanfix.
c_batch_cut() {
	bad=''
	for s in anew tail; do
		half_done
		case "$s" in
		anew) cp /test/stock/network /etc/config/network ;;
		tail) sed -i "/^config interface 'lanfix'\$/,\$d" /etc/config/network ;;
		esac
		boot cut4 '/network.lanfix=interface'
		[ -e /tmp/t-hit ] && [ -e "$KEPT" ] && [ "$(net lanfix.ipaddr)" = 192.168.243.1 ] && [ -z "$(net lanfix.netmask)" ] && [ -z "$(sys nmb.identity)" ] ||
			bad="$bad $s-cut-boot($(state))"
		[ "$s" = tail ] || stock_lan || bad="$bad $s-cut-boot-stock-address-gone($(state))"
		boot
		converged || bad="$bad $s-next-boot($(state) netmask '$(net lanfix.netmask)')"
	done
	[ -z "$bad" ] && pass lanfix-batch-cut-then-committed-is-remade || fail lanfix-batch-cut-then-committed-is-remade "$bad"
}

# guessed: the saved state of a repair on a guessed bridge name: the lanfix marker set, the stock
# network file again, without network.lan.device (the bridge's device section is there).
guessed() {
	half_done
	cp /test/stock/network /etc/config/network
	/sbin/uci -q delete network.lan.device
	/sbin/uci commit
	save guessed
	dump
	stock_lan && [ -z "$(net lanfix)" ] && [ "$(sys nmb.lanfix)" = 1 ]
}
# on_the_guess: what every boot on a guessed name must leave: the stock address, lanfix complete
# on the guess and let in, nothing marked, the script kept
on_the_guess() { stock_lan && static_on_lan && lanfix_set && [ -z "$(sys nmb.identity)$(sys nmb.lanfix)" ] && [ -e "$KEPT" ]; }

# the repair with a guessed bridge name: lanfix is made on the guess, the marker is taken back,
# the stock address stays, boot after boot; with the name the next boot does everything
c_repair_guessed() {
	bad=''
	guessed || bad="before($(state))"
	for b in 1 2; do
		boot
		on_the_guess || bad="$bad boot$b($(state))"
	done
	/sbin/uci set network.lan.device='br-lan'
	/sbin/uci commit
	boot
	converged || bad="$bad with-the-name($(state))"
	[ -z "$bad" ] && pass lanfix-remade-on-a-guessed-name-not-marked || fail lanfix-remade-on-a-guessed-name-not-marked "$bad"
}
# lanfix is complete and marked, lan has the stock address, and network.lan.device is lost: the
# name is a guess, so lan is not touched, whatever the marker says
c_guessed_complete() {
	bad=''
	lanfix_only
	/sbin/uci -q delete network.lan.device
	/sbin/uci commit
	dump
	stock_lan && lanfix_set && [ "$(sys nmb.lanfix)" = 1 ] || bad="before($(state))"
	for b in 1 2; do
		boot
		stock_lan && lanfix_set && [ -z "$(sys nmb.identity)" ] && [ -e "$KEPT" ] || bad="$bad boot$b($(state))"
	done
	[ -z "$bad" ] && pass guessed-name-with-a-complete-lanfix-keeps-the-stock-address || fail guessed-name-with-a-complete-lanfix-keeps-the-stock-address "$bad"
}
# walk_guessed: the script is killed before uci call N of the repair on a guessed name, for every
# N that boot has. Right after the kill: the stock address is there, the identity marker is not,
# and never both a lanfix section and the lanfix marker (the marker goes before lanfix is
# written). The next boot ends on_the_guess; with the name the boot after it converges.
walk_guessed() {
	bad='' n=0
	guessed || bad="before($(state))"
	while :; do
		n=$((n + 1))
		restore guessed
		boot kill "$n"
		[ -e /tmp/t-hit ] || break
		stock_lan && [ -z "$(sys nmb.identity)" ] && [ -e "$KEPT" ] || bad="$bad N=$n(after-the-kill:$(state))"
		[ -z "$(net lanfix)" ] || [ -z "$(sys nmb.lanfix)" ] || bad="$bad N=$n(lanfix-on-the-guess-and-its-marker:$(state))"
		boot
		on_the_guess || bad="$bad N=$n(next-boot:$(state))"
		/sbin/uci set network.lan.device='br-lan'
		/sbin/uci commit
		boot
		converged || bad="$bad N=$n(with-the-name:$(state))"
	done
	[ -z "$bad" ] && [ "$n" -ge 9 ] && pass "walk-guessed-repair-kill ($((n - 1)) uci calls)" || fail walk-guessed-repair-kill "$((n - 1)) walked:$bad"
}

# logged TEXT...: the boot wrote exactly one line to the system log, with the tag and with every
# TEXT, and the line does not promise a stock address
logged() {
	[ "$(wc -l </tmp/t-log)" = 1 ] && grep -q '^-t nmb-identity not finished, the next boot tries again: ' /tmp/t-log || return 1
	! grep -q 'stock address stays' /tmp/t-log || return 1
	for l in "$@"; do
		grep -qF -- "$l" /tmp/t-log || return 1
	done
}
# a boot that ends without both parts done says why and what lan is then (static with its
# address, or a DHCP client: fifth check), in one line; a boot that finishes, and a boot with both
# markers set, say nothing
c_log() {
	bad=''
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci -q delete 'network.@device[0]'
	/sbin/uci commit
	rm -f /etc/board.json
	bring
	boot
	logged 'no name for the LAN bridge' '; lan has its static address' || bad="$bad no-name($(cat /tmp/t-log))"
	fresh
	printf "config broken 'x\n" >>/etc/config/system
	bring
	boot
	logged 'the system configuration cannot be read' '; lan has its static address' || bad="$bad unparsable($(cat /tmp/t-log))"
	half_done
	logged 'the identity marker' '; lan is a DHCP client' || bad="$bad identity-marker($(cat /tmp/t-log))"
	/sbin/uci -q del_list 'firewall.@zone[0].network=lanfix'
	/sbin/uci commit
	boot
	logged 'lanfix is not in the lan zone of the firewall' '; lan is a DHCP client' || bad="$bad not-in-zone($(cat /tmp/t-log))"
	fresh
	bring
	boot
	[ ! -s /tmp/t-log ] && converged || bad="$bad first-boot($(cat /tmp/t-log))"
	bring
	boot
	[ ! -s /tmp/t-log ] && [ ! -e "$KEPT" ] || bad="$bad both-markers($(cat /tmp/t-log))"
	[ -z "$bad" ] && pass ends-unfinished-with-one-log-line || fail ends-unfinished-with-one-log-line "$bad"
}

! want repair-tail || c_repair_tail
! want repair-regenerated || c_repair_regenerated
! want repair-removed || c_repair_removed
! want repair-owner || c_repair_owner
! want gate-netmask || c_gate_netmask
! want batch-cut || c_batch_cut
! want repair-guessed || c_repair_guessed
! want guessed-complete || c_guessed_complete
! want guessed-walk || walk_guessed
! want log || c_log
