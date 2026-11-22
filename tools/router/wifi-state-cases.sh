# shellcheck shell=sh disable=SC3040,SC2015,SC2059,SC2217,SC2034 # busybox ash has pipefail; "check &&
# check || note"; the printf formats are the cases' own texts; the RUN_ settings are read by run
# The cases of nmb-wifi's state on flash (brief RT-1043u 6.3; a failure half-way, the station
# only, applying, the needle in the environment, interruptions, an odd radio, status of the
# committed state, the help text), sourced by wifi-cases.sh before its cases run (its helpers and
# constants). Only functions are defined here.
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail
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
