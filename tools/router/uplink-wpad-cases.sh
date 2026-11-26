# shellcheck shell=sh disable=SC3040,SC2015,SC2034 # busybox ash has pipefail; "check && pass || fail";
# at_first is read by the helpers of uplink-cases.sh
# The cases of uplink-cases.sh for the supplicant service and for the upgrade from an RT-1043a3-3
# image (brief RT-1043u 6.1; U-R17 for its first-boot part), sourced by it before its cases run
# (its helpers: first, pass, fail, want). Only functions are defined here.
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail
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
