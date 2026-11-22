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
	printf 'Connected to 00:00:5e:00:53:01 (on wlan0)\n\tSSID: needle-net-7Qx\n\tfreq: 2437\n\tRX: 1024 bytes (8 packets)\n\tTX: 512 bytes (4 packets)\n\tsignal: -47 dBm\n\trx bitrate: 54.0 MBit/s\n' >/test/stub/iw.link
	printf 'Station 00:00:5e:00:53:01 (on wlan0)\n\tinactive time:\t10 ms\n\tsignal:  \t-47 dBm\n\tauthorized:\tyes\n\tauthenticated:\tyes\n\tassociated:\tyes\n' >/test/stub/iw.station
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

# refused NAME RC ARGS...: the run with $CRED on standard input ends with RC, says why on standard
# error (for RC 2 with the usage), prints nothing, writes nothing and starts nothing; the values
# (they hold QZQ) are not shown; for RC 2 standard input is still unread
refused() {
	r_name=$1 r_rc=$2
	shift 2
	want "$r_name" || return 0
	fresh
	bad=''
	before=$(wsum)
	{
		run "$@"
		IFS= read -r r_rest || :
	} <"$CRED"
	[ "$rc" = "$r_rc" ] && [ -z "$out" ] || bad="$bad result($rc|$out)"
	case "$r_rc:$err" in
	1:'nmb-wifi: refused: '*"$NL"*) bad="$bad more-than-one-line" ;;
	1:'nmb-wifi: refused: '*) [ "$r_name" != refuse-xtrace ] && [ "$r_name" != refuse-allexport ] || bad="$bad not-refused-for-the-shell-option" ;;
	1:*'nmb-wifi: refuses to run with xtrace ('*) [ "$r_name" = refuse-xtrace ] || bad="$bad message($err)" ;;
	1:*'nmb-wifi: refuses to run with allexport ('*) [ "$r_name" = refuse-allexport ] || bad="$bad message($err)" ;;
	2:'nmb-wifi: '*"${NL}Usage: nmb-wifi set --country CC | on | off | clear | status | --help$NL"*) ;;
	*) bad="$bad message($err)" ;;
	esac
	case "$out$err" in *QZQ*) bad="$bad value-shown" ;; esac
	[ "$(wsum)" = "$before" ] && ! waiting && unlinked || bad="$bad changed"
	! called 'uci -q batch' && ! called 'wifi ' && ! called 'wpad ' && ! called 'logger ' || bad="$bad calls"
	[ "$r_rc" != 2 ] && [ "$r_name" != refuse-xtrace ] && [ "$r_name" != refuse-allexport ] || [ "${r_rest:-}" = "$(head -n 1 "$CRED")" ] || bad="$bad standard-input-read"
	verdict "$r_name"
}

# U-R20, U-R25: the checks of rule 4, each with the smallest value that breaks it
c_refusals() {
	creds 'QZQ-net' 'QZQ4567'
	refused refuse-key-7 1 set --country XX
	creds 'QZQ-net' 'QZQ456789abcdef0123456789abcdef0123456789abcdef0123456789abcdefg'
	refused refuse-key-64-not-hex 1 set --country XX
	creds 'QZQ-net' 'QZQ456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef01'
	refused refuse-key-65 1 set --country XX
	creds 'QZQ-net' 'QZQ made-up \303\251'
	refused refuse-key-not-ascii 1 set --country XX
	creds 'QZQ-net' 'QZQ made-up\tkey'
	refused refuse-key-control 1 set --country XX
	creds '' 'QZQ made-up key'
	refused refuse-name-empty 1 set --country XX
	creds 'QZQ456789abcdef0123456789abcdef01' 'QZQ made-up key'
	refused refuse-name-33 1 set --country XX
	creds 'QZQ\033net' 'QZQ made-up key'
	refused refuse-name-control 1 set --country XX
	creds 'QZQ\177net' 'QZQ made-up key'
	refused refuse-name-control 1 set --country XX
	creds 'QZQ-net\r' 'QZQ made-up key\r'
	refused refuse-name-control 1 set --country XX
	# a NUL byte (the shell's read drops it without a word, m2)
	creds 'QZQ-n\000et' 'QZQ made-up key'
	refused refuse-nul 1 set --country XX
	creds 'QZQ-net' 'QZQ made-up\000 key'
	refused refuse-nul 1 set --country XX
	creds 'QZQ-net' '\000QZQ made-up key'
	refused refuse-nul 1 set --country XX
	# more than a name and a passphrase can be: refused by its own rule, before any other
	if want refuse-too-long; then
		fresh
		creds 'QZQ-net' "QZQ$(printf '%0125d' 0)"
		before=$(wsum)
		run set --country XX <"$CRED"
		[ "$rc" = 1 ] && [ "$err" = 'nmb-wifi: refused: standard input is longer than a network name and a passphrase' ] &&
			[ "$(wsum)" = "$before" ] && pass refuse-too-long || fail refuse-too-long "$rc|$err"
	fi
	printf 'QZQ-net-and-nothing-else\n' >"$CRED"
	refused refuse-one-line 1 set --country XX
	: >"$CRED"
	refused refuse-one-line 1 set --country XX
	printf 'QZQ-net\nQZQ made-up key\nQZQ third line\n' >"$CRED"
	refused refuse-three-lines 1 set --country XX
	printf 'QZQ-net\nQZQ made-up key\n\n' >"$CRED"
	refused refuse-three-lines 1 set --country XX
	# the arguments: standard input is not read
	creds 'QZQ-net' 'QZQ made-up key'
	for c_cc in xx X XXX X1 'X ' ''; do
		refused refuse-country-form 2 set --country "$c_cc"
	done
	refused refuse-no-country 2 set
	refused refuse-no-country 2 set --country
	refused refuse-no-country 2 set XX QZQ-net
	refused refuse-extra-argument 2 set --country XX QZQ-net
	refused refuse-extra-argument 2 set --country XX QZQ-net 'QZQ made-up key'
	refused refuse-extra-argument 2 on QZQ-net
	refused refuse-extra-argument 2 status QZQ-net
	refused refuse-extra-argument 2 clear --country XX
	refused refuse-unknown-command 2
	refused refuse-unknown-command 2 QZQ-net
	refused refuse-unknown-command 2 up
	refused refuse-unknown-command 2 --help QZQ
}

