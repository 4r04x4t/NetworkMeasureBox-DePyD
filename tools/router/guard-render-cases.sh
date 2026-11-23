# shellcheck shell=sh disable=SC3040,SC2015 # busybox ash has pipefail; "check && pass || fail"
# The render cases of guard-cases.sh (brief RT-1043u 4.7, decision 2026-11-22), sourced by it (its
# helpers: fixture, run, want, pass, fail, owner_include): the guard runs on a changed fixture,
# then what the image's fw4 prints is written to /test/out/guard-<case>.nft for guard-selftest.sh,
# which loads it with the PC's nft (every include line replaced by its file). Only functions here.
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail

# render NAME [WARNING]: what fw4 prints now; fw4 must warn of nothing but WARNING (an extended
# regular expression)
render() {
	echo 'Linux version 5.10.221 (builder@buildhost) (mips-openwrt-linux-musl-gcc (OpenWrt GCC 11.2.0) 11.2.0) #0 Mon Jul 15 22:16:20 2024' >/proc/version
	mkdir -p /test/out
	rm -f "/test/out/guard-$1.nft"
	r=0
	ACTION=print utpl -S /usr/share/firewall4/main.uc >"/test/out/guard-$1.nft" 2>"/test/out/guard-$1.err" || r=$?
	# the files the print includes, as they are now: the PC loads these, not what a later case left
	rm -rf "/test/out/guard-$1.inc"
	sed -n 's/^\t\tinclude "\(\/[^"]*\)"$/\1/p' "/test/out/guard-$1.nft" >"/test/out/guard-$1.paths"
	while IFS= read -r f; do
		mkdir -p "/test/out/guard-$1.inc${f%/*}"
		cp "$f" "/test/out/guard-$1.inc$f" || r=1
	done <"/test/out/guard-$1.paths"
	if [ "$r" = 0 ] && grep -q '^table inet fw4 {$' "/test/out/guard-$1.nft" &&
		! grep '^\[!\]' "/test/out/guard-$1.err" | grep -qvE -- "${2:-^$}"; then
		pass "render-$1"
	else
		fail "render-$1" "fw4 print ended with $r: $(grep '^\[!\]' "/test/out/guard-$1.err" | tr '\n' ' ')"
	fi
}
# r_case NAME [WARNING]: the fixture was changed for NAME; the include starts missing, the guard
# writes it
r_case() {
	want "render-$1" || return 0
	uci -q delete firewall.nmb_lanssh || true
	uci commit firewall
	rm -rf /etc/nmb-guard
	run >/dev/null
	render "$1" "${2:-}"
}
c_render() {
	fixture; r_case base
	fixture; uci set firewall.@zone[0].input=REJECT; uci commit firewall; r_case lan-reject
	fixture; uci add_list firewall.@zone[1].device=br-lan; uci reorder firewall.@zone[1]=1; uci commit firewall; r_case wan-first
	fixture; uci set firewall.@zone[0].enabled=0; uci set firewall.@defaults[0].input=REJECT; uci commit firewall
	r_case lan-disabled '^\[!\] Section @zone\[0\] \(lan\) is disabled, ignoring section$'
	fixture; uci set firewall.@zone[0].input=accept; uci commit firewall; r_case lan-lowercase
	# round 3: lanfix on the WAN port and its repair not committed; WAN port 22 must stay closed
	fixture; uci set network.lanfix.device=eth0.2; uci commit network
	touch /test/uci.nonetcommit; r_case lanfix-on-wan; rm -f /test/uci.nonetcommit; rm -rf /tmp/.uci
	# round 4: the WAN interface renamed and the LAN device set to the WAN port: no rule, WAN 22 closed
	fixture; uci rename network.wan=internet; uci set network.lan.device=eth0.2; uci commit network; r_case lan-on-renamed-wan
	# an owner's include that drops ssh, written before the guard's
	fixture; owner_include; r_case owner-drop-first
}
