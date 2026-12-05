#!/bin/sh
# The cases of brief RT-1043b5 that run inside a copy of the 22.03.7 rootfs (chroot in a user
# namespace, the image's busybox, uci and utpl through binfmt qemu-mips), run by nmbd-fw-selftest.sh.
# The package's /etc/uci-defaults/95-nmbd-fw4 is run the way /etc/init.d/boot runs it (sourced in a
# subshell inside /etc/uci-defaults, removed when it ends with 0, then "uci commit"), and its prerm
# the way opkg runs it on a live system. fw4 is a recording stub on PATH (/test/bin/fw4); the print
# is the image's own utpl -S /usr/share/firewall4/main.uc with ACTION=print and no ubus.
# Fixtures (made by the PC side): /test/firewall.stock (the rootfs's file with the devices netifd
# would name: br-lan in zone lan, eth0.2 in zone wan), /test/firewall.image (the first-boot result
# of the image, uplink-first-boot.want), /test/guard.batch (RT-1043u3's include section).
# Prints PASS or FAIL per case; the prints go to /test/out/<name>.nft; exit 1 when one failed.
# shellcheck shell=sh disable=SC3040,SC2015,SC1090,SC1091,SC2016 # busybox ash has pipefail; "check &&
# pass || fail": pass is an echo; the sourced files are the ones under test; printf and sed texts are literal
set -euo pipefail

readonly SCRIPT=/test/95-nmbd-fw4
readonly DEFAULTS=/etc/uci-defaults
readonly STATE=/var/run/fw4.state
readonly REC=/test/fw4.rec
readonly OUT=/test/out
failed=0
PATH="/test/bin:$PATH"
export PATH

pass() { echo "PASS $1"; }
fail() {
	echo "FAIL $1: $2"
	failed=1
}

want_section() {
	printf '%s\n' "firewall.nmbd_ports=include" "firewall.nmbd_ports.type='nftables'" \
		"firewall.nmbd_ports.position='chain-prepend'" "firewall.nmbd_ports.chain='input'" \
		"firewall.nmbd_ports.path='/etc/nmbd/fw4-ports.nft'"
}
# others: uci show firewall without the package's section
others() { uci -q show firewall | grep -v '^firewall\.nmbd_ports[.=]' || true; }
# fixture NAME: a fresh /etc/config/firewall, nothing staged, fw4 not loaded, nothing recorded
fixture() {
	rm -rf /tmp/.uci "$STATE"
	mkdir -p /tmp/.uci
	cp "/test/firewall.$1" /etc/config/firewall
	: >"$REC"
}
# boot_run: the script as uci_apply_defaults runs it; sets b_rc and b_left (1: the file was kept)
boot_run() {
	cp "$SCRIPT" "$DEFAULTS/95-nmbd-fw4"
	b_rc=0
	(cd "$DEFAULTS" && . ./95-nmbd-fw4) || b_rc=$?
	b_left=1
	[ "$b_rc" -ne 0 ] || { rm -f "$DEFAULTS/95-nmbd-fw4"; b_left=0; }
	uci commit
}
guard() { uci -q batch </test/guard.batch && uci -q commit firewall; }
render() {
	r_rc=0
	ACTION=print utpl -S /usr/share/firewall4/main.uc >"$OUT/$1.nft" 2>"$OUT/$1.err" || r_rc=$?
	[ "$r_rc" -eq 0 ] && ! grep -q '^\[!\]' "$OUT/$1.err" && grep -q '^table inet fw4 {$' "$OUT/$1.nft" ||
		fail "render-$1" "exit $r_rc: $(grep '^\[!\]' "$OUT/$1.err" | tr '\n' ' ')"
}

echo 'Linux version 5.10.221 (builder@buildhost) (mips-openwrt-linux-musl-gcc (OpenWrt GCC 11.2.0) 11.2.0) #0 Mon Jul 15 22:16:20 2024' >/proc/version
mkdir -p "$OUT" /var/run "$DEFAULTS"

# B5-R2: the section exactly, every other line as before; B5-R5: no reload while fw4 is not loaded
for fx in stock image; do
	fixture "$fx"
	before=$(others)
	render "$fx-none"
	boot_run
	[ "$b_rc" -eq 0 ] && [ "$b_left" -eq 0 ] && [ "$(uci -q show firewall.nmbd_ports)" = "$(want_section)" ] &&
		pass "install-section-$fx" || fail "install-section-$fx" "rc $b_rc, kept $b_left: $(uci -q show firewall.nmbd_ports | tr '\n' ' ')"
	[ "$(others)" = "$before" ] && pass "others-untouched-$fx" || fail "others-untouched-$fx" 'another section changed'
	[ ! -s "$REC" ] && pass "no-reload-at-boot-$fx" || fail "no-reload-at-boot-$fx" "$(cat "$REC")"
	render "$fx-nmbd"
done

# B5-R3: a second run (fw4 loaded) writes nothing, commits nothing, reloads nothing
fixture stock
boot_run
: >"$STATE"
ino=$(ls -i /etc/config/firewall)
sum=$(md5sum </etc/config/firewall)
boot_run
[ "$b_rc" -eq 0 ] && [ "$(ls -i /etc/config/firewall)" = "$ino" ] && [ "$(md5sum </etc/config/firewall)" = "$sum" ] && [ ! -s "$REC" ] &&
	pass idempotent || fail idempotent "rc $b_rc, inode $ino -> $(ls -i /etc/config/firewall), reload: $(cat "$REC")"

