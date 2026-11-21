#!/bin/sh
# The second part of uplink-cases.sh (sourced by it, inside the copy of the 22.03.7 rootfs; its
# helpers boot, fresh, bring, first, dump, net, fw, sys, zone, sect, render, the predicates and
# want are used here): what 91-nmb-uplink leaves when a boot goes wrong.
# The rule above all others (the unit has no way back but ssh over its LAN ports): after a
# failure at ANY uci call, a kill before any call, or a batch cut after any of its lines,
#   cable_ok        the LAN carries a fixed address in a zone that accepts input, the default
#                   input policy accepts, and the dropbear file is the image's;
#   uplinks_closed  what is there for an uplink is closed: every other zone that has a name
#                   rejects input and names neither the LAN device nor a LAN network, a rule of
#                   NMB's that has a source zone is whole (every line of the first-boot text),
#                   and an uplink interface is there only with its zone;
#   the script is kept unless all is done, nothing of it is there before 90 is done, and the
#   next boot ends with the whole first-boot text.
# The firewall files these boots leave are printed by the image's fw4 (sample: once per new
# file; in the cut walks at the lines that matter): uplink-selftest.sh loads each on the PC and
# asks for ssh on the cable.
# shellcheck shell=sh disable=SC3040,SC2015,SC2154,SC2034 # busybox ash has pipefail; "check && pass
# || fail": pass is an echo and never fails; sourced: the helpers and their variables are
# uplink-cases.sh's
set -euo pipefail

