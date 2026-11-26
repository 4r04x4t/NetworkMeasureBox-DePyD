# shellcheck shell=sh disable=SC3040,SC2015 # busybox ash has pipefail; "check && pass || fail"
# The ssh cases of guard-cases.sh (brief RT-1043u 4.7, decisions 2026-11-22, rounds 2 to 5): the
# guard's own include and its rule, the LAN device check, board.json; sourced by it (its helpers:
# fixture, guard_case, u, ssh_ok, NFT, NFT_LINE, LOG). Only functions here.
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail

c_ssh() {
	fixture; uci -q delete firewall.nmb_lanssh; uci commit firewall
	guard_case ssh-include-missing ssh ssh_ok
	fixture; rm -rf /etc/nmb-guard
	guard_case ssh-file-missing ssh ssh_ok
	fixture; echo 'tcp dport 22 accept' >"$NFT"
	guard_case ssh-file-other-rule ssh ssh_ok
	fixture; chmod 0666 "$NFT"
	guard_case ssh-file-mode ssh ssh_ok
	fixture; uci set firewall.nmb_lanssh.enabled=0; uci commit firewall
	guard_case ssh-include-disabled ssh ssh_ok
	fixture; uci set firewall.nmb_lanssh.position=chain-append; uci commit firewall
	guard_case ssh-include-moved ssh ssh_ok
	fixture; uci set firewall.nmb_lanssh.chain=input_wan; uci commit firewall
	guard_case ssh-include-other-chain ssh ssh_ok
	fixture; uci set firewall.nmb_lanssh.path=/tmp/x.nft; uci commit firewall
	guard_case ssh-include-other-path ssh ssh_ok
	fixture; rm -rf /etc/nmb-guard; mkdir -p /test/kd; ln -s /test/kd /etc/nmb-guard
	guard_case ssh-folder-a-link ssh ssh_ok
	# the zones are the owner's: whatever they say, the guard writes nothing for them
	fixture; uci set firewall.@zone[0].input=REJECT; uci commit firewall
	guard_case ssh-lan-zone-reject-left-alone '' ssh_ok
	fixture; uci set firewall.@zone[0].input=REJECT; uci -q delete firewall.nmb_lanssh; uci commit firewall
	guard_case ssh-written-though-lan-zone-rejects ssh ssh_ok
	# round 3: the rule names the LAN device only, also when lanfix is left on an uplink device
	# because the repair of the network could not be committed
	for d in eth0.2 wlan0 mob0; do
		fixture; uci set network.lanfix.device="$d"; uci commit network
		uci -q delete firewall.nmb_lanssh; uci commit firewall; rm -rf /etc/nmb-guard
		touch /test/uci.nonetcommit
		guard_case "ssh-names-br-lan-only:$d" ssh k_brlan_only
		rm -f /test/uci.nonetcommit
	done
	# round 4: a LAN device that may be an uplink's gets neither lanfix nor the rule
	fixture; uci set network.lan.device=eth0.2; uci commit network
	guard_case ssh-lan-device-is-an-uplink-refused ssh-removed k_uplink_refused
	fixture; uci rename network.wan=internet; uci set network.lan.device=eth0.2; uci commit network
	guard_case ssh-lan-device-on-a-renamed-wan-refused ssh-removed k_uplink_refused
	fixture; uci -q delete network.wan; uci set network.lan.device=eth0.2; uci commit network
	guard_case ssh-lan-device-on-a-deleted-wan-refused ssh-removed k_uplink_refused
	fixture; uci set network.lan.device=eth0.3; uci commit network
	guard_case ssh-lan-device-a-bare-vlan-refused ssh-removed k_uplink_refused
	fixture; uci add_list network.@device[0].ports=eth0.2; uci commit network
	guard_case ssh-lan-bridge-with-an-uplink-port-refused ssh-removed k_uplink_refused
	# an owner's include of the same place written before the guard's: the guard's is moved first
	fixture; owner_include
	guard_case ssh-include-moved-first ssh k_first
	# round 5: the checker's repro: board.json there, a WAN port in the bridge, zone lan REJECT: the
	# stale rule on br-lan goes
	fixture; board; uci add_list network.@device[0].ports=eth0.2; uci commit network
	uci set firewall.@zone[0].input=REJECT; uci commit firewall
	guard_case ssh-stale-rule-removed ssh-removed k_uplink_refused
	# board.json: its LAN device is taken as it is (no bridge needed); its WAN devices are refused,
	# each path of the two on its own (the other one names another device)
	fixture; board; uci set network.lan.device=eth0.1; uci commit network
	guard_case board-lan-device-taken 'lanfix ssh' k_board_lan
	fixture; board network; uci -q delete network.wan; uci del_list firewall.@zone[1].device=eth0.2; uci commit
	uci set network.lan.device=eth0.2; uci set network.@device[0].name=eth0.2; uci commit network
	guard_case board-network-wan-refused ssh-removed k_board_refused
	fixture; board switch; uci -q delete network.wan; uci del_list firewall.@zone[1].device=eth0.2; uci commit
	uci set network.lan.device=eth0.2; uci set network.@device[0].name=eth0.2; uci commit network
	guard_case board-switch-wan-refused ssh-removed k_board_refused
}
# board [network|switch]: /etc/board.json from the image's board_detect (TL-WR1043ND v1); with an
# argument only that path of the two names the WAN as eth0.2 (the other one names eth9.9)
board() {
	case "${1:-}" in
	network) awk '/"device": "eth0.2"/ && !n++ { sub(/eth0\.2/, "eth9.9") } { print }' /test/board.json >/etc/board.json ;;
	switch) awk '{ l[NR] = $0 } /"device": "eth0.2"/ { last = NR } END { for (i = 1; i <= NR; i++) { if (i == last) sub(/eth0\.2/, "eth9.9", l[i]); print l[i] } }' /test/board.json >/etc/board.json ;;
	*) cp /test/board.json /etc/board.json ;;
	esac
}
k_board_lan() { [ "$(u network.lanfix.device)" = eth0.1 ] && grep -qxF 'iifname "eth0.1" tcp dport 22 accept comment "lan-ssh-guard: key-only ssh on the LAN ports, whatever the zones say"' "$NFT"; }
k_board_refused() { [ ! -e "$NFT" ] && grep -q '^removed ssh rule' "$LOG" && [ "$(u network.lanfix.device)" = br-lan ]; }
k_brlan_only() { ssh_ok && [ "$(cat "$NFT")" = "$NFT_LINE" ] && ! grep -qE 'eth0\.2|wlan0|mob0' "$NFT"; }
k_uplink_refused() {
	[ ! -e "$NFT" ] && ! uci -q get firewall.nmb_lanssh >/dev/null && grep -q '^could not repair ssh$' "$LOG" &&
		grep -q '^could not repair lanfix$' "$LOG" && grep -q '^removed ssh rule: the LAN device may be an uplink device$' "$LOG" &&
		[ "$(u network.lanfix.device)" = br-lan ]
}
k_first() { ssh_ok && [ "$(uci -q show firewall | sed -n 's/^firewall\.\([^.=]*\)=include$/\1/p' | head -n 1)" = nmb_lanssh ] && [ "$(u firewall.owner.path)" = /etc/owner.nft ]; }
# owner_include: an include of the owner's in the guard's place, before the guard's, that drops ssh
owner_include() {
	echo 'tcp dport 22 drop' >/etc/owner.nft
	uci batch <<'EOF'
set firewall.owner=include
set firewall.owner.type='nftables'
set firewall.owner.path='/etc/owner.nft'
set firewall.owner.position='chain-prepend'
set firewall.owner.chain='input'
reorder firewall.owner=0
commit firewall
EOF
}