# B5-R4: a section another hand changed (other chain, switched off, one option gone) is made whole
for how in "set firewall.nmbd_ports.chain='input_wan'" "set firewall.nmbd_ports.enabled='0'" \
	'delete firewall.nmbd_ports.path' "set firewall.nmbd_ports.position='table-append'"; do
	fixture stock
	boot_run
	printf '%s\n' "$how" | uci -q batch && uci -q commit firewall
	boot_run
	[ "$b_rc" -eq 0 ] && [ "$(uci -q show firewall.nmbd_ports)" = "$(want_section)" ] && pass "repair ($how)" ||
		fail repair "$how: $(uci -q show firewall.nmbd_ports | tr '\n' ' ')"
done

# B5-R5: on a live install with fw4 loaded, one quiet reload after the commit
fixture stock
: >"$STATE"
boot_run
[ "$(cat "$REC")" = '-q reload' ] && pass reload-when-loaded || fail reload-when-loaded "recorded: $(cat "$REC")"

# B5-R9: the guard's include before and after the package's, on both fixtures
for fx in image stock; do
	fixture "$fx"
	guard
	boot_run
	render "$fx-guard-first"
	fixture "$fx"
	boot_run
	guard
	render "$fx-guard-last"
done

# RTIMG: the image with the WAN admin rule of /etc/hotplug.d/iface/60-nmb-wan-admin (lease 192.168/16)
fixture image
boot_run
uci -q batch <<'NMB' && uci -q commit firewall
set firewall.nmb_wan_admin=rule
set firewall.nmb_wan_admin.name='NMB-wan-admin'
set firewall.nmb_wan_admin.src='wan'
set firewall.nmb_wan_admin.family='ipv4'
set firewall.nmb_wan_admin.proto='tcp'
set firewall.nmb_wan_admin.dest_port='22 8080'
set firewall.nmb_wan_admin.src_ip='192.168.0.0/16'
set firewall.nmb_wan_admin.target='ACCEPT'
set firewall.nmb_wan_admin.enabled='1'
NMB
render image-wanadmin

# B5-R10: prerm on a live system removes only the section and reloads; an upgrade keeps it
fixture image
before=$(others)
boot_run
: >"$STATE"
: >"$REC"
PKG_UPGRADE=1 sh /test/prerm remove >/dev/null 2>&1 || true
[ "$(uci -q show firewall.nmbd_ports)" = "$(want_section)" ] && [ ! -s "$REC" ] && pass prerm-upgrade ||
	fail prerm-upgrade "section: $(uci -q show firewall.nmbd_ports | tr '\n' ' '); reload: $(cat "$REC")"
p_rc=0
sh /test/prerm remove >/dev/null 2>&1 || p_rc=$?
[ "$p_rc" -eq 0 ] && [ -z "$(uci -q show firewall.nmbd_ports)" ] && [ "$(others)" = "$before" ] && [ "$(cat "$REC")" = '-q reload' ] &&
	pass prerm-live || fail prerm-live "rc $p_rc, section: $(uci -q show firewall.nmbd_ports | tr '\n' ' '); reload: $(cat "$REC")"
: >"$REC"
sh /test/prerm remove >/dev/null 2>&1 || p_rc=$?
[ "$p_rc" -eq 0 ] && [ ! -s "$REC" ] && pass prerm-again || fail prerm-again "rc $p_rc, reload: $(cat "$REC")"

# B5-R10 (round 2, F2): with IPKG_INSTROOT set prerm calls no uci at all; a recording uci first on
# PATH answers every call (get prints a value), and the offline root's functions.sh is a stub.
# The plant (prerm with its IPKG_INSTROOT guard removed) must be seen calling it.
mkdir -p /test/instroot/lib /test/ubin
printf 'default_prerm() { :; }\n' >/test/instroot/lib/functions.sh
printf '#!/bin/sh\necho "uci $*" >>/test/uci.rec\n[ "$2" != get ] || echo include\n' >/test/ubin/uci
chmod 0755 /test/ubin/uci
sed 's/^if \[ -z "\${IPKG_INSTROOT}" \] && /if /' /test/prerm >/test/prerm.noguard
for v in prerm prerm.noguard; do
	: >/test/uci.rec
	p_rc=0
	PATH="/test/ubin:$PATH" IPKG_INSTROOT=/test/instroot sh "/test/$v" remove >/dev/null 2>&1 || p_rc=$?
	if [ "$v" = prerm ]; then
		[ "$p_rc" -eq 0 ] && [ ! -s /test/uci.rec ] && pass prerm-instroot-no-uci ||
			fail prerm-instroot-no-uci "rc $p_rc, uci calls: $(tr '\n' ';' </test/uci.rec)"
	elif cmp -s /test/prerm /test/prerm.noguard; then
		fail prerm-instroot-plant 'the plant changed nothing'
	else
		[ -s /test/uci.rec ] && pass prerm-instroot-plant-seen || fail prerm-instroot-plant-seen 'without the guard no uci call was recorded'
	fi
done

exit "$failed"