# rule 1: a traced shell is refused before anything is read
c_xtrace() {
	creds 'QZQ-net' 'QZQ made-up key'
	RUN_X=-x
	refused refuse-xtrace 1 set --country XX
	RUN_X=''
	RUN_PRE='env SHELLOPTS=braceexpand:xtrace'
	refused refuse-xtrace 1 set --country XX
	RUN_PRE=''
	# rule 1, m1: under allexport every variable of the script would reach its children
	RUN_X=-a
	refused refuse-allexport 1 set --country XX
	RUN_X=''
	RUN_PRE='env SHELLOPTS=allexport'
	refused refuse-allexport 1 set --country XX
	RUN_PRE=''
}
c_not_root() {
	creds 'QZQ-net' 'QZQ made-up key'
	want refuse-not-root || return 0
	fresh
	echo 372 >/test/stub/id
	bad=''
	before=$(wsum)
	for c_step in 'set --country XX' on off clear status; do
		# shellcheck disable=SC2086
		run $c_step <"$CRED"
		[ "$rc" = 1 ] && [ -z "$out" ] && [ "$err" = 'nmb-wifi: refused: must be run by root' ] || bad="$bad $c_step($rc|$out|$err)"
	done
	[ "$(wsum)" = "$before" ] && ! called 'uci ' || bad="$bad changed"
	verdict refuse-not-root
}

# U-R21, U-R03: no command, right or wrong, touches the cable side
c_untouched() {
	fresh
	bad=''
	before=$(others)
	echo "$N_NAME $N_KEY" >"$SUPP"
	creds 'example-net' 'made-up passphrase 01'
	for c_step in status 'set --country XX' status off on clear on 'set --country' bogus; do
		# shellcheck disable=SC2086
		run $c_step <"$CRED"
	done
	creds 'example-net' 'short'
	run set --country XX <"$CRED"
	[ "$(others)" = "$before" ] || bad="$bad files-changed"
	[ -z "$(forbidden)" ] || bad="$bad $(forbidden | tr '\n' ' ')"
	# and no program but these was started at all
	p=$(sed 's/ .*//' /test/rec/order | sort -u | grep -vxE 'cat|chmod|find|flock|head|id|iw|jsonfilter|logger|mkdir|rm|sed|tr|ubus|uci|wc|wifi|wpad' | tr '\n' ' ') || :
	[ -z "$p" ] || bad="$bad other-programs($p)"
	verdict cable-side-untouched
}

