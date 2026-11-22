# shellcheck shell=sh disable=SC3040,SC2015,SC2059,SC2217,SC2034 # busybox ash has pipefail; "check &&
# check || note"; the printf formats are the cases' own texts; the RUN_ settings are read by run
# The cases of nmb-wifi's command line (brief RT-1043u 6.3; refusals, xtrace, the user, what stays
# untouched, off, on and clear, status, the result of set, the lock), sourced by wifi-cases.sh
# before its cases run (its helpers and constants). Only functions are defined here.
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail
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
	printf 'Connected to '"$PEER_MAC"' (on wlan0)\n\tSSID: \tfreq: 5\n\tfreq: 2437 %s\n\tsignal: -4x7 %s dBm\n\tsignal: 12345678\n\textra: %s\n' "$N_NAME" "$N_KEY" "$N_NAME" >/test/stub/iw.link
	run status </dev/null
	[ "$out" = "credentials: present${NL}radio: on${NL}service: on${NL}link: connected${NL}signal_dbm: -4${NL}freq_mhz: 2437${NL}address: no" ] ||
		bad="$bad odd-iw-text($out)"
	printf 'Connected to '"$PEER_MAC"' (on wlan0)\n\tSSID: %s\n\tfreq: 24372437\n\tsignal: --47 dBm\n' "$N_NAME" >/test/stub/iw.link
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
