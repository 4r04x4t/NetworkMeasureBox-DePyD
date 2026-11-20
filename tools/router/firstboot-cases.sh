#!/bin/sh
# The first-boot cases of brief RT-1043a3 9.4 (owner decisions 2026-11-20), run by
# hotplug-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace): the stock
# configuration comes from the image's own config_generate and firewall file, and
# /etc/uci-defaults/90-nmb-identity runs under the image's own uci the way /lib/functions.sh
# uci_apply_defaults runs it (sourced in a subshell inside its folder, then uci commit).
# /etc/board.json is a fixture with this board's LAN and WAN device names (the real file is made
# by board_detect on the device). Prints PASS or FAIL per case.
# Usage: firstboot-cases.sh [SCRIPT]   (SCRIPT: a planted copy of 90-nmb-identity)
# shellcheck shell=sh disable=SC3040,SC2015,SC1091 # busybox ash has pipefail; "check && pass || fail":
# pass is an echo and never fails; the sourced script is the one under test
set -euo pipefail

readonly SCRIPT="${1:-/test/identity.orig}"
failed=0

pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}

# apply: one boot's run of the script.
apply() {
	cp "$SCRIPT" /etc/uci-defaults/90-nmb-identity
	(cd /etc/uci-defaults && . ./90-nmb-identity) && rm -f /etc/uci-defaults/90-nmb-identity
	uci commit
}

show() { uci show network && uci show system && uci show firewall; }

get() { uci -q get "$1" || true; }

# zone_networks NAME: the networks of the firewall zone NAME.
zone_networks() {
	i=0
	while zone=$(uci -q get "firewall.@zone[$i].name"); do
		[ "$zone" != "$1" ] || get "firewall.@zone[$i].network"
		i=$((i + 1))
	done
}

rm -f /etc/config/network /etc/config/system
cp /test/firewall.orig /etc/config/firewall
mkdir -p /tmp/lock /tmp/run
/bin/config_generate >/dev/null
[ "$(get network.lan.ipaddr)" = 192.168.1.1 ] && [ "$(get network.lan.device)" = br-lan ] &&
	pass stock-config || fail stock-config "config_generate gave lan $(get network.lan.device) $(get network.lan.ipaddr)"

apply
bad=''
[ "$(get system.@system[0].hostname)" = nmb ] || bad="$bad hostname"
[ "$(get network.lan.proto)" = dhcp ] && [ -z "$(get network.lan.ipaddr)" ] && [ -z "$(get network.lan.netmask)" ] || bad="$bad lan-dhcp"
[ "$(get network.mob.metric)" = 20 ] && [ "$(get network.wwan.metric)" = 30 ] || bad="$bad uplinks"
[ "$(zone_networks wan)" = 'wan wan6 mob wwan' ] || bad="$bad wan-zone"
[ ! -e /etc/uci-defaults/90-nmb-identity ] || bad="$bad script-kept"
[ -z "$bad" ] && pass first-boot-identity || fail first-boot-identity "$bad"

# the fixed second address: its own static interface on the bridge, lan zone, no gateway, no DNS
[ "$(get network.lanfix)" = interface ] && [ "$(get network.lanfix.proto)" = static ] &&
	[ "$(get network.lanfix.device)" = br-lan ] && [ "$(get network.lanfix.ipaddr)" = 192.168.243.1 ] &&
	[ "$(get network.lanfix.netmask)" = 255.255.255.0 ] && [ "$(uci show network.lanfix | wc -l)" = 5 ] &&
	[ "$(zone_networks lan)" = 'lan lanfix' ] &&
	pass lan-fixed-address || fail lan-fixed-address "$(uci show network.lanfix | tr '\n' ' ') zone: $(zone_networks lan)"
[ -z "$(get dhcp.lanfix)" ] && ! grep -qs lanfix /etc/config/dhcp && [ -z "$(get network.lanfix.gateway)" ] &&
	[ -z "$(get network.lanfix.dns)" ] && pass lanfix-no-dhcp-server-gateway-dns ||
	fail lanfix-no-dhcp-server-gateway-dns 'a DHCP section, a gateway or a DNS server is set for lanfix'

# the owner's own settings, then the boot after a sysupgrade that kept them: nothing changes
uci -q batch <<'UCI'
set network.lan.proto='static'
set network.lan.ipaddr='192.168.7.9'
set network.lan.netmask='255.255.255.0'
set network.mob.metric='5'
set network.lanfix.ipaddr='192.168.250.1'
set system.@system[0].hostname='cellar'
UCI
uci commit
before=$(show)
apply
[ "$(show)" = "$before" ] && pass second-run-changes-nothing ||
	fail second-run-changes-nothing "lan $(get network.lan.proto) $(get network.lan.ipaddr), mob metric $(get network.mob.metric), hostname $(get system.@system[0].hostname)"
exit "$failed"
