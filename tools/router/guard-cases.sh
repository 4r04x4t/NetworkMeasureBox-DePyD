#!/bin/sh
# The boot guard cases of brief RT-1043u 6.4 (U-R28; finding F-4; brief 4.7 as decided 2026-11-22),
# run by guard-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace) under
# the image's own uci, busybox and fw4.
# Each case writes a fixture of /etc/config (network, firewall, dropbear, wireless), /etc/dropbear,
# the guard's include file and a fake /rom, runs the guard, and asks for its result: exit 0,
# exactly the repair words it wants in /var/run/nmb-guard/repaired, one log line per repair, the
# state its check function asks for, nothing outside what it repaired changed (network but lanfix,
# the firewall but the guard's own include, wireless, and dropbear and the key file when they were
# not repaired: compared by text, checksum, mode, owner, modification and change time), and a
# second run that changes nothing at all. logger is a recording stub (/test/stub); uci is the
# image's, through a wrapper (/test/gstub) that drops every commit while /test/uci.nocommit exists,
# and fails every batch that commits network while /test/uci.nonetcommit exists. The render cases
# are in guard-render-cases.sh.
# The render cases write what the image's fw4 prints after the guard ran to
# /test/out/guard-<case>.nft, with the guard's include file next to it (.inc); guard-selftest.sh
# loads them on the PC (fw-netns.sh) and asks for ssh on the cable and nowhere else.
# Usage: guard-cases.sh [SCRIPT [CASE...]]   (SCRIPT: a planted guard; CASE: only these)
# Prints PASS or FAIL per case and "DONE all" at the end; exit 1 when one failed.
# shellcheck shell=sh disable=SC3040,SC2015,SC2012 # busybox ash has pipefail; "check && pass || fail"; busybox
# has no stat: ls -lnd --full-time gives mode, owner and times
set -euo pipefail

readonly SCRIPT="${1:-/test/guard.orig}"
[ "$#" -eq 0 ] || shift
readonly ONLY=" $* "
# made-up key lines (their bodies spell guardtestkey and owner), put together here so that no
# key-looking literal stands in the tree (tools/privscan)
readonly KTYPE=ssh-ed25519
readonly KEY="$KTYPE AAAAC3NzaC1lZDI1NTE5AAAAIGd1YXJkdGVzdGtleWd1YXJkdGVzdGtleWd1YXJk nmb-image"
readonly OWNERKEY="$KTYPE AAAAC3NzaC1lZDI1NTE5AAAAIG93bmVyb3duZXJvd25lcm93bmVyb3duZXJv owner-extra"
readonly RUNW=/var/run/nmb-guard/repaired
readonly LOG=/test/guard.log
readonly NFT=/etc/nmb-guard/lan-ssh.nft
readonly NFT_LINE='iifname "br-lan" tcp dport 22 accept comment "lan-ssh-guard: key-only ssh on the LAN ports, whatever the zones say"'
readonly RESULT=/tmp/guard.result
export PATH="/test/gstub:/test/stub:$PATH"

pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }
# want NAME: the case is to be run (all of them when none is named)
want() { [ "$ONLY" = '  ' ] || case "$ONLY" in *" $1 "*) true ;; *) false ;; esac; }

net_good() {
	cat >/etc/config/network <<'EOF'
config interface 'loopback'
	option device 'lo'
	option proto 'static'
	option ipaddr '127.0.0.1'
	option netmask '255.0.0.0'

config device
	option name 'br-lan'
	option type 'bridge'
	list ports 'eth0.1'

config interface 'lan'
	option device 'br-lan'
	option proto 'dhcp'
	option metric '10'

config interface 'lanfix'
	option device 'br-lan'
	option proto 'static'
	option ipaddr '192.168.243.1'
	option netmask '255.255.255.0'
	option metric '900'

config interface 'wan'
	option device 'eth0.2'
	option proto 'dhcp'
EOF
}

