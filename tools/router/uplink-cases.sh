#!/bin/sh
# The first-boot cases of brief RT-1043u (6.1; U-R01 to U-R15), run by hotplug-selftest.sh
# (its part uplink-selftest.sh) inside a copy of the 22.03.7 rootfs (chroot in a user namespace),
# all under the image's own uci, as firstboot-cases.sh does for 90-nmb-identity alone.
# Here both first-boot scripts run, 90-nmb-identity and then 91-nmb-uplink, the way
# /etc/init.d/boot (uci_apply_defaults) runs them: each sourced in a subshell of its own inside
# /etc/uci-defaults, removed when it ends with 0, then one "uci commit".
# The stock configuration is what the image's config_generate and firewall file give for the board
# tplink,tl-wr1043nd-v1 on a kernel with IPv6 (/proc/sys/net/ipv6 is there while it runs: then it
# writes wan6 and the ULA setting, as on the device), with a made-up ULA prefix in the place of
# the random one the image's 12_network-generate-ula writes.
# What a first boot must leave is one text, uplink-first-boot.want (uci show of network,
# firewall, system and dropbear); the cases below ask for their own lines of it, so that each
# planted script fails the cases of its rule and no other. The cases of the firewall and what
# fw4 prints for it are in uplink-fw-cases.sh, the walks (a failure at every uci call, a cut at
# every line of a batch) in uplink-walk-cases.sh; both are sourced at the end.
# Usage: uplink-cases.sh [SCRIPT [CASE[:STEPS]...]]   (SCRIPT: a planted 91-nmb-uplink; CASE: only
#        these; STEPS: of a walk only the step N or the lines N-M, for the run of a planted script
#        that goes wrong at that step)
# Prints PASS or FAIL per case; exit 1 when one failed. The case "render" writes what the image's
# fw4 prints for the first-boot result to /test/out/<name of SCRIPT>.nft.
# shellcheck shell=sh disable=SC3040,SC2015,SC1090,SC1091,SC2317 # busybox ash has pipefail; "check &&
# pass || fail": pass is an echo and never fails; the sourced scripts are the ones under test, and
# they reach t_uci through the function uci that boot defines for them
set -euo pipefail

readonly SCRIPT="${1:-/test/uplink.orig}"
[ "$#" -eq 0 ] || shift
readonly ARGS=" $* "
only=' '
for a in "$@"; do only="$only${a%%:*} "; done
[ "$#" -gt 0 ] || only='  '
readonly ONLY="$only"
readonly IDENTITY=/test/identity.orig
readonly DEFAULTS=/etc/uci-defaults
readonly K90="$DEFAULTS/90-nmb-identity"
readonly K91="$DEFAULTS/91-nmb-uplink"
readonly OUT="/test/out/${SCRIPT##*/}"
readonly SAVED=/tmp/u-saved
readonly NL='
'
failed=0
at_first=0
T_MODE=none
T_AT=0
T_CUT=0

pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}
want() { [ "$ONLY" = '  ' ] || case "$ONLY" in *" $1 "*) true ;; *) false ;; esac }
# steps CASE: the STEPS given for CASE, or nothing
steps() {
	case "$ARGS" in *" $1:"*) ;; *) return 0 ;; esac
	st=${ARGS#*" $1:"}
	printf '%s\n' "${st%% *}"
}

