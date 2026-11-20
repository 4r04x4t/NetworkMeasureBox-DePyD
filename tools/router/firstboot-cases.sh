#!/bin/sh
# The first-boot cases of brief RT-1043a3 9.4 (owner decisions 2026-11-20), run by
# hotplug-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace): the stock
# configuration comes from the image's own config_generate and firewall file, and
# /etc/uci-defaults/90-nmb-identity runs under the image's own uci the way /lib/functions.sh
# uci_apply_defaults runs it (sourced in a subshell inside its folder, then uci commit).
# /etc/board.json is a fixture with this board's LAN and WAN device names (the real file is made
# by board_detect on the device). Prints PASS or FAIL per case.
# The last case is the first boot on which the bridge's name is missing (re-check finding 9).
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

# apply: one boot's run of the script, as uci_apply_defaults does it: a script that fails stays
# in the folder for the next boot. A sysupgrade brings the file again (bring).
# The device's boot script has no "set -e" and no "set -u": the script runs here without them too,
# so that it ends where its own lines end it.
bring() { cp "$SCRIPT" /etc/uci-defaults/90-nmb-identity; }
apply() {
	[ ! -e /etc/uci-defaults/90-nmb-identity ] ||
		{ (set +eu && cd /etc/uci-defaults && . ./90-nmb-identity) && rm -f /etc/uci-defaults/90-nmb-identity; } || true
	uci commit
}

# fresh: the stock configuration of a first boot.
fresh() {
	rm -f /etc/config/network /etc/config/system /etc/uci-defaults/90-nmb-identity
	cp /test/firewall.orig /etc/config/firewall
	/bin/config_generate >/dev/null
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

mkdir -p /tmp/lock /tmp/run
fresh
[ "$(get network.lan.ipaddr)" = 192.168.1.1 ] && [ "$(get network.lan.device)" = br-lan ] &&
	pass stock-config || fail stock-config "config_generate gave lan $(get network.lan.device) $(get network.lan.ipaddr)"

bring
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
bring
apply
[ "$(show)" = "$before" ] && [ ! -e /etc/uci-defaults/90-nmb-identity ] && pass second-run-changes-nothing ||
	fail second-run-changes-nothing "lan $(get network.lan.proto) $(get network.lan.ipaddr), mob metric $(get network.mob.metric), hostname $(get system.@system[0].hostname)"

# the bridge's name is not there at the first boot: the fixed address cannot be set. It is not
# marked as done, the script stays, and the next boot (the name is there now) sets it; the
# identity part is not done again (the owner's hostname, set in between, stays).
fresh
uci -q delete network.lan.device
uci commit
bring
apply
first="lanfix '$(get network.lanfix)' marker '$(get system.nmb.lanfix)' identity '$(get system.nmb.identity)' kept $([ -e /etc/uci-defaults/90-nmb-identity ] && echo yes || echo no) zone '$(zone_networks lan)'"
uci -q batch <<'UCI'
set network.lan.device='br-lan'
set system.@system[0].hostname='cellar'
UCI
uci commit
apply
[ "$first" = "lanfix '' marker '' identity '1' kept yes zone 'lan'" ] && [ "$(get network.lanfix.ipaddr)" = 192.168.243.1 ] &&
	[ "$(get network.lanfix.device)" = br-lan ] && [ "$(get system.nmb.lanfix)" = 1 ] && [ "$(zone_networks lan)" = 'lan lanfix' ] &&
	[ "$(get system.@system[0].hostname)" = cellar ] && [ ! -e /etc/uci-defaults/90-nmb-identity ] &&
	pass lanfix-retried-at-the-next-boot ||
	fail lanfix-retried-at-the-next-boot "first boot: $first; second: lanfix '$(get network.lanfix.ipaddr)' marker '$(get system.nmb.lanfix)' hostname '$(get system.@system[0].hostname)'"
exit "$failed"