# U-R23, U-R17: off keeps the credentials, on brings them back, clear removes them; the service
# is on exactly while the station is
c_off_on_clear() {
	fresh
	creds 'example-net' 'made-up passphrase 01'
	run set --country XX <"$CRED"
	[ "$rc" = 0 ] || fail off-on-clear "set($rc|$err)"
	if want off-keeps; then
		bad=''
		echo "$N_NAME $N_KEY" >"$SUPP"
		: >/test/rec/order
		: >/test/rec/log
		run off </dev/null
		[ "$rc" = 0 ] && [ "$out" = 'radio: off' ] && [ -z "$err" ] || bad="$bad result($rc|$out|$err)"
		state_is off XX 'example-net' 'made-up passphrase 01' || bad="$bad file"
		unlinked && [ ! -e /test/state/wpad.up ] || bad="$bad service-on"
		[ ! -e "$SUPP" ] || bad="$bad working-file-left"
		c=$(at 'uci -q commit wireless') d=$(at 'wifi down radio0') s=$(at 'wpad stop')
		[ "$c" -gt 0 ] && [ "$d" -gt "$c" ] && [ "$s" -gt "$d" ] && called 'wpad disable' || bad="$bad order(commit $c, wifi down $d, stop $s)"
		[ "$(cat /test/rec/log)" = '-t nmb-wifi radio off' ] || bad="$bad log"
		verdict off-keeps
	fi
	if want on-again; then
		bad=''
		run off </dev/null
		: >/test/rec/order
		: >/test/rec/log
		run on </dev/null
		[ "$rc" = 0 ] && [ "$out" = 'radio: on' ] && [ -z "$err" ] || bad="$bad result($rc|$out|$err)"
		state_is on XX 'example-net' 'made-up passphrase 01' || bad="$bad file"
		linked && [ -e /test/state/wpad.up ] || bad="$bad service-off"
		c=$(at 'uci -q commit wireless') e=$(at 'wpad enable') s=$(at 'wpad start') u=$(at 'wifi up radio0')
		[ "$c" -gt 0 ] && [ "$e" -gt "$c" ] && [ "$s" -gt "$e" ] && [ "$u" -gt "$s" ] || bad="$bad order"
		[ "$(cat /test/rec/log)" = '-t nmb-wifi radio on' ] || bad="$bad log"
		verdict on-again
	fi
	if want clear-removes; then
		bad=''
		echo "$N_NAME $N_KEY" >"$SUPP"
		: >/test/rec/order
		: >/test/rec/log
		run clear </dev/null
		[ "$rc" = 0 ] && [ "$out" = 'credentials: absent' ] && [ -z "$err" ] || bad="$bad result($rc|$out|$err)"
		state_is off || bad="$bad file($("$UCI" -q show wireless | tr '\n' ' '))"
		! grep -qE 'ssid|key|country|example-net|made-up' "$W" || bad="$bad left-in-file"
		unlinked && [ ! -e /test/state/wpad.up ] && [ ! -e "$SUPP" ] || bad="$bad service-or-working-file"
		called 'wifi down radio0' || bad="$bad radio-not-switched-off"
		[ "$(cat /test/rec/log)" = '-t nmb-wifi credentials cleared' ] || bad="$bad log"
		mode_ok && ! waiting || bad="$bad mode-or-waiting"
		verdict clear-removes
	fi
	if want on-refused-without-credentials; then
		bad=''
		run clear </dev/null
		for c_missing in none ssid key country; do
			if [ "$c_missing" != none ]; then
				"$UCI" -q batch <<EOF
set wireless.radio0.country='XX'
set wireless.nmb_uplink.ssid='example-net'
set wireless.nmb_uplink.key='made-up passphrase 01'
commit wireless
EOF
				[ "$c_missing" = country ] && "$UCI" -q delete wireless.radio0.country || "$UCI" -q delete "wireless.nmb_uplink.$c_missing" || :
				"$UCI" -q commit wireless
			fi
			before=$(wsum)
			: >/test/rec/order
			run on </dev/null
			[ "$rc" = 1 ] && [ -z "$out" ] && [ "$(wsum)" = "$before" ] && unlinked || bad="$bad without-$c_missing($rc|$out)"
			case "$err" in 'nmb-wifi: refused: no credentials are stored'*) ;; *) bad="$bad message($err)" ;; esac
			! called 'wifi ' && ! called 'wpad ' && ! called 'uci -q batch' || bad="$bad calls-without-$c_missing"
		done
		verdict on-refused-without-credentials
	fi
}

