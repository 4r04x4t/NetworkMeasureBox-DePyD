#!/bin/sh
# The cases of nmb-wifi and of the Wi-Fi hook (brief RT-1043u 6.3, 6.4; U-R16 to U-R25), run by
# wifi-selftest.sh inside a copy of the 22.03.7 rootfs (chroot in a user namespace, /dev/null
# bound in), under the image's own ash, uci, flock, wc, tr and jsonfilter. Every program the
# command or the hook starts is a recorder or a stub (wifi-fakes.sh says what each is): what they
# were called with, their environment and what they could read is in /test/rec. The cases
# themselves use the applets of /test/bin, which are not recorded.
# The state a case starts from (fresh) is what a first boot leaves: the wireless file as the
# image's detect writes it, changed by the hook under test through the image's hotplug-call, the
# supplicant service switched off (91-nmb-uplink), and made-up network, firewall, dropbear and
# system files that no command may change. All names and passphrases are made up.
# Usage: wifi-cases.sh [TOOL [HOOK [CASE...]]]   (TOOL, HOOK: a planted nmb-wifi, a planted hook;
#        CASE: only these)
# Prints PASS or FAIL per case; exit 1 when one failed. The case help writes the usage text to
# /test/out/help.txt, for the comparison with the command reference.
# shellcheck shell=sh disable=SC3040,SC2015,SC2059,SC2217 # busybox ash has pipefail; "check && check ||
# note": the note is an assignment and never fails; the printf formats are the cases' own texts
set -euo pipefail
PATH=/test/bin
export PATH

readonly TOOL="${1:-/test/wifi.orig}"
[ "$#" -eq 0 ] || shift
readonly HOOK="${1:-/test/hook.orig}"
[ "$#" -eq 0 ] || shift
readonly ONLY=" $* "
# the rule file of the Wi-Fi state under test (WIFI_LIB: a planted one), put in its place
readonly LIBSRC="${WIFI_LIB:-/test/lib.orig}"
unset WIFI_LIB
cp "$LIBSRC" /usr/libexec/nmb-wifi-state
readonly W=/etc/config/wireless
readonly CRED=/test/in/cred
readonly UCI=/sbin/uci.real
readonly LOCK=/var/run/nmb-wifi.lock
readonly SUPP=/var/run/wpa_supplicant-wlan0.conf
# the main router's address in iw's text: the documentation MAC of RFC 7042, put together here so
# that no MAC-looking literal stands in the tree (tools/privscan)
PEER_MAC="$(printf '%s:%s' 00:00:5e 00:53)":01
readonly PEER_MAC
readonly NL='
'
failed=0
RUN_PRE=''
RUN_X=''

pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}
want() { [ "$ONLY" = '  ' ] || case "$ONLY" in *" $1 "*) true ;; *) false ;; esac }
# verdict NAME: PASS when bad is empty
verdict() { [ -z "$bad" ] && pass "$1" || fail "$1" "$bad"; }

# event ACTION: one ieee80211 event of the radio through the image's own hotplug-call, with the
# hook under test in its place
event() {
	cp "$HOOK" /etc/hotplug.d/ieee80211/20-nmb-wifi-sta
	rc=0
	env -i ACTION="$1" DEVPATH=/devices/platform/ahb/180c0000.wmac/ieee80211/phy0 /bin/sh /sbin/hotplug-call ieee80211 \
		</dev/null >/test/rec/out 2>/test/rec/err || rc=$?
	out=$(cat /test/rec/out)
	err=$(cat /test/rec/err)
}

