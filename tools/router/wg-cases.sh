#!/bin/sh
# shellcheck disable=SC2015 # "a && pass || fail" lines
# wg-cases.sh (RTHTTPS-2): the cases of /usr/sbin/nmb-wg, run inside the 22.03.7 rootfs by
# wg-selftest.sh with the rootfs's uci and a fake wg. Prints PASS/FAIL lines.
export NMB_WG_TEST=1 NMB_WG_BIN=/test/wg NMB_WG_STATE=/tmp/nmb/wg.state
mkdir -p /tmp/nmb
[ -f /etc/config/network ] || : >/etc/config/network
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }
W=/usr/sbin/nmb-wg
# render NAME: what the image's fw4 prints now (no ubus: every zone names its device), to /test/out
render() {
	echo 'Linux version 5.10.221 (builder@buildhost) (mips-openwrt-linux-musl-gcc (OpenWrt GCC 11.2.0) 11.2.0) #0 Mon Jul 15 22:16:20 2024' >/proc/version
	mkdir -p /test/out
	if ACTION=print utpl -S /usr/share/firewall4/main.uc >"/test/out/$1.nft" 2>"/test/out/$1.err" &&
		grep -q '^table inet fw4 {$' "/test/out/$1.nft" && ! grep -q '^\[!\]' "/test/out/$1.err"; then
		pass "render-$1"
	else
		fail "render-$1" "$(tr '\n' ' ' <"/test/out/$1.err")"
	fi
}
: >/etc/config/firewall
uci batch </test/fw.batch >/dev/null && uci commit firewall
render fw-before

printf 'enabled=1\nport=51820\nsubnet=10.8.0.1/24\nsubnet_ipv6=fd42:42:42::1/64\ndns=1.1.1.1\npublic_endpoint=vpn.example.org\n' >/etc/nmb/wireguard
$W apply >/tmp/out 2>&1 && pass apply || fail apply "$(cat /tmp/out)"
# netifd would tell fw4 the device of network nmbwg over ubus; without ubus the zone names it
uci set firewall.nmbwg.device=nmbwg0 && uci commit firewall
render fw-wg
# the plant: the same zone with input REJECT (fw-netns must see nmbwg0 closed, or it proves nothing)
uci set firewall.nmbwg.input=REJECT && render fw-wg-plant && uci set firewall.nmbwg.input=ACCEPT
uci delete firewall.nmbwg.device && uci commit firewall
[ "$(uci -q get network.nmbwg.device)" = nmbwg0 ] && [ "$(uci -q get network.nmbwg.ipaddr)" = 10.8.0.1/24 ] &&
	[ "$(uci -q get network.nmbwg.ip6addr)" = fd42:42:42::1/64 ] && pass uci-network || fail uci-network "$(uci -q show network.nmbwg)"
[ "$(uci -q get firewall.nmbwg.forward)" = REJECT ] && [ "$(uci -q get firewall.nmbwg_in.dest_port)" = 51820 ] &&
	[ "$(uci -q get firewall.nmbwg_in.src)" = wan ] && pass uci-firewall || fail uci-firewall "$(uci -q show firewall.nmbwg_in)"
! grep -rq 'K0000' /etc/config && pass no-key-in-config || fail no-key-in-config 'private key in /etc/config'
[ "$(ls -ld /etc/nmb/wg | cut -c1-10)" = drwx------ ] && [ "$(ls -l /etc/nmb/wg/server.key | cut -c1-10)" = -rw------- ] &&
	pass key-root-only || fail key-root-only "$(ls -la /etc/nmb/wg)"
k1=$(cat /etc/nmb/wg/server.key)
$W apply >/dev/null 2>&1
[ "$(cat /etc/nmb/wg/server.key)" = "$k1" ] && pass key-kept || fail key-kept 'server key changed'

$W peer-add phone >/tmp/peer 2>&1
grep -q '^PrivateKey = K' /tmp/peer && grep -q '^Address = 10.8.0.2/32' /tmp/peer && grep -q '^Endpoint = vpn.example.org:51820' /tmp/peer &&
	pass peer-config || fail peer-config "$(cat /tmp/peer)"
priv=$(sed -n 's/^PrivateKey = //p' /tmp/peer)
! grep -rqsF "$priv" /etc /tmp/nmb && pass peer-key-not-kept || fail peer-key-not-kept 'client private key kept'
$W peer-add phone >/dev/null 2>&1 && fail peer-dup 'accepted' || pass peer-dup
$W peer-add 'a;b' >/dev/null 2>&1 && fail peer-name 'accepted' || pass peer-name
$W peer-add laptop | grep -q '^Address = 10.8.0.3/32' && pass peer-next-ip || fail peer-next-ip 'address'
$W peer-del phone >/dev/null && ! grep -q 'phone' /etc/nmb/wg/peers.conf && grep -q '# peer laptop' /etc/nmb/wg/peers.conf &&
	pass peer-del || fail peer-del "$(cat /etc/nmb/wg/peers.conf)"
$W status | grep -qx 'state=broken port=51820 peers=1 recent=0' && grep -q 'state=broken' /tmp/nmb/wg.state &&
	pass status || fail status "$($W status)"

for bad in 'port=0' 'port=70000' 'subnet=8.8.8.1/24' 'subnet=10.8.0.1/8' 'subnet_ipv6=2001:db8::1/64' 'dns=1.1.1.1;x' 'public_endpoint=a b' 'evil=1'; do
	printf 'enabled=1\n%s\n' "$bad" >/etc/nmb/wireguard
	$W apply >/dev/null 2>&1 && fail settings-refused "$bad"
done
pass settings-refused
printf 'enabled=0\n' >/etc/nmb/wireguard
$W apply >/dev/null 2>&1 && [ -z "$(uci -q get network.nmbwg)" ] && [ -z "$(uci -q get firewall.nmbwg_in)" ] &&
	pass off-removes || fail off-removes "$(uci -q show network.nmbwg)"