# t_uci ARGS...: the uci the scripts under test call (the calls of one boot are numbered through
# both scripts). Call number T_AT (or, with T_AT=/TEXT, the first batch whose lines hold TEXT)
# goes wrong the way T_MODE says: fail (status 1, nothing done), silent (status 0, nothing done,
# nothing printed), half (a batch: only the first half of its lines, so without its commit), cut
# (a batch: only its first T_CUT lines), kill (the script is killed before the call; the boot's
# "uci commit" follows as after any boot). half and cut leave other calls than a batch alone.
# The lines of the last firewall and network batch are kept in /tmp/t-batch.firewall and .network.
t_uci() {
	read -r t_n </tmp/t-calls
	t_n=$((t_n + 1))
	echo "$t_n" >/tmp/t-calls
	t_batch=0
	case " $* " in
	*" batch "*)
		t_batch=1
		t_f=''
		while IFS= read -r t_l; do
			printf '%s\n' "$t_l"
			case "$t_l" in 'commit firewall' | 'commit network') t_f=${t_l#commit } ;; esac
		done >/tmp/t-batch.in
		echo "$t_n" >>/tmp/t-batches
		[ -z "$t_f" ] || cp /tmp/t-batch.in "/tmp/t-batch.$t_f"
		;;
	esac
	t_hit=0
	case "$T_AT" in
	/*) [ "$t_batch" = 1 ] && [ ! -e /tmp/t-hit ] && grep -qF -- "${T_AT#/}" /tmp/t-batch.in && t_hit=1 ;;
	*) [ "$t_n" = "$T_AT" ] && t_hit=1 ;;
	esac
	[ "$t_hit" = 0 ] || : >/tmp/t-hit
	case "$t_hit$T_MODE$t_batch" in
	1fail?) return 1 ;;
	1silent?) return 0 ;;
	1kill?)
		read -r t_pid </tmp/t-pid
		kill -KILL "$t_pid"
		exit 1
		;;
	1cut1) head -n "$T_CUT" /tmp/t-batch.in | /sbin/uci "$@"; return 0 ;;
	1half1) head -n "$(($(wc -l </tmp/t-batch.in) / 2))" /tmp/t-batch.in | /sbin/uci "$@"; return 0 ;;
	?*1) /sbin/uci "$@" </tmp/t-batch.in ;;
	*) /sbin/uci "$@" ;;
	esac
}

# boot [MODE AT]: one boot. The device's boot script has no "set -e", "set -u" or pipefail: the
# scripts run here without them too. calls: the uci calls of the boot; calls90: those of 90.
boot() {
	T_MODE=${1:-none} T_AT=${2:-0}
	echo 0 >/tmp/t-calls
	rm -f /tmp/t-hit /tmp/t-batches
	: >/tmp/t-log
	calls90=0
	for b_f in 90-nmb-identity 91-nmb-uplink; do
		[ -e "$DEFAULTS/$b_f" ] || continue
		(
			set +eu +o pipefail
			# the pid of this subshell, for t_uci's kill
			[ "$T_MODE" != kill ] || sh -c 'echo "$PPID"' >/tmp/t-pid
			uci() { t_uci "$@"; }
			logger() { echo "$*" >>/tmp/t-log; }
			cd "$DEFAULTS" && . "./$b_f"
		) && rm -f "$DEFAULTS/$b_f" || true
		[ "$b_f" != 90-nmb-identity ] || read -r calls90 </tmp/t-calls
	done
	/sbin/uci commit 2>/dev/null || true
	read -r calls </tmp/t-calls
	dump
}

# fresh: the stock state of a first boot: configuration, the image's dropbear file, the start
# links of the supplicant service, nothing waiting in /tmp/.uci, no resolver file.
fresh() {
	at_first=0
	rm -rf /tmp/.uci "$K90" "$K91" /tmp/resolv.conf /tmp/resolv.conf.d
	cp /test/ustock/network /test/ustock/system /test/ustock/firewall /etc/config/
	cp /test/dropbear.orig /etc/config/dropbear
	cp /test/ustock/board.json /etc/board.json
	ln -sf ../init.d/wpad /etc/rc.d/S19wpad
	ln -sf ../init.d/wpad /etc/rc.d/K21wpad
}
bring() {
	cp "$IDENTITY" "$K90"
	cp "$SCRIPT" "$K91"
}

# dump: the files as uci shows them; val TEXT KEY; net, fw, sys: one value of each
dump() {
	D_N=$(/sbin/uci -q show network) || D_N=''
	D_F=$(/sbin/uci -q show firewall) || D_F=''
	D_S=$(/sbin/uci -q show system) || D_S=''
	D_D=$(/sbin/uci -q show dropbear) || D_D=''
}
listing() { printf '%s\n%s\n%s\n%s\n' "$D_N" "$D_F" "$D_S" "$D_D"; }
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
fw() { val "$D_F" "firewall.$1"; }
sys() { val "$D_S" "system.$1"; }
# sect TEXT PREFIX: the lines of TEXT of the section PREFIX (PREFIX= and PREFIX.option=)
sect() {
	while IFS= read -r s_l; do
		case "$s_l" in "$2="* | "$2."*) printf '%s\n' "$s_l" ;; esac
	done <<UCI
$1
UCI
}
# zref NAME: the firewall zone NAME as uci shows its section ("@zone[1]", "nmb_mob"), or nothing
zref() {
	z="$NL$D_F$NL"
	case "$z" in *".name='$1'$NL"*) ;; *) return 0 ;; esac
	z=${z%%".name='$1'$NL"*}
	printf '%s\n' "${z##*"${NL}firewall."}"
}
zone() { fw "$(zref "$1").$2"; }
has() { case " $1 " in *" $2 "*) true ;; *) false ;; esac }
waiting() {
	for w in /tmp/.uci/*; do
		[ ! -s "$w" ] || return 0
	done
	return 1
}
# wpad_links: the start and stop links of the supplicant service that are there
wpad_links() {
	for w in /etc/rc.d/[SK]??wpad; do
		[ ! -L "$w" ] && [ ! -e "$w" ] || printf '%s ' "${w##*/}"
	done
}
wpad_off() { [ -z "$(wpad_links)" ] && [ -x /etc/init.d/wpad ]; }
wpad_on() { [ "$(readlink /etc/rc.d/S19wpad)" = ../init.d/wpad ] && [ "$(readlink /etc/rc.d/K21wpad)" = ../init.d/wpad ]; }
hash_config() {
	md5sum /etc/config/network /etc/config/firewall /etc/config/system /etc/config/dropbear
	echo /etc/rc.d/*
	! waiting || echo waiting
}
state() { echo "lan $(net lan.proto)/$(net lan.ipaddr)@$(net lan.device) lanfix $(net lanfix.ipaddr)/$(net lanfix.metric) zone-lan '$(zone lan network)' on '$(zone lan device)' mob $(net mob.proto)/$(net mob.metric)@$(net mob.device) zone-mob $(zone mob input) on '$(zone mob device)' markers id=$(sys nmb.identity) lanfix=$(sys nmb.lanfix) uplink=$(sys nmb.uplink) kept=$([ -e "$K90" ] && echo 90)$([ -e "$K91" ] && echo 91) wpad=$(wpad_off && echo off || echo on) log: $(tr '\n' '|' </tmp/t-log)"; }

# The predicates. lanfix_set: lanfix as 90 makes it, in the lan zone. id_done: 90 is done and gone.
lanfix_set() {
	[ "$(net lanfix)" = interface ] && [ "$(net lanfix.proto)" = static ] && [ "$(net lanfix.device)" = br-lan ] &&
		[ "$(net lanfix.ipaddr)" = 192.168.243.1 ] && [ "$(net lanfix.netmask)" = 255.255.255.0 ] && has "$(zone lan network)" lanfix
}
id_done() {
	lanfix_set && [ "$(net lan.proto)" = dhcp ] && [ -z "$(net lan.ipaddr)" ] && [ "$(sys '@system[0].hostname')" = nmb ] &&
		[ "$(sys nmb.identity)$(sys nmb.lanfix)" = 11 ] && [ ! -e "$K90" ]
}
# untouched: nothing of what 91 writes is there
untouched() {
	[ -z "$(sys nmb.uplink)" ] && [ -z "$(net mob)$(net wwan)$(net lan6)$(net mob6)$(net wwan6)$(net lan.metric)$(net lanfix.metric)" ] &&
		[ -n "$(net globals.ula_prefix)" ] && [ -n "$(sect "$D_F" 'firewall.@forwarding[0]')" ] && [ "$(zone wan masq)" = 1 ] &&
		[ -z "$(zref wwan)$(zref mob)$(zone lan device)" ] && wpad_on && case "$D_F" in *firewall.nmb_*) false ;; *) true ;; esac
}
# uplink_done: the whole first-boot result, by its text; both scripts gone; the service off
uplink_result() { [ "$(listing)" = "$WANT" ] && ! waiting && wpad_off; }
uplink_done() { uplink_result && [ ! -e "$K90" ] && [ ! -e "$K91" ]; }

c_stock() {
	fresh
	dump
	[ "$(net lan.proto)/$(net lan.ipaddr)@$(net lan.device)" = static/192.168.1.1@br-lan ] && [ "$(net wan.proto)@$(net wan.device)" = dhcp@eth0.2 ] &&
		[ "$(net wan6.proto)@$(net wan6.device)" = dhcpv6@eth0.2 ] && [ -n "$(net globals.ula_prefix)" ] && untouched &&
		[ "$(zone lan forward)" = ACCEPT ] && [ "$(zone wan mtu_fix)" = 1 ] && [ "$(fw '@forwarding[0].dest')" = wan ] &&
		[ "$(printf '%s\n' "$D_F" | grep -c "\.name='Allow-\(IPSec-ESP\|ISAKMP\|ICMPv6-Forward\)'\$")" = 3 ] &&
		pass stock-fixture || fail stock-fixture "config_generate and the stock firewall gave: $(state)"
}

# id_state: 90 is done and gone, 91 is brought, nothing else. The files 90 leaves are made once
# per copy of the rootfs (the planted scripts are plants of 91: they start from the same files).
id_state() {
	if [ ! -e "$SAVED/network" ]; then
		fresh
		cp "$IDENTITY" "$K90"
		boot
		if id_done && untouched; then
			mkdir -p "$SAVED"
			cp /etc/config/network /etc/config/system /etc/config/firewall "$SAVED/"
		else
			fail the-state-90-leaves "$(state)"
		fi
	fi
	fresh
	[ ! -e "$SAVED/network" ] || cp "$SAVED/network" "$SAVED/system" "$SAVED/firewall" /etc/config/
	cp "$SCRIPT" "$K91"
	dump
}
# first: the state after the first boots: 90, then 91 in a boot of its own (c_exact has both in
# one boot, as on the device, and the same text comes out). The cases that only read it share it.
first() {
	[ "$at_first" = 0 ] || return 0
	id_state
	boot
	at_first=1
}

# U-R01 to U-R15 as one text: what one first boot with both scripts leaves equals
# uplink-first-boot.want
c_exact() {
	fresh
	bring
	boot
	uplink_done && [ ! -s /tmp/t-log ] && pass "first-boot-exact ($calls uci calls, $calls90 of them by 90-nmb-identity)" || {
		listing >"$OUT.listing"
		fail first-boot-exact "$(state); not the wanted text (the listing of this boot is in $OUT.listing)"
	}
}

# U-R01: the marker; then the owner's own settings and a sysupgrade that keeps them and brings
# both scripts again: nothing changes, each script makes its one read
c_once() {
	first
	ok=1
	[ "$(sys nmb.uplink)" = 1 ] && [ ! -e "$K91" ] || ok=0
	at_first=0
	/sbin/uci -q batch <<'UCI'
set network.lan.proto='static'
set network.lan.ipaddr='192.168.7.9'
set network.lan.netmask='255.255.255.0'
set network.mob.metric='5'
set network.lanfix.ipaddr='192.168.250.1'
delete network.lan6
set system.@system[0].hostname='cellar'
set firewall.nmb_mob.input='ACCEPT'
add_list firewall.nmb_wwan_ssh4.src_ip='192.0.2.0/24'
delete firewall.nmb_mob_ping
UCI
	/sbin/uci commit
	ln -sf ../init.d/wpad /etc/rc.d/S19wpad
	before=$(hash_config)
	bring
	boot
	# the sysupgrade brought the image's links of wpad back; with no Wi-Fi credentials the service
	# ends switched off (RT-1043u2: one more read, of wireless, by 91)
	ln -sf ../init.d/wpad /etc/rc.d/K21wpad
	before=$(hash_config | grep -v '^/etc/rc\.d/')
	bring
	boot
	[ "$ok" = 1 ] && [ "$(hash_config | grep -v '^/etc/rc\.d/')" = "$before" ] && [ ! -e "$K90" ] && [ ! -e "$K91" ] && [ "$calls" = 3 ] && [ ! -s /tmp/t-log ] && wpad_off &&
		pass runs-once-marker || fail runs-once-marker "$(state), $calls uci calls"
	# with the station on and a name and a key kept, the links stay
	printf "config wifi-device 'radio0'\n\toption disabled '0'\n\nconfig wifi-iface 'nmb_uplink'\n\toption device 'radio0'\n\toption disabled '0'\n\toption ssid 'example-net'\n\toption key 'made-up passphrase 01'\n" >/etc/config/wireless
	ln -sf ../init.d/wpad /etc/rc.d/S19wpad
	ln -sf ../init.d/wpad /etc/rc.d/K21wpad
	bring
	boot
	[ ! -e "$K91" ] && wpad_on && [ ! -s /tmp/t-log ] && pass runs-once-marker-credentials-kept ||
		fail runs-once-marker-credentials-kept "$(state)"
	# the rule of nmb-wifi-state, the same as the Wi-Fi hook's: kept credentials with the station or
	# the radio off, a key missing, a radio that is not there: off; disabled options missing
	# (netifd's "on"): the links stay. Each from both links.
	o_bad=''
	o_head="config wifi-device 'radio0'\n\toption type 'mac80211'\n%b\nconfig wifi-iface 'nmb_uplink'\n\toption device '%s'\n\toption mode 'sta'\n%b"
	o_cred="\toption ssid 'example-net'\n\toption key 'made-up passphrase 01'\n"
	o_on="\toption disabled '0'\n"
	o_off="\toption disabled '1'\n"
	for o_case in "station-off:$o_on:radio0:$o_off$o_cred:off" "radio-off:$o_off:radio0:$o_on$o_cred:off" \
		"no-key:$o_on:radio0:$o_on\toption ssid 'example-net'\n:off" "dangling-radio:$o_on:radio9:$o_on$o_cred:off" \
		"no-disabled-options::radio0:$o_cred:on"; do
		o_name=${o_case%%:*} o_rest=${o_case#*:}
		o_radio=${o_rest%%:*} o_rest=${o_rest#*:}
		o_dev=${o_rest%%:*} o_rest=${o_rest#*:}
		o_sta=${o_rest%:*} o_want=${o_rest##*:}
		# shellcheck disable=SC2059 # o_head is the format
		printf "$o_head" "$o_radio" "$o_dev" "$o_sta" >/etc/config/wireless
		ln -sf ../init.d/wpad /etc/rc.d/S19wpad
		ln -sf ../init.d/wpad /etc/rc.d/K21wpad
		bring
		boot
		if [ "$o_want" = on ]; then wpad_on || o_bad="$o_bad $o_name"; else wpad_off || o_bad="$o_bad $o_name"; fi
	done
	[ -z "$o_bad" ] && pass runs-once-marker-follows-the-rule || fail runs-once-marker-follows-the-rule "wrong for:$o_bad"
	# F5: without the rule file the service is switched off (fail closed), even with kept credentials
	printf "config wifi-device 'radio0'\n\toption disabled '0'\n\nconfig wifi-iface 'nmb_uplink'\n\toption device 'radio0'\n\toption disabled '0'\n\toption ssid 'example-net'\n\toption key 'made-up passphrase 01'\n" >/etc/config/wireless
	mv /usr/libexec/nmb-wifi-state /tmp/nmb-wifi-state.kept
	ln -sf ../init.d/wpad /etc/rc.d/S19wpad
	ln -sf ../init.d/wpad /etc/rc.d/K21wpad
	bring
	boot
	mv /tmp/nmb-wifi-state.kept /usr/libexec/nmb-wifi-state
	wpad_off && [ ! -e "$K91" ] && pass runs-once-marker-rule-file-missing || fail runs-once-marker-rule-file-missing "$(state)"
	rm -f /etc/config/wireless
}

# U-R02: lan is a DHCP client named nmb with metric 10; lan6 asks for an address and no prefix
c_lan() {
	first
	[ "$(net lan.proto)/$(net lan.hostname)/$(net lan.metric)@$(net lan.device)" = dhcp/nmb/10@br-lan ] && [ -z "$(net lan.ipaddr)" ] &&
		[ "$(sect "$D_N" network.lan6)" = "$(sect "$WANT" network.lan6)" ] &&
		[ "$(net lan6)/$(net lan6.proto)/$(net lan6.reqaddress)/$(net lan6.reqprefix)/$(net lan6.metric)@$(net lan6.device)" = interface/dhcpv6/try/no/10@br-lan ] &&
		pass lan-metric-and-lan6 || fail lan-metric-and-lan6 "$(sect "$D_N" network.lan | tr '\n' ' ')"
}
# U-R03 (first boot): lanfix is what 90 made, with metric 900, without gateway and name server
c_lanfix() {
	first
	lanfix_set && [ "$(net lanfix.metric)" = 900 ] && [ -z "$(net lanfix.gateway)$(net lanfix.dns)" ] && [ "$(printf '%s\n' "$D_N" | grep -c '^network\.lanfix')" = 6 ] &&
		pass lanfix-kept-metric-900 || fail lanfix-kept-metric-900 "$(sect "$D_N" network.lanfix | tr '\n' ' ') zone: $(zone lan network)"
}
# U-R04: the WAN port stays the stock DHCP and DHCPv6 client, metric 20, in zone wan with the six
# stock rules (c_wan); a board without wan gets no line for it and the script is done all the
# same (c_nowan)
c_wan() {
	first
	n=0
	for r in Allow-DHCP-Renew Allow-Ping Allow-IGMP Allow-DHCPv6 Allow-MLD Allow-ICMPv6-Input; do
		[ "$(fw "@rule[$n].name")/$(fw "@rule[$n].src")" = "$r/wan" ] || n=99
		n=$((n + 1))
	done
	[ "$n" = 6 ] && [ "$(net wan.proto)/$(net wan.metric)@$(net wan.device)" = dhcp/20@eth0.2 ] &&
		[ "$(net wan6.proto)/$(net wan6.metric)/$(net wan6.reqprefix)@$(net wan6.device)" = dhcpv6/20/no@eth0.2 ] &&
		[ "$(zone wan network)" = 'wan wan6' ] && pass wan-stock-metric-20 || fail wan-stock-metric-20 "$(sect "$D_N" network.wan | tr '\n' ' ') zone '$(zone wan network)' rules $n"
}
c_nowan() {
	fresh
	/sbin/uci -q batch <<'UCI'
delete network.wan
delete network.wan6
UCI
	/sbin/uci commit
	bring
	boot
	[ "$(sys nmb.uplink)" = 1 ] && [ ! -e "$K91" ] && [ -z "$(net wan)$(net wan6)$(net wan.metric)$(net wan6.metric)$(zone wan device)" ] && [ "$(zone wan input)" = REJECT ] &&
		[ "$(net mob.metric)" = 40 ] && [ ! -s /tmp/t-log ] && pass board-without-wan || fail board-without-wan "$(state) wan: $(sect "$D_N" network.wan | tr '\n' ' ') zone device '$(zone wan device)'"
}
# U-R05, U-R06: wwan (attached by the Wi-Fi hook, so without a device) and wwan6 on wlan0, metric
# 30; mob and mob6 on the fixed device mob0, metric 40
c_wwan() {
	first
	[ "$(sect "$D_N" network.wwan)" = "$(sect "$WANT" network.wwan)" ] && [ "$(sect "$D_N" network.wwan6)" = "$(sect "$WANT" network.wwan6)" ] &&
		[ "$(net wwan.proto)/$(net wwan.hostname)/$(net wwan.metric)@$(net wwan.device)" = dhcp/nmb/30@ ] &&
		[ "$(net wwan6.proto)/$(net wwan6.reqaddress)/$(net wwan6.reqprefix)/$(net wwan6.metric)@$(net wwan6.device)" = dhcpv6/try/no/30@wlan0 ] &&
		pass wwan-metric-30-wwan6-on-wlan0 || fail wwan-metric-30-wwan6-on-wlan0 "$(sect "$D_N" network.wwan | tr '\n' ' ')$(sect "$D_N" network.wwan6 | tr '\n' ' ')"
}
c_mob() {
	first
	[ "$(sect "$D_N" network.mob)" = "$(sect "$WANT" network.mob)" ] && [ "$(sect "$D_N" network.mob6)" = "$(sect "$WANT" network.mob6)" ] &&
		[ "$(net mob.proto)/$(net mob.hostname)/$(net mob.metric)@$(net mob.device)" = dhcp/nmb/40@mob0 ] &&
		[ "$(net mob6.proto)/$(net mob6.reqaddress)/$(net mob6.reqprefix)/$(net mob6.metric)@$(net mob6.device)" = dhcpv6/try/no/40@mob0 ] &&
		pass mob-on-mob0-metric-40 || fail mob-on-mob0-metric-40 "$(sect "$D_N" network.mob | tr '\n' ' ')$(sect "$D_N" network.mob6 | tr '\n' ' ')"
}
# U-R07: wired before wireless, the home network before the mobile one, IPv4 and IPv6 alike
c_order() {
	first
	bad=''
	for six in '' 6; do
		a=$(net "lan$six.metric") b=$(net "wan$six.metric") c=$(net "wwan$six.metric") d=$(net "mob$six.metric") e=$(net lanfix.metric)
		[ -n "$a" ] && [ -n "$b" ] && [ -n "$c" ] && [ -n "$d" ] && [ -n "$e" ] && [ "$a" -lt "$b" ] && [ "$b" -lt "$c" ] && [ "$c" -lt "$d" ] && [ "$d" -lt "$e" ] ||
			bad="$bad lan$six=$a wan$six=$b wwan$six=$c mob$six=$d lanfix=$e"
	done
	[ -z "$bad" ] && pass metric-order || fail metric-order "$bad"
}
# U-R13 (first boot): dropbear is the image's own file: one section, port 22, both password
# options off, no Interface, root login not switched off
c_dropbear() {
	first
	cmp -s /etc/config/dropbear /test/dropbear.orig && [ "$D_D" = "dropbear.@dropbear[0]=dropbear
dropbear.@dropbear[0].PasswordAuth='off'
dropbear.@dropbear[0].RootPasswordAuth='off'
dropbear.@dropbear[0].Port='22'
dropbear.@dropbear[0].BannerFile='/etc/banner.ssh'" ] && pass dropbear-untouched || fail dropbear-untouched "$(printf '%s' "$D_D" | tr '\n' ' ')"
}
# U-R14: no resolver file is written or linked, no interface has a resolver option
c_resolver() {
	first
	[ ! -e /tmp/resolv.conf ] && [ ! -e /tmp/resolv.conf.d ] && [ "$(readlink /etc/resolv.conf)" = /tmp/resolv.conf ] &&
		case "$D_N" in *.peerdns=* | *.dns_metric=* | *.dns=* | *.dns_search=*) false ;; *) true ;; esac &&
		pass resolver-untouched || fail resolver-untouched "/etc/resolv.conf -> $(readlink /etc/resolv.conf || true), in /tmp: $(echo /tmp/resolv.conf*) $(printf '%s\n' "$D_N" | grep dns | tr '\n' ' ')"
}
# U-R15 (Q-U3 not answered: the stock servers): the time client is the stock one and serves nobody
c_ntp() {
	first
	[ "$(sect "$D_S" system.ntp)" = "$(sect "$(cat /test/ustock/system.show)" system.ntp)" ] && [ "$(sys ntp.enable_server)" = 0 ] && [ "$(sys ntp.enabled)" = 1 ] &&
		[ "$(sys ntp.server)" = '0.openwrt.pool.ntp.org 1.openwrt.pool.ntp.org 2.openwrt.pool.ntp.org 3.openwrt.pool.ntp.org' ] &&
		pass ntp-stock || fail ntp-stock "$(sect "$D_S" system.ntp | tr '\n' ' ')"
}
# U-R17 (first boot): the supplicant service is switched off, its init script stays
c_wpad() {
	first
	wpad_off && [ "$(sys nmb.uplink)" = 1 ] && pass wpad-off || fail wpad-off "$(state): $(wpad_links)"
	# the first run of 91 over a kept wireless file of an older image with the station on and its
	# credentials (the same rule as later runs): the service keeps its links
	fresh
	printf "config wifi-device 'radio0'\n\toption disabled '0'\n\nconfig wifi-iface 'nmb_uplink'\n\toption device 'radio0'\n\toption disabled '0'\n\toption ssid 'example-net'\n\toption key 'made-up passphrase 01'\n" >/etc/config/wireless
	bring
	boot
	wpad_on && [ "$(sys nmb.uplink)" = 1 ] && pass wpad-follows-kept-credentials || fail wpad-follows-kept-credentials "$(state)"
	rm -f /etc/config/wireless
	at_first=0
}
# the configuration an image of RT-1043a3-3 left (its 90 made mob and wwan, with other metrics, and
# put both into zone wan): the result is the same but for the order of the sections
c_a33() {
	fresh
	cp "$IDENTITY" "$K90"
	boot
	/sbin/uci -q batch <<'UCI'
set network.mob=interface
set network.mob.proto='dhcp'
set network.mob.hostname='nmb'
set network.mob.metric='20'
set network.wwan=interface
set network.wwan.proto='dhcp'
set network.wwan.hostname='nmb'
set network.wwan.metric='30'
add_list firewall.@zone[1].network='mob'
add_list firewall.@zone[1].network='wwan'
UCI
	/sbin/uci commit
	cp "$SCRIPT" "$K91"
	boot
	[ "$(listing | sort)" = "$(printf '%s\n' "$WANT" | sort)" ] && [ ! -e "$K91" ] && wpad_off && pass from-an-a3-3-configuration ||
		fail from-an-a3-3-configuration "$(state) zone wan '$(zone wan network)'"
}
# the stock files, once: board.json by the image's board_detect, the configuration by its
# config_generate, with IPv6 as on the device
mkdir -p /tmp/lock /tmp/run /tmp/sysinfo /test/ustock /test/out
if [ ! -e /test/ustock/network ]; then
	echo 'tplink,tl-wr1043nd-v1' >/tmp/sysinfo/board_name
	echo 'TP-Link TL-WR1043ND v1' >/tmp/sysinfo/model
	rm -rf /tmp/.uci /etc/board.json /etc/config/network /etc/config/system "$K90" "$K91"
	mkdir -p /proc/sys/net/ipv6
	/bin/board_detect
	cp /test/firewall.orig /etc/config/firewall
	/bin/config_generate >/dev/null
	rmdir /proc/sys/net/ipv6 /proc/sys/net /proc/sys
	/sbin/uci -q set network.globals.ula_prefix='fd00:db8:1::/48'
	/sbin/uci commit network
	cp /etc/board.json /etc/config/network /etc/config/system /etc/config/firewall /test/ustock/
	/sbin/uci -q show system >/test/ustock/system.show
fi
WANT=$(cat /test/uplink.want)
readonly WANT

! want stock-fixture || c_stock
# these read the state the first boots leave (first)
! want first-boot-exact || c_exact
! want lan || c_lan
! want lanfix || c_lanfix
! want wan || c_wan
! want wwan || c_wwan
! want mob || c_mob
! want metric-order || c_order
! want dropbear || c_dropbear
! want resolver || c_resolver
! want ntp || c_ntp
! want wpad || c_wpad
# shellcheck source=tools/router/uplink-fw-cases.sh
. "${0%/*}/uplink-fw.sh"
# these go on from it, or start anew
! want runs-once || c_once
! want no-wan || c_nowan
! want a3-3 || c_a33
# shellcheck source=tools/router/uplink-walk-cases.sh
. "${0%/*}/uplink-walk.sh"
exit "$failed"