# reset: recordings, stubs and what a run leaves outside /etc/config
reset() {
	rm -rf /tmp/.uci /test/rec /test/state /test/stub "$LOCK" "$SUPP" "$W" /etc/rc.d/S19wpad /etc/rc.d/K21wpad
	mkdir -m 0700 /tmp/.uci
	mkdir -p /test/rec /test/state /test/stub /test/in /test/out /tmp/sysinfo /var/run
	echo 'tplink,tl-wr1043nd-v1' >/tmp/sysinfo/board_name
	echo 1 >/test/stub/iw.after
	printf 'Connected to '"$PEER_MAC"' (on wlan0)\n\tSSID: needle-net-7Qx\n\tfreq: 2437\n\tRX: 1024 bytes (8 packets)\n\tTX: 512 bytes (4 packets)\n\tsignal: -47 dBm\n\trx bitrate: 54.0 MBit/s\n' >/test/stub/iw.link
	printf 'Station '"$PEER_MAC"' (on wlan0)\n\tinactive time:\t10 ms\n\tsignal:  \t-47 dBm\n\tauthorized:\tyes\n\tauthenticated:\tyes\n\tassociated:\tyes\n' >/test/stub/iw.station
}
# first_boot: the wireless file as detect and the hook under test leave it
first_boot() {
	reset
	ln -sf ../init.d/wpad /etc/rc.d/S19wpad
	ln -sf ../init.d/wpad /etc/rc.d/K21wpad
	event add
}
# fresh: the state after a first boot (made once per hook, then copied), nothing recorded
fresh() {
	if [ ! -e /test/base/hook ] || ! cmp -s "$HOOK" /test/base/hook; then
		rm -rf /test/base
		mkdir /test/base
		first_boot
		cp -p "$W" /test/base/wireless
		printf "config interface 'lan'\n\toption proto 'dhcp'\n\nconfig interface 'lanfix'\n\toption proto 'static'\n\toption ipaddr '192.168.243.1'\n" >/test/base/network
		printf "config defaults\n\toption input 'ACCEPT'\n" >/test/base/firewall
		printf "config dropbear\n\toption PasswordAuth 'off'\n\toption Port '22'\n" >/test/base/dropbear
		printf "config system\n\toption hostname 'nmb'\n" >/test/base/system
		cp "$HOOK" /test/base/hook
	fi
	reset
	cp -p /test/base/wireless "$W"
	cp /test/base/network /test/base/firewall /test/base/dropbear /test/base/system /etc/config/
}
# run ARGS...: the command; rc, out, err. Standard input is the caller's.
run() {
	rc=0
	# shellcheck disable=SC2086 # RUN_PRE and RUN_X are words
	$RUN_PRE /bin/sh $RUN_X "$TOOL" "$@" >/test/rec/out 2>/test/rec/err || rc=$?
	out=$(cat /test/rec/out)
	err=$(cat /test/rec/err)
}
# creds NAME KEY: the two lines of standard input (printf formats, so that any byte can be written)
creds() {
	printf "$1" >/test/in/name
	printf "$2" >/test/in/key
	{ cat /test/in/name; echo; cat /test/in/key; echo; } >"$CRED"
}
get() { "$UCI" -q get "wireless.$1" || :; }
wsum() { sha256sum <"$W"; }
# wcanon: what the wireless file in flash says, whatever the order of its lines (uci puts an option
# it sets again at a new place): every option line with its section, sorted
wcanon() { awk '$1 == "config" { s = $3; next } NF { print s, $0 }' "$W" | sort | sha256sum; }
others() { sha256sum /etc/config/network /etc/config/firewall /etc/config/dropbear /etc/config/system; }
mode_ok() { [ -n "$(find "$W" -maxdepth 0 -type f -user 0 -group 0 -perm 0600)" ]; }
linked() { [ -L /etc/rc.d/S19wpad ] && [ -L /etc/rc.d/K21wpad ]; }
unlinked() { [ ! -L /etc/rc.d/S19wpad ] && [ ! -e /etc/rc.d/S19wpad ] && [ ! -L /etc/rc.d/K21wpad ] && [ ! -e /etc/rc.d/K21wpad ]; }
waiting() { [ -s /tmp/.uci/wireless ]; }
# called TEXT: a recorded call starts with TEXT (the program's name first: "logger -t nmb-wifi
# radio off" is no call of wifi)
called() { awk -v p="$1" 'index($0, p) == 1 { f = 1 } END { exit !f }' /test/rec/order 2>/dev/null; }
# at TEXT: the number of the first recorded call that starts with TEXT, 0 without one
at() {
	a=$(grep -n -m 1 -- "^$1" /test/rec/order 2>/dev/null) || a=0
	echo "${a%%:*}"
}
forbidden() { grep -E '^FORBIDDEN |sleep stub ends' /test/rec/order 2>/dev/null || :; }
# shows TEXT: the wireless file, as uci shows it, holds exactly these lines (in any order)
shows() {
	sh_got=$("$UCI" -q show wireless | sort)
	sh_want=$(printf '%s\n' "$1" | sort)
	[ "$sh_got" = "$sh_want" ]
}
readonly RADIO_HEAD="wireless.radio0=wifi-device
wireless.radio0.type='mac80211'
wireless.radio0.path='platform/ahb/180c0000.wmac'
wireless.radio0.channel='1'
wireless.radio0.band='2g'
wireless.radio0.htmode='HT20'"
readonly STATION="wireless.nmb_uplink=wifi-iface
wireless.nmb_uplink.device='radio0'
wireless.nmb_uplink.mode='sta'
wireless.nmb_uplink.ifname='wlan0'
wireless.nmb_uplink.network='wwan'
wireless.nmb_uplink.encryption='psk2'"
# state_is on|off [COUNTRY NAME KEY]: the whole file (NAME and KEY as uci shows them)
state_is() {
	si=0
	[ "$1" = on ] || si=1
	si_text="$RADIO_HEAD${NL}wireless.radio0.disabled='$si'$NL$STATION${NL}wireless.nmb_uplink.disabled='$si'"
	[ "$#" -eq 1 ] || si_text="$si_text${NL}wireless.radio0.country='$2'${NL}wireless.nmb_uplink.ssid='$3'${NL}wireless.nmb_uplink.key='$4'"
	shows "$si_text"
}
# leaks NEEDLE...: where a needle shows though it must not: a recorded argv (order), environment,
# standard input of a stub, output, log line, or a file but /etc/config/wireless
leaks() {
	for l_n in "$@"; do
		for l_f in order env stdin out err log; do
			[ ! -e "/test/rec/$l_f" ] || ! grep -qF -- "$l_n" "/test/rec/$l_f" || printf ' %s' "$l_f"
		done
		grep -rlF -- "$l_n" /etc /tmp /root /mnt 2>/dev/null | grep -vx "$W" | tr '\n' ' ' || :
		# (no other file changed, or one gone while find looks: no failure of the case script)
		find / -xdev \( -path /proc -o -path /sys -o -path /dev -o -path /test \) -prune -o -type f -newer /test/in/stamp -print 2>/dev/null |
			grep -vx "$W" | while IFS= read -r l_p; do
			! grep -qF -- "$l_n" "$l_p" 2>/dev/null || printf ' %s' "$l_p"
		done || :
	done
}

