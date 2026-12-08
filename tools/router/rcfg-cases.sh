#!/bin/sh
# shellcheck disable=SC2015 # "a && pass || fail" lines
# rcfg-cases.sh (RTUI3): the cases of /usr/libexec/nmb-rcfg, run inside the 22.03.7 rootfs by
# rcfg-selftest.sh with the rootfs's uci and busybox. Requests go through the spool as nmbd
# writes them (handle ID); no reload or reboot is run (NMB_RCFG_TEST). Prints PASS/FAIL lines.
export NMB_RCFG_TEST=1 NMB_RCFG_SPOOL=/tmp/nmb-rcfg NMB_RCFG_UPTIME=/test/uptime NMB_RCFG_MEMINFO=/test/meminfo
export NMB_RCFG_LEASES=/test/leases NMB_RCFG_ROLLBACK=3 NMB_RCFG_SETTLE=1
H=/usr/libexec/nmb-rcfg
S=$NMB_RCFG_SPOOL
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }
mkdir -p "$S/req" "$S/out"
echo '100.50 90.00' >/test/uptime
printf 'MemTotal:  24900 kB\nMemAvailable:  5800 kB\n' >/test/meminfo
printf '1765000000 aa:bb:cc:dd:ee:ff 192.168.1.120 phone;rm 01:aa\n' >/test/leases
for c in wireless network dhcp firewall system; do [ -f "/etc/config/$c" ] || : >"/etc/config/$c"; done
uci -q get system.@system[0] >/dev/null || { uci add system system >/dev/null && uci commit system; }
uci set network.lan=interface && uci set network.lan.proto=dhcp && uci set network.wan=interface && uci set network.wan.proto=dhcp && uci commit network
uci -q get wireless.radio0 >/dev/null || { uci set wireless.radio0=wifi-device && uci set wireless.radio0.disabled=1 && uci commit wireless; }
uci -q get firewall.@zone[1] >/dev/null || {
	uci add firewall zone >/dev/null && uci set firewall.@zone[-1].name=lan
	uci add firewall zone >/dev/null && uci set firewall.@zone[-1].name=wan && uci commit firewall
}
n=0
# ask LINES: one request through the spool; the answer in /tmp/ans, its code in rc
ask() {
	n=$((n + 1))
	printf '%s\n' "$@" >"$S/req/r$n"
	$H handle "r$n"
	rc=$(cat "$S/out/r$n.st")
	cp "$S/out/r$n" /tmp/ans
}
has() { grep -qxF "$1" /tmp/ans; }
confirm() {
	echo '102.00 1.00' >/test/uptime
	ask a=confirm
	echo '100.50 90.00' >/test/uptime
}

ask a=show
[ "$rc" = rc=0 ] && has 'wifi_on=0' && has 'mem_MemAvailable_kb=5800' && has 'lease=1765000000 aa:bb:cc:dd:ee:ff 192.168.1.120 phonerm' &&
	pass show || fail show "$rc $(cat /tmp/ans)"
[ ! -e "$S/req/r$n" ] && pass request-removed || fail request-removed 'req file kept'

ask a=wifi on=1 'ssid=My Net' 'key=secret-pass-1' enc=psk2 channel=6 country=HU
[ "$rc" = rc=0 ] && has rollback_s=3 && [ "$(uci -q get wireless.nmb_ap.ssid)" = 'My Net' ] &&
	[ "$(uci -q get wireless.nmb_ap.key)" = secret-pass-1 ] && [ "$(uci -q get wireless.radio0.disabled)" = 0 ] &&
	[ "$(uci -q get wireless.radio0.country)" = HU ] && pass wifi || fail wifi "$rc $(cat /tmp/ans)"
ask a=show
! grep -q secret-pass-1 /tmp/ans && has wifi_key_set=1 && has 'wifi_ssid=My Net' && pass no-secret-in-show || fail no-secret-in-show "$(cat /tmp/ans)"
grep -rqs secret-pass-1 "$S/out" && fail no-secret-in-answers 'key in out/' || pass no-secret-in-answers
ask a=lan proto=static ip=192.168.50.1 mask=255.255.255.0 dhcp=0
[ "$rc" = rc=2 ] && pass busy-while-pending || fail busy-while-pending "$rc"
echo '100.50 90.00' >/test/uptime
ask a=confirm
[ "$rc" = rc=2 ] && grep -q '^wait_s=' /tmp/ans && pass confirm-too-early || fail confirm-too-early "$rc $(cat /tmp/ans)"
confirm
[ "$rc" = rc=0 ] && has confirmed=1 && pass confirm || fail confirm "$rc $(cat /tmp/ans)"

# rollback: not confirmed in NMB_RCFG_ROLLBACK s
ask a=wifi on=1 'ssid=Other' key= enc=psk2 channel=auto country=HU
[ "$rc" = rc=0 ] && [ "$(uci -q get wireless.nmb_ap.ssid)" = Other ] && [ "$(uci -q get wireless.nmb_ap.key)" = secret-pass-1 ] &&
	pass wifi-key-kept || fail wifi-key-kept "$rc"
echo '150.00 1.00' >/test/uptime
sleep 3
echo '100.50 90.00' >/test/uptime
[ "$(uci -q get wireless.nmb_ap.ssid)" = 'My Net' ] && [ "$(uci -q get wireless.radio0.channel)" = 6 ] && pass rollback || fail rollback "$(uci -q get wireless.nmb_ap.ssid)"