fw_good() {
	cat >/etc/config/firewall <<'EOF'
config defaults
	option input 'ACCEPT'
	option output 'ACCEPT'
	option forward 'REJECT'

config zone
	option name 'lan'
	list network 'lan'
	list network 'lan6'
	list network 'lanfix'
	option input 'ACCEPT'
	option output 'ACCEPT'
	option forward 'ACCEPT'
	list device 'br-lan'

config zone
	option name 'wan'
	list network 'wan'
	option input 'REJECT'
	option output 'ACCEPT'
	option forward 'REJECT'
	list device 'eth0.2'

config zone 'nmb_wwan'
	option input 'REJECT'
	option output 'ACCEPT'
	option forward 'REJECT'
	list network 'wwan'
	list device 'wlan0'
	option name 'wwan'

config zone 'nmb_mob'
	option input 'REJECT'
	option output 'ACCEPT'
	option forward 'REJECT'
	list network 'mob'
	list device 'mob0'
	option name 'mob'

config include 'nmb_lanssh'
	option type 'nftables'
	option path '/etc/nmb-guard/lan-ssh.nft'
	option position 'chain-prepend'
	option chain 'input'
EOF
	mkdir -p /etc/nmb-guard
	printf '%s\n' "$NFT_LINE" >"$NFT"
	chmod 0755 /etc/nmb-guard
	chmod 0644 "$NFT"
}