# U-R24: status is fixed words and numbers, whatever iw says
c_status() {
	fresh
	bad=''
	echo 0 >/test/stub/iw.after
	run status </dev/null
	[ "$rc" = 0 ] && [ -z "$err" ] && [ "$out" = "credentials: absent${NL}radio: off${NL}service: off${NL}link: not-connected${NL}address: no" ] ||
		bad="$bad first-boot($rc|$out|$err)"
	creds "$N_NAME" "$N_KEY"
	echo 1 >/test/stub/iw.after
	run set --country XX <"$CRED"
	echo '{"up":true,"ipv4-address":[{"address":"192.0.2.10","mask":24}]}' >/test/stub/wwan.json
	before=$(wsum)
	rm -f "$LOCK"
	: >/test/rec/order
	run status </dev/null
	[ "$rc" = 0 ] && [ -z "$err" ] && [ "$out" = "credentials: present${NL}radio: on${NL}service: on${NL}link: connected${NL}signal_dbm: -47${NL}freq_mhz: 2437${NL}address: yes" ] ||
		bad="$bad connected($rc|$out|$err)"
	[ "$(wsum)" = "$before" ] && [ ! -e "$LOCK" ] && ! called 'uci -q batch' && ! called 'wifi ' && ! called 'wpad ' || bad="$bad status-writes"
	# only an IPv6 address, on the twin interface
	echo '{"up":false}' >/test/stub/wwan.json
	echo '{"up":true,"ipv6-address":[{"address":"2001:db8::10","mask":64}]}' >/test/stub/wwan6.json
	run status </dev/null
	case "$out" in *"${NL}address: yes") ;; *) bad="$bad ipv6-address($out)" ;; esac
	rm -f /test/stub/wwan6.json
	# associated, but the handshake is not done: not connected, and no address
	sed -i 's/authorized:\tyes/authorized:\tno/' /test/stub/iw.station
	run status </dev/null
	[ "$out" = "credentials: present${NL}radio: on${NL}service: on${NL}link: not-connected${NL}signal_dbm: -47${NL}freq_mhz: 2437${NL}address: no" ] ||
		bad="$bad not-authorized($out)"
	# text that is not a number is not passed on; nor is anything else iw prints
	sed -i 's/authorized:\tno/authorized:\tyes/' /test/stub/iw.station
	printf 'Connected to 00:00:5e:00:53:01 (on wlan0)\n\tSSID: \tfreq: 5\n\tfreq: 2437 %s\n\tsignal: -4x7 %s dBm\n\tsignal: 12345678\n\textra: %s\n' "$N_NAME" "$N_KEY" "$N_NAME" >/test/stub/iw.link
	run status </dev/null
	[ "$out" = "credentials: present${NL}radio: on${NL}service: on${NL}link: connected${NL}signal_dbm: -4${NL}freq_mhz: 2437${NL}address: no" ] ||
		bad="$bad odd-iw-text($out)"
	printf 'Connected to 00:00:5e:00:53:01 (on wlan0)\n\tSSID: %s\n\tfreq: 24372437\n\tsignal: --47 dBm\n' "$N_NAME" >/test/stub/iw.link
	run status </dev/null
	[ "$out" = "credentials: present${NL}radio: on${NL}service: on${NL}link: connected${NL}address: no" ] || bad="$bad no-number($out)"
	verdict status-fixed-words
}

# U-R22: the wait of set has an end, and its word says what the radio said
c_result() {
	if want set-connects-later; then
		fresh
		bad=''
		creds 'example-net' 'made-up passphrase 01'
		echo 4 >/test/stub/iw.after
		run set --country XX <"$CRED"
		[ "$rc" = 0 ] && [ "$out" = connected ] && [ -z "$err" ] || bad="$bad result($rc|$out|$err)"
		[ "$(grep -c '^sleep 1$' /test/rec/order)" = 3 ] || bad="$bad sleeps($(grep -c '^sleep' /test/rec/order))"
		verdict set-connects-later
	fi
	if want set-never-connects; then
		fresh
		bad=''
		creds 'example-net' 'made-up passphrase 01'
		echo 0 >/test/stub/iw.after
		run set --country XX <"$CRED"
		[ "$rc" = 0 ] && [ "$out" = not-connected ] && [ -z "$err" ] || bad="$bad result($rc|$out|$err)"
		[ "$(grep -c '^sleep 1$' /test/rec/order)" = 40 ] && [ "$(grep -c '^iw dev wlan0 link$' /test/rec/order)" = 41 ] ||
			bad="$bad polls($(grep -c '^sleep' /test/rec/order) sleeps, $(grep -c '^iw dev wlan0 link' /test/rec/order) reads)"
		state_is on XX 'example-net' 'made-up passphrase 01' && linked || bad="$bad credentials-not-kept"
		[ -z "$(forbidden)" ] || bad="$bad $(forbidden)"
		verdict set-never-connects
	fi
	if want set-wrong-passphrase; then
		fresh
		bad=''
		creds 'example-net' 'made-up passphrase 01'
		sed -i 's/authorized:\tyes/authorized:\tno/' /test/stub/iw.station
		echo 3 >/test/stub/sleep.max
		sed 's/^readonly WAIT_LIMIT=40$/readonly WAIT_LIMIT=3/' "$TOOL" >/test/state/tool.limit3
		rc=0
		/bin/sh /test/state/tool.limit3 set --country XX <"$CRED" >/test/rec/out 2>/test/rec/err || rc=$?
		[ "$rc" = 0 ] && [ "$(cat /test/rec/out)" = not-connected ] || bad="$bad result($rc|$(cat /test/rec/out)|$(cat /test/rec/err))"
		verdict set-wrong-passphrase
	fi
}