# refusals: every one leaves the files as they were
before=$(cat /etc/config/wireless /etc/config/network /etc/config/dhcp /etc/config/system | md5sum)
for req in 'a=wifi|on=1|ssid=|key=12345678|enc=psk2|channel=1|country=HU' \
	'a=wifi|on=1|ssid=x|key=short|enc=psk2|channel=1|country=HU' \
	'a=wifi|on=1|ssid=x|key=12345678|enc=wep|channel=1|country=HU' \
	'a=wifi|on=1|ssid=x|key=12345678|enc=psk2|channel=14|country=HU' \
	'a=wifi|on=1|ssid=x|key=12345678|enc=psk2|channel=1|country=hu' \
	'a=wifi|on=2' \
	'a=wan|nat=0|proto=static|ip=1.2.3.999|mask=255.255.255.0|gw=1.2.3.1' \
	'a=wan|nat=0|proto=static|ip=1.2.3.4|mask=255.0.255.0|gw=1.2.3.1' \
	'a=wan|nat=0|proto=static|ip=1.2.3.4|mask=255.255.255.0|gw=1.2.3.1|dns=8.8.8.8;touch /tmp/inj' \
	'a=wan|nat=0|proto=pppoe|user=a b|pass=x' \
	'a=wan|nat=0|proto=pppoe|user=$(touch /tmp/inj)|pass=x' \
	'a=wan|nat=0|proto=l2tp' \
	'a=lan|proto=dhcp|dhcp=1|start=100|limit=50' \
	'a=lan|proto=static|ip=192.168.1.1|mask=255.255.255.0|dhcp=1|start=200|limit=100' \
	'a=lan|proto=static|ip=127.0.0.1|mask=255.255.255.0|dhcp=0' \
	'a=system|hostname=-bad|zone=UTC' \
	'a=system|hostname=ok|zone=Mars/Base' \
	'a=system|hostname=a;b|zone=UTC' \
	'a=evil' 'a=show|x=1' 'no-equals'; do
	oIFS=$IFS
	IFS='|'
	# shellcheck disable=SC2086 # one request's lines, split on | on purpose
	ask $req
	IFS=$oIFS
	case "$rc" in rc=1 | rc=3) ;; *) fail "refused: $req" "$rc" ;; esac
done
[ "$(cat /etc/config/wireless /etc/config/network /etc/config/dhcp /etc/config/system | md5sum)" = "$before" ] &&
	pass refusals-change-nothing || fail refusals-change-nothing 'a config file changed'
[ ! -e /tmp/inj ] && pass no-injection || fail no-injection 'a value ran'

ask a=wan nat=1 proto=pppoe user=me@isp pass='p@ss word'
[ "$rc" = rc=0 ] && [ "$(uci -q get network.wan.password)" = 'p@ss word' ] && [ "$(uci -q get firewall.nmb_nat.dest)" = wan ] &&
	[ "$(uci -q get firewall.@zone[1].masq)" = 1 ] && pass wan-pppoe-nat || fail wan-pppoe-nat "$rc $(cat /tmp/ans)"
confirm
ask a=wan nat=1 proto=pppoe user=me@isp pass=
[ "$rc" = rc=0 ] && [ "$(uci -q get network.wan.password)" = 'p@ss word' ] && pass wan-pass-kept || fail wan-pass-kept "$rc"
confirm
ask a=show
! grep -q 'p@ss' /tmp/ans && has wan_user=me@isp && has wan_nat=1 && pass no-ppp-secret-in-show || fail no-ppp-secret-in-show "$(cat /tmp/ans)"
ask a=wan nat=0 proto=static ip=203.0.113.5 mask=255.255.255.0 gw=203.0.113.1 'dns=1.1.1.1 9.9.9.9'
[ "$rc" = rc=0 ] && [ -z "$(uci -q get network.wan.password)" ] && [ "$(uci -q get network.wan.dns)" = '1.1.1.1 9.9.9.9' ] &&
	[ "$(uci -q get firewall.@zone[1].masq)" = 0 ] && pass wan-static || fail wan-static "$rc $(uci -q show network.wan)"
confirm
ask a=lan proto=static ip=192.168.50.1 mask=255.255.255.0 dhcp=1 start=100 limit=50
[ "$rc" = rc=0 ] && [ "$(uci -q get network.lan.ipaddr)" = 192.168.50.1 ] && [ "$(uci -q get dhcp.lan.ignore)" = 0 ] &&
	[ "$(uci -q get dhcp.lan.limit)" = 50 ] && pass lan || fail lan "$rc $(cat /tmp/ans)"
confirm
ask a=guest on=1 ssid=Guests key=guest-pass-1
[ "$rc" = rc=0 ] && [ "$(uci -q get wireless.nmb_guest.isolate)" = 1 ] && [ "$(uci -q get network.nmbguest.ipaddr)" = 192.168.244.1 ] &&
	[ "$(uci -q get firewall.nmbguest.input)" = REJECT ] && [ "$(uci -q get firewall.nmbguest_wan.dest)" = wan ] &&
	[ "$(uci -q get firewall.@zone[1].masq)" = 1 ] && pass guest || fail guest "$rc $(cat /tmp/ans)"
confirm
ask a=system hostname=nmb-home zone=Europe/Budapest
[ "$rc" = rc=0 ] && [ "$(uci -q get system.@system[0].timezone)" = 'CET-1CEST,M3.5.0,M10.5.0/3' ] && pass system || fail system "$rc"
ask a=reboot
[ "$rc" = rc=0 ] && pass reboot-test-mode || fail reboot-test-mode "$rc"
