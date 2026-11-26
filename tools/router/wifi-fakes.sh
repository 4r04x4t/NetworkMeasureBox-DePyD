# shellcheck shell=bash disable=SC2015 # "a && b || continue"
# The recorders and stubs of wifi-selftest.sh (brief RT-1043u 6.3), written into the copy of the
# 22.03.7 rootfs before wifi-cases.sh runs there. Sourced; wifi_fakes ROOT makes them.
#   recorder   every busybox applet of /bin, /sbin, /usr/bin and /usr/sbin (but the shell) and
#              jsonfilter: while /test/on is there, the call goes to /test/rec/order (one line:
#              name and arguments) and its environment to /test/rec/env; then the real program
#              runs. So every program nmb-wifi or the hook starts shows its argv and environment.
#              The cases themselves use the applets of /test/bin, which are not recorded.
#   uci        the image's uci (/sbin/uci.real) behind the recorder; a batch or commit line also
#              says whether /etc/config/wireless was root's 0600 file and /tmp/.uci root's 0700
#              folder at that moment. /test/stub/uci makes it go wrong: "cut N" (a batch gets its
#              first N lines only), "fail-commit" (status 1, nothing done), "silent-commit"
#              (status 0, nothing done), "signal-batch SIG", "signal-commit SIG" (the signal to
#              its caller during a batch or a commit, which is then done)
#   wifi       config: writes what the image's detect_mac80211 writes for one radio (the file made
#              with touch, the radio disabled, the stock access point); up, down: recorded, noise
#              on standard output; /test/stub/wifi "fail-up" or "fail-down" makes one fail,
#              "signal-up SIG" or "signal-down SIG" sends its caller SIG; /test/stub/wifi.config
#              "enabled": the radio is written switched on (an older detect), "none": no radio
#   wpad       /etc/init.d/wpad: enable and disable make and remove the links of the image's
#              rc.common (S19wpad, K21wpad); start, stop: /test/state/wpad.up; /test/stub/wpad
#              "fail-enable" (and so on) makes one fail
#   iw         "dev wlan0 link": "Not connected." until the call number of /test/stub/iw.after
#              (0: never), then /test/stub/iw.link; "dev wlan0 station dump": /test/stub/iw.station
#   ubus       "call network.interface.wwan status" and "...wwan6 status": /test/stub/wwan.json and
#              wwan6.json, status 4 without the file; every other call: nothing, status 0
#   logger     its arguments to /test/rec/log
#   sleep      recorded, does not sleep; holds the first caller while /test/stub/sleep.hold is there; kills the
#              program that called it at call number /test/stub/sleep.max plus one (a wait
#              without a limit ends there)
#   id         "id -u" prints /test/stub/id
#   forbidden  /etc/init.d/network, reload_config, reboot, halt, poweroff: recorded as FORBIDDEN,
#              never run
# Every stub also keeps what it could read from its standard input (/test/rec/stdin).
# sourced: the line repeats the strict mode the sourcing script has already set (tools/lib.sh rules)
set -euo pipefail

# wifi_fake ROOT PATH: the stub PATH from standard input, after the common head
wifi_fake() {
	rm -f -- "$1$2"
	{
		cat <<'EOF'
#!/bin/busybox sh
B=/bin/busybox
me=${0##*/}
rec() {
	[ -e /test/on ] || return 0
	echo "$me $*" >>/test/rec/order
	{ echo "== $me $*"; export -p; } >>/test/rec/env
}
# a stub reads nothing itself: what its caller left on standard input is kept
keep_stdin() { [ ! -e /test/on ] || $B cat >>/test/rec/stdin; }
EOF
		cat
	} >"$1$2"
	chmod 0755 -- "$1$2"
}

wifi_fakes() {
	local r=$1 d f
	for d in bin sbin usr/bin usr/sbin; do
		for f in "$r/$d"/*; do
			[ -L "$f" ] && [ "$(basename -- "$(readlink -- "$f")")" = busybox ] || continue
			case "${f##*/}" in sh | ash | busybox) continue ;; esac
			wifi_fake "$r" "/$d/${f##*/}" <<'EOF'
rec "$@"
exec $B "$me" "$@"
EOF
		done
	done
	mv -- "$r/usr/bin/jsonfilter" "$r/usr/bin/jsonfilter.real"
	wifi_fake "$r" /usr/bin/jsonfilter <<'EOF'
rec "$@"
exec /usr/bin/jsonfilter.real "$@"
EOF
	mv -- "$r/sbin/uci" "$r/sbin/uci.real"
	wifi_fake "$r" /sbin/uci <<'EOF'
if [ -e /test/on ]; then
	note=''
	case " $* " in
	*' batch '* | *' commit '*)
		w=open s=open
		[ -z "$($B find /etc/config/wireless -maxdepth 0 -type f -user 0 -perm 0600 2>/dev/null)" ] || w=0600
		[ -z "$($B find /tmp/.uci -maxdepth 0 -type d -user 0 -perm 0700 2>/dev/null)" ] || s=0700
		note=" [wireless $w, savedir $s]"
		;;
	esac
	echo "uci $*$note" >>/test/rec/order
	{ echo "== uci $*"; export -p; } >>/test/rec/env
	{ read -r mode arg </test/stub/uci; } 2>/dev/null || :
	case "$mode: $* " in
	cut:*' batch '*)
		$B head -n "$arg" | /sbin/uci.real "$@"
		exit 0
		;;
	fail-commit:*' commit '*) exit 1 ;;
	signal-batch:*' batch '* | signal-commit:*' commit '*)
		kill -"${arg:-TERM}" "$PPID"
		exec /sbin/uci.real "$@"
		;;
	silent-commit:*' commit '*) exit 0 ;;
	esac