# rule 6: one run at a time
c_lock() {
	if want second-run-refused; then
		fresh
		bad=''
		creds 'example-net' 'made-up passphrase 01'
		echo 0 >/test/stub/iw.after
		: >/test/stub/sleep.hold
		(
			c_rc=0
			/bin/sh "$TOOL" set --country XX <"$CRED" >/test/state/first.out 2>&1 || c_rc=$?
			echo "$c_rc" >/test/state/first.rc
		) &
		n=0
		until grep -q '^sleep 1$' /test/rec/order 2>/dev/null || [ "$n" -ge 180 ]; do
			sleep 1
			n=$((n + 1))
		done
		before=$(wsum)
		creds 'QZQ-other-net' 'QZQ other made-up key'
		for c_step in 'set --country ZZ' on off clear; do
			# shellcheck disable=SC2086
			run $c_step <"$CRED"
			[ "$rc" = 1 ] && [ -z "$out" ] && [ "$err" = 'nmb-wifi: refused: another nmb-wifi is running' ] || bad="$bad $c_step($rc|$out|$err)"
		done
		[ "$(wsum)" = "$before" ] && linked || bad="$bad changed-by-the-second"
		# status needs no lock
		run status </dev/null
		[ "$rc" = 0 ] || bad="$bad status($rc)"
		echo 1 >/test/stub/iw.after
		rm -f /test/stub/sleep.hold
		wait
		[ "$(cat /test/state/first.rc)" = 0 ] && [ "$(cat /test/state/first.out)" = connected ] || bad="$bad first($(cat /test/state/first.rc)|$(cat /test/state/first.out))"
		state_is on XX 'example-net' 'made-up passphrase 01' || bad="$bad file"
		# and the lock is free again
		run off </dev/null
		[ "$rc" = 0 ] || bad="$bad lock-not-free($rc|$err)"
		verdict second-run-refused
	fi
	if want lock-file-not-followed; then
		fresh
		bad=''
		echo victim >/test/state/victim
		ln -s /test/state/victim "$LOCK"
		creds 'example-net' 'made-up passphrase 01'
		before=$(wsum)
		run set --country XX <"$CRED"
		[ "$rc" = 1 ] && [ "$err" = 'nmb-wifi: refused: the lock file is not a plain file' ] && [ "$(wsum)" = "$before" ] || bad="$bad link($rc|$err)"
		[ "$(cat /test/state/victim)" = victim ] && [ -L "$LOCK" ] || bad="$bad victim"
		verdict lock-file-not-followed
	fi
}

# a failure half-way leaves the configuration that was there: after every cut of the batch and
# every failed commit the file is the old one or the new one, whole, and nothing waits
c_half_way() {
	fresh
	creds 'second-net' 'second made-up key 02'
	run set --country ZZ <"$CRED"
	b=$(wcanon)
	fresh
	creds 'first-net' 'first made-up key 01'
	run set --country XX <"$CRED"
	a=$(wcanon)
	creds 'second-net' 'second made-up key 02'
	if want half-way-batch-cut; then
		bad=''
		lines=${CUTS:-0 1 2 3 4 5 6 7 8 9 10}
		olds=0
		for c_n in $lines; do
			echo "cut $c_n" >/test/stub/uci
			: >/test/rec/order
			run set --country ZZ <"$CRED"
			now=$(wcanon)
			case "$rc:$now" in
			"0:$b")
				"$UCI" -q batch <<EOF >/dev/null
set wireless.radio0.country='XX'
set wireless.nmb_uplink.ssid='first-net'
set wireless.nmb_uplink.key='first made-up key 01'
commit wireless
EOF
				[ "$(wcanon)" = "$a" ] || bad="$bad cannot-go-back"
				;;
			"1:$a")
				olds=$((olds + 1))
				[ "$err" = 'nmb-wifi: failed: nothing was changed' ] && [ -z "$out" ] || bad="$bad cut-$c_n-message($out|$err)"
				! called 'wifi ' && ! called 'wpad ' && ! called 'logger ' || bad="$bad cut-$c_n-calls"
				;;
			*) bad="$bad cut-$c_n(status $rc, the file is neither the old nor the new one)" ;;
			esac
			! waiting || bad="$bad cut-$c_n-left-waiting"
			mode_ok && linked || bad="$bad cut-$c_n-mode-or-service"
		done
		[ "$olds" -ge 1 ] || bad="$bad no-cut-was-refused"
		verdict half-way-batch-cut
	fi
	if want half-way-commit-fails; then
		bad=''
		for c_m in fail-commit silent-commit; do
			echo "$c_m" >/test/stub/uci
			: >/test/rec/order
			run set --country ZZ <"$CRED"
			[ "$rc" = 1 ] && [ "$err" = 'nmb-wifi: failed: nothing was changed' ] && [ "$(wcanon)" = "$a" ] || bad="$bad $c_m($rc|$err)"
			! waiting && ! grep -rqF second /tmp/.uci || bad="$bad $c_m-left-waiting"
			! called 'wifi ' && ! called 'wpad ' || bad="$bad $c_m-calls"
		done
		# off and clear over a failing commit leave the station as it was, too
		for c_step in off clear; do
			: >/test/rec/order
			run "$c_step" </dev/null
			[ "$rc" = 1 ] && [ "$(wcanon)" = "$a" ] && ! waiting && linked && ! called 'wifi ' || bad="$bad $c_step($rc)"
		done
		echo none >/test/stub/uci
		run set --country ZZ <"$CRED"
		[ "$rc" = 0 ] && [ "$(wcanon)" = "$b" ] || bad="$bad afterwards($rc)"
		verdict half-way-commit-fails
	fi
	if want waiting-changes-dropped; then
		# what a killed run (or anyone) left waiting is not committed by the next run
		bad=''
		echo none >/test/stub/uci
		"$UCI" -q batch <<EOF