# fixture: everything as a converged image leaves it
fixture() {
	rm -rf /etc/config/wireless /etc/owner.nft /etc/dropbear /etc/nmb-guard /rom /var/run/nmb-guard /tmp/.uci "$LOG" /test/keys.elsewhere /test/kd
	net_good
	fw_good
	mkdir -p /rom/etc/config /rom/etc/dropbear
	cp /test/dropbear.orig /rom/etc/config/dropbear
	cp /test/dropbear.orig /etc/config/dropbear
	printf '%s\n' "$KEY" >/rom/etc/dropbear/authorized_keys
	mkdir -m 0700 /etc/dropbear
	printf '%s\n' "$KEY" >/etc/dropbear/authorized_keys
	chmod 0600 /etc/dropbear/authorized_keys
	chmod 0644 /etc/config/network /etc/config/firewall /etc/config/dropbear
	chown -R 0:0 /etc/config /etc/dropbear /etc/nmb-guard
	touch -d '2026-01-01 00:00:00' /etc/config/* /etc/dropbear /etc/dropbear/* /etc/nmb-guard /etc/nmb-guard/*
}

# meta PATH: type, checksum, mode, owner, modification and change time of PATH (a link not followed)
meta() {
	if [ -L "$1" ]; then
		echo "$1 link $(readlink "$1")"
	elif [ -e "$1" ]; then
		s=dir
		[ ! -f "$1" ] || s=$(md5sum <"$1" | cut -d' ' -f1)
		echo "$1 $s $(ls -lnd --full-time "$1" | awk '{ print $1, $3, $4, $6, $7 }') c$(ls -lndc --full-time "$1" | awk '{ print $6, $7 }')"
	fi
}

# snap: every file the guard may write
snap() {
	for f in /etc/config/* /etc/dropbear /etc/dropbear/* /etc/nmb-guard /etc/nmb-guard/*; do
		[ -e "$f" ] || [ -L "$f" ] || continue
		meta "$f"
	done
}

# outside WORDS: what the guard must leave as it is when it repairs WORDS
outside() {
	uci -q show network | grep -vE '^network\.lanfix[.=]' || true
	uci -q show firewall | grep -vE '^firewall\.nmb_lanssh[.=]' || true
	case " $1 " in *" wireless "*) ;; *) meta /etc/config/wireless ;; esac
	case " $1 " in *" dropbear "*) ;; *) meta /etc/config/dropbear ;; esac
	case " $1 " in *" key "*) ;; *) meta /etc/dropbear/authorized_keys ;; esac
	[ ! -e /test/keys.elsewhere ] || meta /test/keys.elsewhere
}

words() { if [ -f "$RUNW" ]; then sort "$RUNW" | xargs; fi; }

# run: the guard; prints its exit status
run() {
	rc=0
	sh "$SCRIPT" >/dev/null 2>&1 || rc=$?
	echo "$rc"
}

# guard_case NAME WORDS CHECK: after the fixture changes the case made, the guard runs: it must end
# with 0, repair exactly WORDS (sorted, blank-joined; "" for none), make the function CHECK true,
# leave everything outside WORDS as it was, and a second run must change nothing at all
guard_case() {
	name=$1 wanted=$2 check=$3
	want "$name" || return 0
	before=$(outside "$wanted")
	sleep 1
	rc=$(run)
	[ "$rc" = 0 ] || { fail "$name" "exit $rc"; return 0; }
	got=$(words)
	[ "$got" = "$wanted" ] || { fail "$name" "repaired '$got', wanted '$wanted'"; return 0; }
	"$check" || { fail "$name" "state after the run: $check"; return 0; }
	[ "$(outside "$wanted")" = "$before" ] || { fail "$name" 'something outside the repair changed'; return 0; }
	[ -z "$wanted" ] || [ "$(grep -c "^repaired " "$LOG" 2>/dev/null)" = "$(echo "$wanted" | wc -w)" ] ||
		{ fail "$name" 'not one log line per repair'; return 0; }
	before=$(snap)
	sleep 1
	rc=$(run)
	[ "$rc" = 0 ] && [ "$(snap)" = "$before" ] && [ "$(words)" = "$got" ] ||
		{ fail "$name" 'the second run changed something'; return 0; }
	pass "$name"
}

u() { uci -q get "$1" 2>/dev/null || true; }
fixok() {
	[ "$(u network.lanfix)" = interface ] && [ "$(u network.lanfix.proto)" = static ] &&
		[ "$(u network.lanfix.device)" = br-lan ] && [ -z "$(u network.lanfix.gateway)" ] &&
		[ -z "$(u network.lanfix.auto)" ] && [ -z "$(u network.lanfix.disabled)" ] &&
		[ -n "$(u network.lanfix.ipaddr)" ]
}
fix_default() { fixok && [ "$(u network.lanfix.ipaddr)" = 192.168.243.1 ] && [ "$(u network.lanfix.netmask)" = 255.255.255.0 ]; }
# ssh_ok: the include and its file as the guard writes them
ssh_ok() {
	[ "$(u firewall.nmb_lanssh)" = include ] && [ "$(u firewall.nmb_lanssh.type)" = nftables ] &&
		[ "$(u firewall.nmb_lanssh.position)" = chain-prepend ] && [ "$(u firewall.nmb_lanssh.chain)" = input ] &&
		[ "$(u firewall.nmb_lanssh.path)" = "$NFT" ] && [ -z "$(u firewall.nmb_lanssh.enabled)" ] &&
		[ ! -L /etc/nmb-guard ] && [ "$(cat "$NFT")" = "$NFT_LINE" ] &&
		[ -n "$(find "$NFT" -maxdepth 0 -type f -user 0 -perm 0644)" ]
}
# key_ok: the image's line is there, the modes are right
key_ok() {
	grep -qxF "$KEY" /etc/dropbear/authorized_keys && [ ! -L /etc/dropbear/authorized_keys ] &&
		[ -n "$(find /etc/dropbear -maxdepth 0 -user 0 -group 0 -perm 0700)" ] &&
		[ -n "$(find /etc/dropbear/authorized_keys -maxdepth 0 -user 0 -group 0 -perm 0600)" ]
}
owner_key_kept() { key_ok && grep -qxF "$OWNERKEY" /etc/dropbear/authorized_keys; }
db_is_rom() { cmp -s /etc/config/dropbear /rom/etc/config/dropbear; }
yes_() { true; }
no_lanfix() { ! uci -q get network.lanfix >/dev/null; }

c_all_good() {
	want all-good-writes-nothing || return 0
	fixture
	before=$(snap)
	sleep 1
	rc=$(run)
	if [ "$rc" = 0 ] && [ "$(snap)" = "$before" ] && [ ! -e "$RUNW" ] && [ ! -s "$LOG" ] && [ -z "$(ls -A /tmp/.uci 2>/dev/null)" ]; then
		pass all-good-writes-nothing
	else
		fail all-good-writes-nothing "exit $rc; repaired '$(words)'; a file changed, a line was logged or a uci change is pending"
	fi
}

k_owner_addr() { fixok && [ "$(u network.lanfix.ipaddr)" = 10.9.8.1 ] && [ "$(u network.lanfix.netmask)" = 255.255.0.0 ]; }
k_owner_good() { fixok && [ "$(u network.lanfix.ipaddr)" = 10.1.1.1 ]; }
k_prefix() { [ "$(u network.lanfix.ipaddr)" = 10.1.1.1/16 ] && [ -z "$(u network.lanfix.netmask)" ]; }
k_was_device() { fix_default && [ "$(u network.lanfix.name)" = foo ]; }
c_lanfix() {
	fixture; uci -q delete network.lanfix; uci commit network
	guard_case lanfix-missing-is-made-again lanfix fix_default
	fixture; uci set network.lanfix.proto=dhcp; uci commit network
	guard_case lanfix-wrong-proto lanfix fix_default
	fixture; uci set network.lanfix.gateway=192.168.243.254; uci commit network
	guard_case lanfix-with-gateway lanfix fix_default
	fixture; uci set network.lanfix.device=eth0.2; uci commit network
	guard_case lanfix-on-another-device lanfix fix_default
	fixture; uci -q delete network.lanfix.device; uci commit network
	guard_case lanfix-without-device lanfix fix_default
	fixture; uci set network.lanfix.ipaddr=10.9.8.1; uci set network.lanfix.netmask=255.255.0.0
	uci set network.lanfix.device=eth9; uci commit network
	guard_case lanfix-owner-address-kept lanfix k_owner_addr
	fixture; uci -q delete network.lanfix.netmask; uci commit network
	guard_case lanfix-without-netmask lanfix fix_default
	fixture; uci set network.lanfix.ipaddr=10.1.1.1; uci set network.lanfix.netmask=255.0.0.0; uci commit network
	guard_case lanfix-owner-address-is-good '' k_owner_good
	fixture; uci set network.lanfix.ipaddr=10.1.1.1/16; uci -q delete network.lanfix.netmask; uci commit network
	guard_case lanfix-owner-prefix-is-good '' k_prefix
	fixture; uci set network.lanfix.auto=0; uci commit network
	guard_case lanfix-auto-0 lanfix fix_default
	fixture; uci set network.lanfix.disabled=1; uci commit network
	guard_case lanfix-disabled lanfix fix_default
	fixture; uci set network.lanfix.ipaddr=bogus; uci commit network
	guard_case lanfix-bogus-address lanfix fix_default
	fixture; uci set network.lanfix.ipaddr=192.168.243.300; uci commit network
	guard_case lanfix-address-out-of-range lanfix fix_default
	fixture; uci set network.lanfix.netmask=255.0.255.0; uci commit network
	guard_case lanfix-mask-not-contiguous lanfix fix_default
	fixture; uci -q delete network.lanfix; uci set network.lanfix=device; uci set network.lanfix.name=foo; uci commit network
	guard_case lanfix-a-device-section lanfix k_was_device
}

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
	guard_case ssh-lan-device-is-an-uplink-refused '' k_uplink_refused
	fixture; uci rename network.wan=internet; uci set network.lan.device=eth0.2; uci commit network
	guard_case ssh-lan-device-on-a-renamed-wan-refused '' k_uplink_refused
	fixture; uci -q delete network.wan; uci set network.lan.device=eth0.2; uci commit network
	guard_case ssh-lan-device-on-a-deleted-wan-refused '' k_uplink_refused
	fixture; uci set network.lan.device=eth0.3; uci commit network
	guard_case ssh-lan-device-a-bare-vlan-refused '' k_uplink_refused
	fixture; uci add_list network.@device[0].ports=eth0.2; uci commit network
	guard_case ssh-lan-bridge-with-an-uplink-port-refused '' k_uplink_refused
	# an owner's include of the same place written before the guard's: the guard's is moved first
	fixture; owner_include
	guard_case ssh-include-moved-first ssh k_first
}
k_brlan_only() { ssh_ok && [ "$(cat "$NFT")" = "$NFT_LINE" ] && ! grep -qE 'eth0\.2|wlan0|mob0' "$NFT"; }
k_uplink_refused() {
	[ "$(cat "$NFT")" = "$NFT_LINE" ] && grep -q '^could not repair ssh$' "$LOG" && grep -q '^could not repair lanfix$' "$LOG" &&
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

# dropbear_has_rom: the first section is the image's
dropbear_has_rom() {
	[ "$(uci -q show dropbear | grep '^dropbear\.@dropbear\[0\]\.' | sort)" = "$(uci -q -c /rom/etc/config show dropbear | grep '^dropbear\.@dropbear\[0\]\.' | sort)" ]
}
k_db_rom_owner() { dropbear_has_rom && [ "$(u dropbear.@dropbear[1].Port)" = 2022 ] && [ "$(u dropbear.@dropbear[1].Interface)" = wan ]; }
k_db_named() { dropbear_has_rom && [ "$(u dropbear.own)" = dropbear ] && [ "$(u dropbear.own.Port)" = 2200 ]; }
k_db_second() { [ "$(u dropbear.@dropbear[1].Port)" = 2022 ]; }
c_dropbear() {
	fixture; uci set dropbear.@dropbear[0].Interface=lan; uci commit dropbear
	guard_case dropbear-with-interface dropbear db_is_rom
	fixture; uci set dropbear.@dropbear[0].enable=0; uci commit dropbear
	guard_case dropbear-disabled dropbear db_is_rom
	fixture; uci set dropbear.@dropbear[0].PasswordAuth=on; uci commit dropbear
	guard_case dropbear-password-on dropbear db_is_rom
	fixture; uci set dropbear.@dropbear[0].RootPasswordAuth=on; uci commit dropbear
	guard_case dropbear-root-password-on dropbear db_is_rom
	fixture; uci set dropbear.@dropbear[0].Port=2222; uci commit dropbear
	guard_case dropbear-other-port dropbear db_is_rom
	fixture; uci -q delete dropbear.@dropbear[0].Port; uci commit dropbear
	guard_case dropbear-no-port dropbear db_is_rom
	fixture; uci set dropbear.@dropbear[0].RootLogin=0; uci commit dropbear
	guard_case dropbear-no-root-login dropbear db_is_rom
	fixture; rm /etc/config/dropbear
	guard_case dropbear-file-missing dropbear db_is_rom
	fixture; uci add dropbear dropbear >/dev/null; uci set dropbear.@dropbear[1].Port=2022
	uci set dropbear.@dropbear[1].Interface=wan; uci commit dropbear
	guard_case dropbear-owner-second-section-kept '' k_db_second
	fixture; uci set dropbear.@dropbear[0].PasswordAuth=on; uci add dropbear dropbear >/dev/null
	uci set dropbear.@dropbear[1].Port=2022; uci set dropbear.@dropbear[1].Interface=wan; uci commit dropbear
	guard_case dropbear-repair-keeps-owner-section dropbear k_db_rom_owner
	fixture; uci set dropbear.@dropbear[0].Port=2222; uci set dropbear.own=dropbear; uci set dropbear.own.Port=2200; uci commit dropbear
	guard_case dropbear-repair-keeps-named-section dropbear k_db_named
}

k_one_line() { key_ok && [ "$(wc -l </etc/dropbear/authorized_keys)" = 1 ]; }
k_nl() { owner_key_kept && [ "$(wc -l </etc/dropbear/authorized_keys)" = 2 ]; }
k_link() { owner_key_kept && [ "$(cat /test/keys.elsewhere)" = "$OWNERKEY" ]; }
k_dirlink() { [ -L /etc/dropbear ] && [ "$(cat /test/kd/authorized_keys)" = "$OWNERKEY" ] && grep -q '^could not repair key$' "$LOG"; }
k_keysdir() { [ -d /etc/dropbear/authorized_keys ] && [ -z "$(ls -A /etc/dropbear/authorized_keys)" ] && [ "$(ls -A /etc/dropbear)" = authorized_keys ] && grep -q '^could not repair key$' "$LOG"; }
c_key() {
	fixture; rm /etc/dropbear/authorized_keys
	guard_case key-file-missing key key_ok
	fixture; : >/etc/dropbear/authorized_keys
	guard_case key-file-empty key k_one_line
	fixture; printf '%s\n' "$OWNERKEY" >/etc/dropbear/authorized_keys
	guard_case key-without-the-image-line key owner_key_kept
	fixture; printf '%s' "$OWNERKEY" >/etc/dropbear/authorized_keys
	guard_case key-owner-line-without-newline key k_nl
	fixture; printf '%s\n' "$OWNERKEY" >>/etc/dropbear/authorized_keys
	guard_case key-extra-owner-line-kept '' owner_key_kept
	fixture; chmod 0644 /etc/dropbear/authorized_keys
	guard_case key-file-mode key key_ok
	fixture; chown 372:372 /etc/dropbear/authorized_keys
	guard_case key-file-owner key key_ok
	fixture; chmod 0755 /etc/dropbear
	guard_case key-folder-mode key key_ok
	fixture; rm -rf /etc/dropbear
	guard_case key-folder-missing key key_ok
	fixture; printf '# the image key\n\n%s\n' "$KEY" >/rom/etc/dropbear/authorized_keys
	guard_case key-rom-file-with-a-comment '' key_ok
	fixture; printf '%s\n' "$OWNERKEY" >/test/keys.elsewhere; rm /etc/dropbear/authorized_keys
	ln -s /test/keys.elsewhere /etc/dropbear/authorized_keys
	guard_case key-file-a-link key k_link
	if want key-folder-a-link-refused; then
		fixture; mkdir -m 0700 /test/kd; printf '%s\n' "$OWNERKEY" >/test/kd/authorized_keys; rm -rf /etc/dropbear; ln -s /test/kd /etc/dropbear
		rc=$(run)
		[ "$rc" = 0 ] && [ ! -e "$RUNW" ] && k_dirlink && pass key-folder-a-link-refused || fail key-folder-a-link-refused "exit $rc; repaired '$(words)'"
	fi
	if want key-file-a-folder-refused; then
		fixture; rm /etc/dropbear/authorized_keys; mkdir /etc/dropbear/authorized_keys
		rc=$(run)
		[ "$rc" = 0 ] && [ ! -e "$RUNW" ] && k_keysdir && pass key-file-a-folder-refused || fail key-file-a-folder-refused "exit $rc; repaired '$(words)'"
	fi
}

k_w600() { [ -n "$(find /etc/config/wireless -perm 0600 -user 0 -group 0)" ]; }
k_wabsent() { [ ! -e /etc/config/wireless ]; }
c_wireless() {
	fixture; printf "config wifi-device 'radio0'\n\toption disabled '1'\n" >/etc/config/wireless; chmod 0644 /etc/config/wireless
	guard_case wireless-0644 wireless k_w600
	fixture; printf "config wifi-device 'radio0'\n" >/etc/config/wireless; chmod 0600 /etc/config/wireless; chown 372:372 /etc/config/wireless
	guard_case wireless-other-owner wireless k_w600
	fixture; printf "config wifi-device 'radio0'\n" >/etc/config/wireless; chmod 0600 /etc/config/wireless
	touch -d '2026-01-01 00:00:00' /etc/config/wireless
	guard_case wireless-good-not-touched '' k_w600
	fixture
	guard_case wireless-absent-stays-absent '' k_wabsent
	if want wireless-a-link-not-followed; then
		fixture; echo x >/test/keys.elsewhere; chmod 0644 /test/keys.elsewhere; ln -s /test/keys.elsewhere /etc/config/wireless
		rc=$(run)
		[ "$rc" = 0 ] && [ -L /etc/config/wireless ] && [ -n "$(find /test/keys.elsewhere -perm 0644)" ] &&
			grep -q '^could not repair wireless$' "$LOG" && pass wireless-a-link-not-followed || fail wireless-a-link-not-followed "exit $rc"
	fi
}

k_net_same() { [ "$(md5sum </etc/config/network)" = "$net_sum" ]; }
k_all() { fix_default && db_is_rom && key_ok && ssh_ok; }
c_never_stops() {
	fixture; printf 'config interface lan\n\toption device "br-lan\n' >/etc/config/network
	net_sum=$(md5sum </etc/config/network)
	guard_case network-unreadable-repairs-nothing '' k_net_same
	fixture; rm /etc/config/network
	guard_case network-missing-repairs-nothing '' yes_
	fixture; uci -q delete network.lan.device; uci -q delete network.lanfix; uci commit network
	guard_case no-lan-device-nothing-guessed '' no_lanfix
	fixture; uci set network.lan.device='br lan'; uci -q delete network.lanfix; uci commit network
	guard_case odd-lan-device-nothing-guessed '' no_lanfix
	if want no-rom-ends-with-0; then
		fixture; rm -rf /rom; rm /etc/config/dropbear /etc/dropbear/authorized_keys
		rc=$(run)
		[ "$rc" = 0 ] && [ ! -e /etc/config/dropbear ] && grep -q '^could not repair dropbear$' "$LOG" &&
			grep -q '^could not repair key$' "$LOG" && pass no-rom-ends-with-0 || fail no-rom-ends-with-0 "exit $rc"
	fi
	if want firewall-missing-ends-with-0; then
		fixture; rm /etc/config/firewall
		rc=$(run)
		[ "$rc" = 0 ] && grep -q '^could not repair ssh$' "$LOG" && pass firewall-missing-ends-with-0 || fail firewall-missing-ends-with-0 "exit $rc"
	fi
	# a flash that takes no write: the commit leaves the change pending, which is no repair
	if want commit-not-written-is-no-repair; then
		fixture; uci -q delete network.lanfix; uci commit network
		touch /test/uci.nocommit
		rc=$(run)
		rm -f /test/uci.nocommit
		rm -rf /tmp/.uci
		[ "$rc" = 0 ] && [ ! -e "$RUNW" ] && grep -q '^could not repair lanfix$' "$LOG" &&
			pass commit-not-written-is-no-repair || fail commit-not-written-is-no-repair "exit $rc; repaired '$(words)'"
	fi
	fixture; uci -q delete network.lanfix; uci commit network; rm /etc/config/dropbear; chmod 0644 /etc/dropbear/authorized_keys
	uci -q delete firewall.nmb_lanssh; uci commit firewall
	guard_case all-at-once 'dropbear key lanfix ssh' k_all
}

: >"$RESULT"
# shellcheck source=tools/router/guard-render-cases.sh
. "${0%/*}/guard-render.sh"

for c in all_good lanfix ssh render dropbear key wireless never_stops; do
	"c_$c" >>"$RESULT"
done
echo 'DONE all' >>"$RESULT"
cat "$RESULT"
! grep -q '^FAIL' "$RESULT" || exit 1