static_on_lan() {
	if [ "$(net lan.proto)" = static ] && [ -n "$(net lan.ipaddr)" ] && [ "$(net lan.device)" = br-lan ]; then return 0; fi
	lanfix_set
}
cable_ok() {
	static_on_lan && [ "$(zone lan input)" = ACCEPT ] && [ "$(fw '@defaults[0].input')" = ACCEPT ] && has "$(zone lan network)" lan &&
		cmp -s /etc/config/dropbear /test/dropbear.orig
}
# uplinks_closed: see above; u_bad says what is open. One awk over the first-boot text and the
# firewall as uci shows it now (the shell itself would take a second for it, under emulation).
uplinks_closed() {
	u_bad=$(printf '%s\n' "$WANT" '#' "$D_F" | awk '
		function section(line) {
			line = substr(line, 10)
			sub(/[.=].*$/, "", line)
			return line
		}
		!now && $0 == "#" { now = 1; next }
		!now { if ($0 ~ /^firewall\./) { wanted[$0] = 1; lines_wanted[section($0)]++ }; next }
		{
			s = section($0)
			lines[s]++
			if (!($0 in wanted)) other[s] = 1
			i = index($0, "=")
			value[substr($0, 1, i - 1)] = substr($0, i + 1)
			if ($0 ~ /^firewall\.[^.]*=zone$/) zones[s] = 1
			if ($0 ~ /^firewall\.nmb_[^.]*\.src=/) with_source[s] = 1
		}
		END {
			for (s in with_source)
				if (other[s] || lines[s] != lines_wanted[s]) printf " rule-%s-has-a-source-zone-and-is-not-whole", s
			for (s in zones) {
				name = value["firewall." s ".name"]
				gsub(/\047/, "", name)
				if (name == "" || name == "lan") continue
				if (value["firewall." s ".input"] != "\047REJECT\047") printf " zone-%s-does-not-reject", name
				if ((" " value["firewall." s ".device"] " " value["firewall." s ".network"] " ") ~ / \047(br-lan|lan|lanfix|lan6)\047 /) printf " zone-%s-takes-the-lan", name
			}
		}')
	for u_n in wwan:wlan0 mob:mob0; do
		[ -n "$(net "${u_n%:*}")$(net "${u_n%:*}6")" ] || continue
		[ "$(zone "${u_n%:*}" input)/$(zone "${u_n%:*}" device)" = "REJECT/${u_n#*:}" ] || u_bad="$u_bad interface-${u_n%:*}-without-its-zone"
	done
	[ -z "$u_bad" ]
}
# uplink_same: the first-boot text but for the order of its lines
uplink_same() { [ "$(listing | sort)" = "$(printf '%s\n' "$WANT" | sort)" ] && wpad_off; }

# sample LABEL: fw4's print of the firewall file as it is now, once per new file
sample() {
	s_h=$(md5sum </etc/config/firewall)
	s_h=${s_h%% *}
	[ ! -e "$OUT.seen.$s_h" ] || return 0
	: >"$OUT.seen.$s_h"
	render "$OUT.walk-$1"
}
# after LABEL [nosample]: what must hold right after a boot that went wrong (adds to bad)
after() {
	[ -e /tmp/t-hit ] || bad="$bad $1(call-not-reached)"
	cable_ok || bad="$bad $1(cable:$(state))"
	uplinks_closed || bad="$bad $1(uplink-open:$u_bad)"
	[ -e "$K91" ] || uplink_result || bad="$bad $1(script-gone-though-not-done:$(state))"
	[ -z "$(sys nmb.uplink)" ] || uplink_same || bad="$bad $1(marked-though-not-done:$(state))"
	[ "$(sys nmb.identity)$(sys nmb.lanfix)" = 11 ] || untouched || bad="$bad $1(written-before-90-was-done:$(state))"
	[ "${2:-}" = nosample ] || sample "$1"
}
# logged91 TEXT: the uplink script wrote exactly one line to the system log, with its tag and TEXT
logged91() {
	[ "$(grep -c '^-t nmb-uplink ' /tmp/t-log)" = 1 ] && grep -q '^-t nmb-uplink not finished, the next boot tries again: ' /tmp/t-log &&
		grep '^-t nmb-uplink ' /tmp/t-log | grep -qF -- "$1"
}

# 91 changes nothing until 90 is done: no name for the LAN bridge (90 changes nothing either), a
# guessed name (90 adds lanfix and marks nothing), 90 stopped before its last batch. Each time
# one line in the log; when 90 can finish, the same boot does everything. And the other side:
# the last call of 90 fails (the read of its marker, which is in flash by then): 90 is kept, but
# it is done, and 91 does everything in that same boot.
c_gate() {
	bad=''
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci -q delete 'network.@device[0]'
	/sbin/uci commit
	rm -f /etc/board.json
	before=$(hash_config)
	bring
	boot
	[ "$(hash_config)" = "$before" ] && untouched && [ -e "$K91" ] && logged91 '90-nmb-identity is not done' || bad="$bad no-name($(state))"
	fresh
	/sbin/uci -q delete network.lan.device
	/sbin/uci commit
	bring
	boot
	untouched && cable_ok && [ -e "$K91" ] && logged91 '90-nmb-identity is not done' || bad="$bad guessed-name($(state))"
	fresh
	bring
	boot fail '/system.nmb.identity'
	[ -e /tmp/t-hit ] && untouched && cable_ok && [ -e "$K91" ] && logged91 '90-nmb-identity is not done' || bad="$bad identity-not-marked($(state))"
	# the call after that batch, the last of 90, is the read of its marker
	n=$(($(sed -n '$p' /tmp/t-batches) + 1))
	boot
	uplink_done && [ ! -s /tmp/t-log ] || bad="$bad then-done($(state))"
	fresh
	bring
	boot fail "$n"
	[ -e /tmp/t-hit ] && [ "$calls90" -gt "$n" ] && [ "$(sys nmb.identity)" = 1 ] && [ -e "$K90" ] && [ ! -e "$K91" ] && uplink_result || bad="$bad last-call-of-90($(state))"
	boot
	uplink_done || bad="$bad last-call-of-90-next-boot($(state))"
	[ -z "$bad" ] && pass untouched-until-identity-is-done || fail untouched-until-identity-is-done "$bad"
}
# 90 is done and network.lan.device is lost afterwards: no guess is made here; nothing changes,
# one line in the log; with the name the next boot does everything
c_nodev() {
	bad=''
	id_state
	id_done && untouched || bad="before($(state))"
	/sbin/uci -q delete network.lan.device
	/sbin/uci commit
	before=$(hash_config)
	boot
	[ "$(hash_config)" = "$before" ] && [ -e "$K91" ] && logged91 'network.lan.device is not set' || bad="$bad without-the-name($(state))"
	/sbin/uci set network.lan.device='br-lan'
	/sbin/uci commit
	boot
	uplink_same && [ ! -e "$K91" ] && [ "$(sys nmb.uplink)" = 1 ] || bad="$bad with-the-name($(state))"
	[ -z "$bad" ] && pass no-lan-device-nothing-changed || fail no-lan-device-nothing-changed "$bad"
}

# converges LABEL: the next boot must end with the whole first-boot text. A state (every
# configuration file, the start links, the scripts kept) that was seen to converge is not booted
# a second time: a boot from the same files does the same.
converges() {
	c_h=$({
		hash_config
		echo "$DEFAULTS"/9?-nmb-*
	} | md5sum)
	c_h=${c_h%% *}
	[ ! -e "$OUT.converged.$c_h" ] || return 0
	boot
	if uplink_done; then
		: >"$OUT.converged.$c_h"
	else
		bad="$bad $1(next-boot:$(state))"
	fi
}

# walk_uplink MODE: 90 is done; uci call N of 91 goes wrong the way MODE says, for every N (half:
# every batch; with STEPS: that N alone, or with /TEXT the batch that holds TEXT)
walk_uplink() {
	bad='' count=0
	id_state
	id_done && untouched || bad="before($(state))"
	boot
	uplink_done || bad="$bad clean($(state))"
	total=$calls
	list=$(seq 1 "$total")
	[ "$1" != half ] || list=$(cat /tmp/t-batches)
	[ -z "$(steps "walk-uplink-$1")" ] || list=$(steps "walk-uplink-$1")
	want_count=3
	[ "$list" != "$(steps "walk-uplink-$1")" ] || want_count=1
	for n in $list; do
		id_state
		boot "$1" "$n"
		count=$((count + 1))
		after "uplink-$1-N${n#/}"
		converges "N=$n"
	done
	[ -z "$bad" ] && [ "$count" -ge "$want_count" ] && pass "walk-uplink-$1 ($count of $total uci calls)" || fail "walk-uplink-$1" "$count walked:$bad"
}

# batches: the lines of the firewall and the network batch of a clean run of 91 (/tmp/u-batch.*)
batches() {
	id_state
	boot
	uplink_done || bad="$bad clean($(state))"
	cp /tmp/t-batch.firewall /tmp/u-batch.firewall
	cp /tmp/t-batch.network /tmp/u-batch.network
}
# walk_lines FILE: the batch of FILE line by line. After each line (and before the first) what
# uci shows is what a batch cut there, and committed by the boot's "uci commit", leaves in flash:
# it must pass cable_ok and uplinks_closed. No boot here: the lines go to the image's uci one at
# a time. (The network batch comes after the firewall batch: that one is applied whole before.)
# With STEPS N-M the lines before N go in at once and the walk ends after line M.
walk_lines() {
	bad='' count=0 checked=0
	batches
	id_state
	[ "$1" = firewall ] || /sbin/uci -q batch </tmp/u-batch.firewall
	w_from=1 w_to='' w_min=30
	if [ -n "$(steps "walk-$1-lines")" ]; then
		w_from=$(steps "walk-$1-lines")
		w_to=${w_from#*-}
		w_from=${w_from%-*}
		w_min=2
		head -n "$((w_from - 1))" "/tmp/u-batch.$1" | /sbin/uci -q batch
	fi
	dump
	while :; do
		if [ "$count" -ge "$((w_from - 1))" ]; then
			if [ "$1" = network ]; then D_N=$(/sbin/uci -q show network) || D_N=''; else D_F=$(/sbin/uci -q show firewall) || D_F=''; fi
			cable_ok || bad="$bad line$count(cable:$(state))"
			uplinks_closed || bad="$bad line$count(uplink-open:$u_bad)"
			checked=$((checked + 1))
		fi
		IFS= read -r w_l <&3 || break
		[ "$w_l" != "commit $1" ] && [ "$count" != "$w_to" ] || break
		[ "$count" -lt "$((w_from - 1))" ] || printf '%s\n' "$w_l" | /sbin/uci -q batch
		count=$((count + 1))
	done 3<"/tmp/u-batch.$1"
	[ -n "$w_to" ] || [ "$(/sbin/uci -q show "$1")" = "$(sect "$WANT" "$1")" ] || bad="$bad all-lines(not-the-first-boot-text-of-$1)"
	rm -rf /tmp/.uci
	[ -z "$bad" ] && [ "$checked" -ge "$w_min" ] && pass "walk-$1-batch-lines ($checked states, the batch has $(($(wc -l <"/tmp/u-batch.$1") - 1)) lines)" ||
		fail "walk-$1-batch-lines" "$checked states:$bad"
}
# walk_cut FILE TEXT EVERY: real boots in which the batch of FILE (the one that holds TEXT) ends
# after its first N lines and the boot's "uci commit" writes that part (walk_lines has every N,
# without a boot): for every EVERY-th N, for all lines but the commit, and after the lines that
# leave a zone without its name, the LAN zone without its device, a rule without its source zone
# (those are printed by fw4: sample). The script must be kept and not marked, and the next boot
# must end with the whole first-boot text. With STEPS: that N alone.
walk_cut() {
	bad='' count=0 n=0 w_min=4
	batches
	total=$(($(wc -l <"/tmp/u-batch.$1") - 1))
	while IFS= read -r w_l; do
		w_s=nosample
		case "$w_l" in
		"set firewall.nmb_mob.forward='REJECT'" | "del_list firewall.@zone[0].device='br-lan'" | "set firewall.nmb_mob.name='mob'" | \
			"set firewall.nmb_wwan_ssh4.target='ACCEPT'" | "set firewall.nmb_wwan_ssh6=rule" | "delete firewall.@zone[1].masq") w_s='' ;;
		esac
		n=$((n + 1))
		[ "$n" -le "$total" ] || break
		if [ -n "$(steps "walk-$1-cut")" ]; then
			[ "$n" = "$(steps "walk-$1-cut")" ] || continue
			w_min=1
		else
			[ -z "$w_s" ] || [ $((n % $3)) = 0 ] || [ "$n" = "$total" ] || continue
		fi
		id_state
		T_CUT=$n
		boot cut "/$2"
		count=$((count + 1))
		after "$1-cut$n" "$w_s"
		[ -e "$K91" ] && [ -z "$(sys nmb.uplink)" ] || bad="$bad cut$n(gone-or-marked:$(state))"
		converges "cut$n"
	done <"/tmp/u-batch.$1"
	[ -z "$bad" ] && [ "$count" -ge "$w_min" ] && pass "walk-$1-batch-cut ($count boots, the batch has $total lines)" || fail "walk-$1-batch-cut" "$count cut:$bad"
}

! want gate || c_gate
! want no-lan-device || c_nodev
for m in fail silent kill half; do
	! want "walk-uplink-$m" || walk_uplink "$m"
done
for m in firewall network; do
	! want "walk-$m-lines" || walk_lines "$m"
done
! want walk-firewall-cut || walk_cut firewall firewall.nmb_wwan=zone 60
! want walk-network-cut || walk_cut network network.wwan=interface 9