set wireless.nmb_uplink.mode='ap'
set wireless.nmb_uplink.key='left waiting 03'
set wireless.stray=wifi-iface
set wireless.stray.mode='ap'
EOF
		run set --country ZZ <"$CRED"
		[ "$rc" = 0 ] && [ "$(wcanon)" = "$b" ] && ! waiting || bad="$bad result($rc|$err)"
		verdict waiting-changes-dropped
	fi
}

# never an access point: the station section is written whole, and the radio is not switched on
# beside another Wi-Fi interface section
c_station_only() {
	creds 'example-net' 'made-up passphrase 01'
	if want other-interface-refused; then
		fresh
		bad=''
		"$UCI" -q batch <<EOF
set wireless.guest=wifi-iface
set wireless.guest.device='radio0'
set wireless.guest.mode='ap'
set wireless.guest.ssid='open-example'
set wireless.guest.encryption='none'
set wireless.radio0.country='XX'
set wireless.nmb_uplink.ssid='example-net'
set wireless.nmb_uplink.key='made-up passphrase 01'
commit wireless
EOF
		before=$(wsum)
		for c_step in 'set --country XX' on; do
			# shellcheck disable=SC2086
			run $c_step <"$CRED"
			[ "$rc" = 1 ] && [ -z "$out" ] || bad="$bad $c_step($rc|$out)"
			case "$err" in 'nmb-wifi: refused: the file holds another Wi-Fi interface section'*) ;; *) bad="$bad message($err)" ;; esac
		done
		[ "$(wsum)" = "$before" ] && [ "$(get radio0.disabled)" = 1 ] && unlinked && ! called 'wifi up' && ! called 'wpad ' || bad="$bad radio-switched-on"
		verdict other-interface-refused
	fi
	if want station-written-whole; then
		fresh
		bad=''
		"$UCI" -q batch <<EOF
set wireless.nmb_uplink.mode='ap'
set wireless.nmb_uplink.network='lan'
set wireless.nmb_uplink.encryption='none'
delete wireless.nmb_uplink.ifname
commit wireless
EOF
		run set --country XX <"$CRED"
		[ "$rc" = 0 ] && state_is on XX 'example-net' 'made-up passphrase 01' || bad="$bad set($rc|$("$UCI" -q show wireless.nmb_uplink | tr '\n' ' '))"
		run off </dev/null
		"$UCI" -q batch <<EOF
set wireless.nmb_uplink.mode='ap'
set wireless.nmb_uplink.network='lan'
commit wireless
EOF
		run on </dev/null
		[ "$rc" = 0 ] && state_is on XX 'example-net' 'made-up passphrase 01' || bad="$bad on($rc)"
		verdict station-written-whole
	fi
	if want no-station-section; then
		fresh
		bad=''
		rm -f "$W"
		echo none >/test/stub/wifi.config
		event add
		ln -sf ../init.d/wpad /etc/rc.d/S19wpad
		: >/test/rec/order
		for c_step in 'set --country XX' on; do
			# shellcheck disable=SC2086
			run $c_step <"$CRED"
			[ "$rc" = 1 ] || bad="$bad $c_step($rc)"
		done
		! called 'wifi ' && ! called 'uci -q batch' || bad="$bad calls"
		run off </dev/null
		[ "$rc" = 0 ] && [ "$out" = 'radio: off' ] && unlinked && ! called 'wifi ' || bad="$bad off($rc|$out|$err)"
		verdict no-station-section
	fi
}