fi
exec /sbin/uci.real "$@"
EOF
	wifi_fake "$r" /sbin/wifi <<'EOF'
rec "$@"
case "${1:-}" in
config)
	[ -e /etc/config/wireless ] || $B touch /etc/config/wireless
	{ read -r mode </test/stub/wifi.config; } 2>/dev/null || mode=stock
	if { [ "$mode" = stock ] || [ "$mode" = enabled ]; } && ! /sbin/uci.real -q get wireless.radio0 >/dev/null; then
		/sbin/uci.real -q batch <<UCI
set wireless.radio0=wifi-device
set wireless.radio0.type=mac80211
set wireless.radio0.path='platform/ahb/180c0000.wmac'
set wireless.radio0.channel=1
set wireless.radio0.band=2g
set wireless.radio0.htmode=HT20
set wireless.radio0.disabled=$([ "$mode" = enabled ] && echo 0 || echo 1)
set wireless.default_radio0=wifi-iface
set wireless.default_radio0.device=radio0
set wireless.default_radio0.network=lan
set wireless.default_radio0.mode=ap
set wireless.default_radio0.ssid=OpenWrt
set wireless.default_radio0.encryption=none
UCI
		/sbin/uci.real -q commit wireless
	fi
	exit 0
	;;
esac
keep_stdin
echo "'radio0' is disabled"
echo 'noise of the wifi stub' >&2
{ read -r mode sig </test/stub/wifi; } 2>/dev/null || mode=ok
[ "$mode" != "fail-${1:-}" ] || exit 1
[ "$mode" != "signal-${1:-}" ] || kill -"${sig:-TERM}" "$PPID"
exit 0
EOF
	rm -f -- "$r/etc/init.d/wpad"
	wifi_fake "$r" /etc/init.d/wpad <<'EOF'
rec "$@"
keep_stdin
{ read -r mode </test/stub/wpad; } 2>/dev/null || mode=ok
[ "$mode" != "fail-${1:-}" ] || exit 1
case "${1:-}" in
enable) $B ln -sf ../init.d/wpad /etc/rc.d/S19wpad && $B ln -sf ../init.d/wpad /etc/rc.d/K21wpad ;;
disable) $B rm -f /etc/rc.d/S19wpad /etc/rc.d/K21wpad ;;
start) : >/test/state/wpad.up ;;
stop) $B rm -f /test/state/wpad.up ;;
*) exit 1 ;;
esac
EOF
	wifi_fake "$r" /usr/sbin/iw <<'EOF'
rec "$@"
keep_stdin
case "$*" in
'dev wlan0 link')
	echo x >>/test/state/iw.links
	n=$($B grep -c '' /test/state/iw.links)
	{ read -r after </test/stub/iw.after; } 2>/dev/null || after=0
	if [ "$after" != 0 ] && [ "$n" -ge "$after" ]; then
		$B cat /test/stub/iw.link
	else
		echo 'Not connected.'
	fi
	;;
'dev wlan0 station dump') [ ! -e /test/stub/iw.station ] || $B cat /test/stub/iw.station ;;
*) exit 1 ;;
esac
EOF
	wifi_fake "$r" /bin/ubus <<'EOF'
rec "$@"
keep_stdin
case "$*" in
'call network.interface.wwan status') [ -e /test/stub/wwan.json ] && $B cat /test/stub/wwan.json || exit 4 ;;
'call network.interface.wwan6 status') [ -e /test/stub/wwan6.json ] && $B cat /test/stub/wwan6.json || exit 4 ;;
esac
exit 0
EOF
	wifi_fake "$r" /usr/bin/logger <<'EOF'
rec "$@"
keep_stdin
[ ! -e /test/on ] || echo "$*" >>/test/rec/log
EOF
	wifi_fake "$r" /bin/sleep <<'EOF'
[ -e /test/on ] || exec $B sleep "$@"
rec "$@"
echo x >>/test/state/sleeps
{ read -r max </test/stub/sleep.max; } 2>/dev/null || max=60
if [ "$($B grep -c '' /test/state/sleeps)" -gt "$max" ]; then
	echo 'the sleep stub ends a wait without a limit' >>/test/rec/order
	kill -KILL "$PPID"
	exit 1
fi
# only the first program that sleeps is held (another run that waits at the same time goes on)
while [ -e /test/stub/sleep.hold ]; do
	[ -s /test/state/sleep.holder ] || echo "$PPID" >/test/state/sleep.holder
	[ "$($B cat /test/state/sleep.holder)" = "$PPID" ] || break
	$B sleep 1
done
exit 0
EOF
	wifi_fake "$r" /usr/bin/id <<'EOF'
rec "$@"
if [ "$*" = -u ] && [ -e /test/stub/id ]; then
	$B cat /test/stub/id
	exit 0
fi
exec $B id "$@"
EOF
	for f in /etc/init.d/network /sbin/reload_config /sbin/reboot /sbin/halt /sbin/poweroff; do
		wifi_fake "$r" "$f" <<'EOF'
me="FORBIDDEN $me"
rec "$@"
keep_stdin
exit 0
EOF
	done
}
