#!/bin/sh
# The firewall cases of uplink-cases.sh (sourced by it, inside the copy of the 22.03.7 rootfs; its
# helpers first, dump, fw, zone, sect, pass, fail and want are used here): brief RT-1043u 4.5,
# requirements U-R08 to U-R12, on the state one first boot leaves; and what the image's fw4 prints
# for that state (render), which uplink-selftest.sh compares and loads on the PC.
# shellcheck shell=sh disable=SC3040,SC2015,SC2154,SC2034 # busybox ash has pipefail; "check && pass
# || fail": pass is an echo and never fails; sourced: the helpers and their variables are
# uplink-cases.sh's
set -euo pipefail

# U-R08: no forwarding, no masquerading, no stock rule that forwards, no ULA prefix; every zone
# refuses to forward
c_forward() {
	first
	bad=''
	case "$NL$D_F$NL" in *"=forwarding$NL"*) bad="$bad a-forwarding-section" ;; esac
	case "$D_F" in *".masq="* | *".mtu_fix="* | *".masq6="*) bad="$bad masq-or-mtu-fix" ;; esac
	case "$D_F" in *"'Allow-IPSec-ESP'"* | *"'Allow-ISAKMP'"* | *"'Allow-ICMPv6-Forward'"*) bad="$bad a-stock-forward-rule" ;; esac
	case "$D_F" in *".dest="*) bad="$bad a-rule-with-a-destination-zone" ;; esac
	for z in lan wan wwan mob; do
		[ "$(zone "$z" forward)" = REJECT ] || bad="$bad zone-$z-forward=$(zone "$z" forward)"
	done
	[ "$(fw '@defaults[0].forward')" = REJECT ] || bad="$bad default-forward"
	[ -z "$(net globals.ula_prefix)" ] || bad="$bad ula-prefix"
	[ -z "$bad" ] && pass nothing-forwarded || fail nothing-forwarded "$bad"
}
# U-R09: the default input policy and zone lan accept (on purpose); every uplink zone rejects
c_input() {
	first
	[ "$(fw '@defaults[0].input')" = ACCEPT ] && [ "$(zone lan input)" = ACCEPT ] && [ "$(zone wan input)/$(zone wwan input)/$(zone mob input)" = REJECT/REJECT/REJECT ] &&
		[ "$(zone lan output)/$(zone wan output)/$(zone wwan output)/$(zone mob output)" = ACCEPT/ACCEPT/ACCEPT/ACCEPT ] &&
		pass input-policy || fail input-policy "default $(fw '@defaults[0].input') lan $(zone lan input) wan $(zone wan input) wwan $(zone wwan input) mob $(zone mob input)"
}
# U-R10: every zone names its device besides its networks
c_devices() {
	first
	[ "$(zone lan device)|$(zone lan network)" = 'br-lan|lan lanfix lan6' ] && [ "$(zone wan device)|$(zone wan network)" = 'eth0.2|wan wan6' ] &&
		[ "$(zone wwan device)|$(zone wwan network)" = 'wlan0|wwan wwan6' ] && [ "$(zone mob device)|$(zone mob network)" = 'mob0|mob mob6' ] &&
		[ "$(zref wwan)/$(zref mob)" = nmb_wwan/nmb_mob ] && pass zones-name-their-devices ||
		fail zones-name-their-devices "lan '$(zone lan device)|$(zone lan network)' wan '$(zone wan device)|$(zone wan network)' wwan '$(zone wwan device)|$(zone wwan network)' mob '$(zone mob device)|$(zone mob network)'"
}
# rules_from ZONE: the sections of the rules whose source zone is ZONE, in one line
rules_from() { printf '%s\n' "$D_F" | sed -n "s/^firewall\.\([^.]*\)\.src='$1'\$/\1/p" | tr '\n' ' '; }
# U-R11: TCP 22 comes in by exactly the two rules of zone wwan, each with its list of sources; no
# rule lets a TCP port in from wan or mob, and no port at all but UDP 68 and 546
c_ssh() {
	first
	bad=''
	[ "$(printf '%s\n' "$D_F" | sed -n "s/^firewall\.\([^.]*\)\.dest_port='22'\$/\1/p" | tr '\n' ' ')" = 'nmb_wwan_ssh4 nmb_wwan_ssh6 ' ] || bad="$bad rules-with-port-22"
	for r in nmb_wwan_ssh4 nmb_wwan_ssh6; do
		[ "$(sect "$D_F" "firewall.$r")" = "$(sect "$WANT" "firewall.$r")" ] || bad="$bad $r-differs"
	done
	[ "$(fw nmb_wwan_ssh4.src)/$(fw nmb_wwan_ssh4.family)/$(fw nmb_wwan_ssh4.proto)/$(fw nmb_wwan_ssh4.target)" = wwan/ipv4/tcp/ACCEPT ] &&
		[ "$(fw nmb_wwan_ssh4.src_ip)" = '10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16' ] || bad="$bad ssh4"
	[ "$(fw nmb_wwan_ssh6.src)/$(fw nmb_wwan_ssh6.family)/$(fw nmb_wwan_ssh6.proto)/$(fw nmb_wwan_ssh6.target)" = wwan/ipv6/tcp/ACCEPT ] &&
		[ "$(fw nmb_wwan_ssh6.src_ip)" = 'fe80::/10 fc00::/7' ] || bad="$bad ssh6"
	for z in wan mob; do
		for r in $(rules_from "$z"); do
			case "$(fw "$r.proto")/$(fw "$r.dest_port")" in udp/68 | udp/546 | icmp/ | igmp/) ;; *) bad="$bad $r($(fw "$r.proto")/$(fw "$r.dest_port"))-from-$z" ;; esac
		done
	done
	case "$D_F" in *".src='*'"*) bad="$bad a-rule-from-any-zone" ;; esac
	[ -z "$bad" ] && pass ssh-rules-wwan-only || fail ssh-rules-wwan-only "$bad"
}
# U-R12: zone wwan and zone mob have the five helper rules each, and wwan the two ssh rules
c_helpers() {
	first
	bad=''
	[ "$(rules_from wwan)" = 'nmb_wwan_dhcp nmb_wwan_ping nmb_wwan_dhcpv6 nmb_wwan_mld nmb_wwan_icmpv6 nmb_wwan_ssh4 nmb_wwan_ssh6 ' ] || bad="$bad wwan($(rules_from wwan))"
	[ "$(rules_from mob)" = 'nmb_mob_dhcp nmb_mob_ping nmb_mob_dhcpv6 nmb_mob_mld nmb_mob_icmpv6 ' ] || bad="$bad mob($(rules_from mob))"
	for z in wwan mob; do
		for r in dhcp ping dhcpv6 mld icmpv6; do
			[ "$(sect "$D_F" "firewall.nmb_${z}_$r")" = "$(sect "$WANT" "firewall.nmb_${z}_$r")" ] || bad="$bad nmb_${z}_$r-differs"
		done
	done
	# each is the stock rule of zone wan but for its section, name and zone
	n=0
	for r in dhcp ping igmp dhcpv6 mld icmpv6; do
		[ "$r" = igmp ] || [ "$(sect "$D_F" firewall.nmb_mob_$r | sed -e '1d' -e '/\.name=/d' -e '/\.src=/d' -e 's/^[^.]*\.[^.]*\.//' | sort)" = \
			"$(sect "$D_F" "firewall.@rule[$n]" | sed -e '1d' -e '/\.name=/d' -e '/\.src=/d' -e 's/^[^.]*\.[^.]*\.//' | sort)" ] || bad="$bad nmb_mob_$r-is-not-the-stock-rule-$n"
		n=$((n + 1))
	done
	[ -z "$bad" ] && pass helper-rules || fail helper-rules "$bad"
}
# what the image's fw4 prints for the first-boot result, with no ubus to ask (netifd does not run
# yet when the firewall is loaded first): it must end with 0 and warn about no section
render() {
	echo 'Linux version 5.10.221 (builder@buildhost) (mips-openwrt-linux-musl-gcc (OpenWrt GCC 11.2.0) 11.2.0) #0 Mon Jul 15 22:16:20 2024' >/proc/version
	r_rc=0
	ACTION=print utpl -S /usr/share/firewall4/main.uc >"$1.nft" 2>"$1.err" || r_rc=$?
}
c_render() {
	first
	render "$OUT"
	[ "$r_rc" = 0 ] && ! grep -q '^\[!\]' "$OUT.err" && grep -q '^table inet fw4 {$' "$OUT.nft" && pass fw-render-no-warning ||
		fail fw-render-no-warning "exit $r_rc: $(grep '^\[!\]' "$OUT.err" | tr '\n' ' ')"
}

! want forward || c_forward
! want input || c_input
! want devices || c_devices
! want ssh || c_ssh
! want helpers || c_helpers
! want render || c_render