# what follows the commit can fail too: the words say that the credentials are stored
c_apply() {
	want apply-failure-said || return 0
	bad=''
	creds 'example-net' 'made-up passphrase 01'
	for c_m in wpad:fail-enable wpad:fail-start wifi:fail-up; do
		fresh
		echo "${c_m#*:}" >"/test/stub/${c_m%%:*}"
		run set --country XX <"$CRED"
		[ "$rc" = 1 ] && [ -z "$out" ] || bad="$bad $c_m($rc|$out)"
		case "$err" in 'nmb-wifi: failed: written, but '*"$NL"*) bad="$bad $c_m-lines" ;; 'nmb-wifi: failed: written, but '*) ;; *) bad="$bad $c_m-message($err)" ;; esac
		[ "$c_m" = wifi:fail-up ] || ! called 'wifi up' || bad="$bad $c_m-radio-switched-on-without-the-service"
		state_is on XX 'example-net' 'made-up passphrase 01' || bad="$bad $c_m-not-stored"
	done
	fresh
	run set --country XX <"$CRED"
	echo fail-down >/test/stub/wifi
	echo fail-stop >/test/stub/wpad
	echo "$N_NAME" >"$SUPP"
	run off </dev/null
	[ "$rc" = 1 ] && unlinked && [ ! -e "$SUPP" ] || bad="$bad off-goes-on-after-a-failure($rc)"
	case "$err" in 'nmb-wifi: failed: written, but: the radio could not be switched off; the supplicant service could not be stopped') ;; *) bad="$bad off-message($err)" ;; esac
	verdict apply-failure-said
}

# m1, U-R19: variables named like the script's own that come in exported (from the caller's
# environment) do not make the name or the passphrase reach a child
c_needle_exported() {
	want needle-exported || return 0
	fresh
	bad=''
	creds "$N_NAME" "$N_KEY"
	: >/test/in/stamp
	ne_names='ssid key extra raw rest q q_ssid q_key q_rest shown sh_line nb nl'
	# and one name the script does not use (F2): no variable of the caller reaches a child
	ne_env=' FOO=x-foo-ZQZ'
	for ne_n in $ne_names; do ne_env="$ne_env $ne_n=pre-set-ZQZ"; done
	for ne_step in 'set --country XX' status off on clear; do
		RUN_PRE="env$ne_env"
		# shellcheck disable=SC2086 # the step is the command line
		run $ne_step <"$CRED"
		RUN_PRE=''
		[ "$rc" = 0 ] || bad="$bad $ne_step($rc|$err)"
	done
	l=$(leaks "$N_NAME" "$N_KEY")
	[ -z "$l" ] || bad="$bad leaked:$l"
	! grep -q 'pre-set-ZQZ' /test/rec/env || bad="$bad caller-environment-passed-on"
	! grep -q -e '^export FOO=' -e 'x-foo-ZQZ' /test/rec/env || bad="$bad unrelated-caller-variable-passed-on"
	verdict needle-exported
}

# m3: an interruption before the commit changes nothing; one after it says what is stored
c_interrupt() {
	i_msg='nmb-wifi: interrupted: the new settings are stored but not all applied; the same command again, or a reboot, applies them'
	if want interrupted-before-commit; then
		bad=''
		for i_sig in TERM INT HUP; do
			fresh
			creds 'first-net' 'first made-up key 01'
			run set --country XX <"$CRED"
			a=$(wcanon)
			creds 'second-net' 'second made-up key 02'
			echo "signal-batch $i_sig" >/test/stub/uci
			: >/test/rec/order
			run set --country ZZ <"$CRED"
			echo none >/test/stub/uci
			[ "$rc" = 1 ] && [ -z "$out" ] && [ "$err" = 'nmb-wifi: interrupted: nothing was changed' ] || bad="$bad $i_sig($rc|$out|$err)"
			[ "$(wcanon)" = "$a" ] && ! waiting || bad="$bad $i_sig-changed"
			! called 'wifi ' && ! called 'wpad ' || bad="$bad $i_sig-applied"
		done
		verdict interrupted-before-commit
	fi
	if want interrupted-during-commit; then
		# the signal comes while uci commit runs: the commit is made, and the line says so
		bad=''
		for i_sig in TERM INT HUP; do
			fresh
			creds 'second-net' 'second made-up key 02'
			echo "signal-commit $i_sig" >/test/stub/uci
			run set --country ZZ <"$CRED"
			echo none >/test/stub/uci
			[ "$rc" = 1 ] && [ -z "$out" ] && [ "$err" = "$i_msg" ] || bad="$bad $i_sig($rc|$out|$err)"
			state_is on ZZ 'second-net' 'second made-up key 02' && ! waiting || bad="$bad $i_sig-not-stored"
		done
		verdict interrupted-during-commit
	fi
	if want interrupted-after-commit; then
		bad=''
		for i_sig in TERM INT HUP; do
			fresh
			creds 'second-net' 'second made-up key 02'
			echo "signal-up $i_sig" >/test/stub/wifi
			run set --country ZZ <"$CRED"
			[ "$rc" = 1 ] && [ -z "$out" ] && [ "$err" = "$i_msg" ] || bad="$bad set-$i_sig($rc|$out|$err)"
			state_is on ZZ 'second-net' 'second made-up key 02' && ! waiting || bad="$bad set-$i_sig-not-stored"
			echo "signal-down $i_sig" >/test/stub/wifi
			run off </dev/null
			[ "$rc" = 1 ] && [ -z "$out" ] && [ "$err" = "$i_msg" ] || bad="$bad off-$i_sig($rc|$out|$err)"
			state_is off ZZ 'second-net' 'second made-up key 02' && ! waiting || bad="$bad off-$i_sig-not-stored"
			echo ok >/test/stub/wifi
			run off </dev/null
			[ "$rc" = 0 ] && unlinked || bad="$bad off-again-$i_sig($rc|$err)"
		done
		verdict interrupted-after-commit
	fi
}