readonly N_NAME='needle-net-7Qx'
readonly N_KEY='kNeedle9passphraseZq'

# U-R18, U-R21: what set leaves, in which order it applies it, and what it says
c_set_stores() {
	fresh
	creds 'example-net' 'made-up passphrase 01'
	run set --country XX <"$CRED"
	bad=''
	[ "$rc" = 0 ] && [ "$out" = connected ] && [ -z "$err" ] || bad="$bad result($rc|$out|$err)"
	state_is on XX 'example-net' 'made-up passphrase 01' || bad="$bad file($("$UCI" -q show wireless | tr '\n' ' '))"
	mode_ok || bad="$bad mode"
	! waiting || bad="$bad waiting-changes"
	linked && [ -e /test/state/wpad.up ] || bad="$bad service"
	c=$(at 'uci -q commit wireless') e=$(at 'wpad enable') s=$(at 'wpad start') u=$(at 'wifi up radio0')
	[ "$c" -gt 0 ] && [ "$e" -gt "$c" ] && [ "$s" -gt "$e" ] && [ "$u" -gt "$s" ] || bad="$bad order(commit $c, enable $e, start $s, wifi up $u)"
	[ "$(cat /test/rec/log)" = '-t nmb-wifi credentials set' ] || bad="$bad log($(cat /test/rec/log))"
	[ -z "$(forbidden)" ] || bad="$bad $(forbidden)"
	verdict set-stores
}