# m6: a station that names no radio by a plain name, or one that is not there, is switched off
# and cleared all the same, and the name it gives is not used
c_odd_device() {
	want off-clear-odd-device || return 0
	bad=''
	for od_dev in 'radio0;x' '../radio0' radio9 ''; do
		fresh
		creds 'example-net' 'made-up passphrase 01'
		run set --country XX <"$CRED"
		if [ -n "$od_dev" ]; then
			"$UCI" -q set "wireless.nmb_uplink.device=$od_dev"
		else
			"$UCI" -q delete wireless.nmb_uplink.device
		fi
		"$UCI" -q commit wireless
		: >/test/rec/order
		run off </dev/null
		[ "$rc" = 0 ] && [ "$out" = 'radio: off' ] && [ "$(get nmb_uplink.disabled)" = 1 ] && unlinked || bad="$bad off[$od_dev]($rc|$out|$err)"
		[ "$(get nmb_uplink.key)" = 'made-up passphrase 01' ] || bad="$bad off[$od_dev]-key-lost"
		! called 'wifi ' && ! grep -qF "$od_dev." /test/rec/order 2>/dev/null || [ -z "$od_dev" ] || bad="$bad off[$od_dev]-value-used"
		run clear </dev/null
		[ "$rc" = 0 ] && [ "$out" = 'credentials: absent' ] && [ -z "$(get nmb_uplink.ssid)$(get nmb_uplink.key)" ] || bad="$bad clear[$od_dev]($rc|$out|$err)"
		[ "$(get radio0.country)" = XX ] || bad="$bad clear[$od_dev]-radio-touched"
		! waiting || bad="$bad clear[$od_dev]-waiting"
	done
	verdict off-clear-odd-device
}

# m10: status reads what is in flash, not changes that wait in /tmp/.uci
c_status_committed() {
	want status-reads-flash || return 0
	fresh
	bad=''
	echo 1 >/test/stub/iw.after
	creds 'example-net' 'made-up passphrase 01'
	run set --country XX <"$CRED"
	"$UCI" -q batch <<EOF
set wireless.nmb_uplink.disabled='1'
delete wireless.nmb_uplink.key
EOF
	run status </dev/null
	case "$out" in "credentials: present${NL}radio: on${NL}"*) ;; *) bad="$bad on-with-waiting-off($out)" ;; esac
	waiting || bad="$bad waiting-changes-gone"
	"$UCI" -q revert wireless
	fresh
	"$UCI" -q batch <<EOF
set wireless.radio0.disabled='0'
set wireless.radio0.country='XX'
set wireless.nmb_uplink.disabled='0'
set wireless.nmb_uplink.ssid='example-net'
set wireless.nmb_uplink.key='made-up passphrase 01'
EOF
	run status </dev/null
	case "$out" in "credentials: absent${NL}radio: off${NL}"*) ;; *) bad="$bad off-with-waiting-on($out)" ;; esac
	"$UCI" -q revert wireless
	# F5: a section nmb_uplink that is no wifi-iface is no station, whatever it holds
	fresh
	run set --country XX <"$CRED"
	"$UCI" -q set wireless.nmb_uplink=wifi-device
	"$UCI" -q commit wireless
	run status </dev/null
	case "$out" in *"${NL}radio: off${NL}"*) ;; *) bad="$bad not-a-station-on($out)" ;; esac
	verdict status-reads-flash
}

# U-R18: the usage text, for the comparison with the command reference; the installed command
c_help() {
	want help || return 0
	fresh
	bad=''
	run --help <"$CRED"
	[ "$rc" = 0 ] && [ -z "$err" ] || bad="$bad result($rc|$err)"
	cp /test/rec/out /test/out/help.txt
	run -h <"$CRED"
	[ "$rc" = 0 ] && cmp -s /test/rec/out /test/out/help.txt || bad="$bad -h"
	run bogus </dev/null
	[ "$rc" = 2 ] && [ "$(sed 1d /test/rec/err)" = "$(cat /test/out/help.txt)" ] || bad="$bad usage-on-error"
	! called 'uci ' && ! called 'id ' || bad="$bad help-reads-the-configuration"
	if [ "$TOOL" = /test/wifi.orig ]; then
		rc=0
		/usr/sbin/nmb-wifi --help >/test/rec/out 2>&1 || rc=$?
		[ "$rc" = 0 ] && cmp -s /test/rec/out /test/out/help.txt && cmp -s /usr/sbin/nmb-wifi "$TOOL" || bad="$bad installed-command($rc)"
	fi
	verdict help
}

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