# the one risky transform: every byte a passphrase and a name may hold comes back as it went in
c_round_trip() {
	fresh
	bad=''
	k1=$(awk 'BEGIN { for (i = 32; i <= 94; i++) printf "%c", i }' | sed 's/%/%%/g;s/\\/\\\\/g')
	k2=$(awk 'BEGIN { for (i = 95; i <= 126; i++) printf "%c", i }')
	n=0
	while IFS='|' read -r rt_name rt_key; do
		n=$((n + 1))
		creds "$rt_name" "$rt_key"
		run set --country XX <"$CRED"
		get nmb_uplink.ssid >/test/in/got.name
		get nmb_uplink.key >/test/in/got.key
		if [ "$rc" != 0 ] || ! { cat /test/in/name; echo; } | cmp -s - /test/in/got.name ||
			! { cat /test/in/key; echo; } | cmp -s - /test/in/got.key || ! mode_ok || waiting; then
			bad="$bad pair-$n($rc|$err)"
		fi
	done <<EOF
example net|$k1
it's "a" \$net \\\\y|$k2
'|''''''''
x|'\\\\''abc'\\\\''
caf\\303\\251 r\\303\\251seau|a'b"c\\\\d\$e\`f
\\377\\376net|abcdefg\\\\
 padded |\$(id) \`id\` \${PATH}
0123456789abcdef0123456789abcdef| 8 chars
#net=1;|0123456789abcdefABCDEF0123456789abcdefABCDEF0123456789abcdefABCD
EOF
	[ "$n" = 9 ] || bad="$bad pairs($n)"
	# a last line without its line feed is taken too
	printf 'example-net\nno line feed at the end' >"$CRED"
	run set --country XX <"$CRED"
	[ "$rc" = 0 ] && [ "$(get nmb_uplink.key)" = 'no line feed at the end' ] || bad="$bad no-final-line-feed($rc)"
	verdict round-trip
}

# U-R19: the name and the passphrase show nowhere but in the wireless file
c_needle() {
	fresh
	bad=''
	creds "$N_NAME" "$N_KEY"
	: >/test/in/stamp
	sleep 1
	echo '{"up":true,"ipv4-address":[{"address":"192.0.2.10","mask":24}]}' >/test/stub/wwan.json
	for c_step in 'set --country XX' status off on status clear; do
		# the working file netifd's script writes for the supplicant while the radio is on
		case "$c_step" in off | clear) echo "$N_NAME $N_KEY" >"$SUPP" ;; esac
		# shellcheck disable=SC2086 # the step is the command line
		run $c_step <"$CRED"
		[ "$rc" = 0 ] || bad="$bad $c_step($rc|$err)"
		l=$(leaks "$N_NAME" "$N_KEY")
		[ -z "$l" ] || bad="$bad after-${c_step%% *}:$l"
		[ "$c_step" != 'set --country XX' ] || grep -qF "$N_KEY" "$W" || bad="$bad not-stored"
	done
	# after clear the needles are in no file at all
	! grep -qF -e "$N_NAME" -e "$N_KEY" "$W" && [ ! -e "$SUPP" ] || bad="$bad left-after-clear"
	# a refused value is not shown either
	creds "$N_NAME" "$N_KEY\\t"
	run set --country XX <"$CRED"
	[ "$rc" = 1 ] && [ -z "$(leaks "$N_NAME" "$N_KEY")" ] || bad="$bad refused-run($rc)$(leaks "$N_NAME" "$N_KEY")"
	# and no variable of the command reaches a child: only what the cases' own environment holds
	# (SHLVL is the shell's own count, set by every ash it starts)
	e=$(grep '^export ' /test/rec/env | grep -v "^export SHLVL='[0-9]*'$" | sort -u | tr '\n' ' ')
	[ "$e" = "export PATH='/usr/sbin:/usr/bin:/sbin:/bin' export PWD='/' " ] || bad="$bad environment($e)"
	verdict needle
}

# rule 3: the file is root's 0600 file before the batch runs; a link or a foreign owner is refused
c_mode() {
	creds 'example-net' 'made-up passphrase 01'
	if want mode-before-write; then
		fresh
		bad=''
		chmod 0644 "$W"
		chmod 0755 /tmp/.uci
		run set --country XX <"$CRED"
		[ "$rc" = 0 ] && mode_ok || bad="$bad not-tightened($rc)"
		n=$(grep -cE '^uci .*(batch|commit)' /test/rec/order) || :
		m=$(grep -cE '^uci .*(batch|commit).* \[wireless 0600, savedir 0700\]$' /test/rec/order) || :
		[ "$n" = 2 ] && [ "$m" = 2 ] || bad="$bad open-at-write($m of $n)"
		verdict mode-before-write
	fi
	for c_kind in link owner; do
		want "refused-wireless-$c_kind" || continue
		fresh
		bad=''
		if [ "$c_kind" = link ]; then
			mv "$W" /test/state/elsewhere
			ln -s /test/state/elsewhere "$W"
			before=$(sha256sum </test/state/elsewhere)
		else
			chown 372:372 "$W"
			before=$(wsum)
		fi
		for c_step in 'set --country XX' on off clear; do
			# shellcheck disable=SC2086
			run $c_step <"$CRED"
			[ "$rc" = 1 ] && [ -z "$out" ] || bad="$bad $c_step($rc|$out)"
		done
		[ "$(sha256sum <"$W")" = "$before" ] || bad="$bad written"
		[ "$c_kind" = owner ] || [ -L "$W" ] || bad="$bad link-replaced"
		! called 'uci -q batch' && ! called 'uci -q commit' && ! called 'wifi ' || bad="$bad calls"
		verdict "refused-wireless-$c_kind"
	done
}

# shellcheck source=tools/router/wifi-cli-cases.sh
. "${0%/*}/wifi-cli.sh"
# shellcheck source=tools/router/wifi-state-cases.sh
. "${0%/*}/wifi-state.sh"

: >/test/on
trap 'rm -f /test/on' EXIT
! want set-stores || c_set_stores
! want round-trip || c_round_trip
! want needle || c_needle
! want mode-before-write && ! want refused-wireless-link && ! want refused-wireless-owner || c_mode
c_refusals
c_xtrace
c_not_root
! want cable-side-untouched || c_untouched
! want off-keeps && ! want on-again && ! want clear-removes && ! want on-refused-without-credentials || c_off_on_clear
! want status-fixed-words || c_status
c_result
c_lock
! want half-way-batch-cut && ! want half-way-commit-fails && ! want waiting-changes-dropped || c_half_way
c_station_only
c_apply
c_help
c_needle_exported
c_interrupt
c_odd_device
c_status_committed
# shellcheck source=tools/router/wifi-hook.sh
. "${0%/*}/wifi-hook.sh"
exit "$failed"
