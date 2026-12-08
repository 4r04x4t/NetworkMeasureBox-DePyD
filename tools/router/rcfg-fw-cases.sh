#!/bin/sh
# shellcheck disable=SC2015,SC2016,SC2010 # "a && pass || fail"; literal fakes; no stat applet: ls -l
# rcfg-fw-cases.sh (package RTUI2): the firmware update and factory reset of the root helper
# /usr/libexec/nmb-rcfg (its part nmb-rcfg-fw), run inside the 22.03.7 rootfs by rcfg-selftest.sh
# (busybox ash under qemu-mips), with the rootfs's own usign, fwtool, jsonfilter and sha256sum.
# The helper runs its loop (serve) on the spool; requests go in as nmbd writes them. sysupgrade,
# firstboot, reboot and the init scripts are fakes that write what they were asked to
# /test/fw.log. Prints PASS/FAIL lines.

S=/test/fwspool
L=/test/fw.log
F=/test/fwfake
mkdir -p $F/initd $S/req $S/out $S/fw
# the package's user, as its postinst adds it (the FIFO is given to nmb)
grep -q '^nmb:' /etc/passwd || echo 'nmb:x:372:372:nmb:/var/run/nmb:/bin/false' >>/etc/passwd
grep -q '^nmb:' /etc/group || echo 'nmb:x:372:nmb' >>/etc/group
mkfifo $S/wake
export NMB_RCFG_TEST=1 NMB_RCFG_SPOOL=$S NMB_RCFG_MEMINFO=/test/fwmem NMB_RCFG_DROP=/test/drop NMB_RCFG_MOUNTS=/test/fwmounts
export NMB_RCFG_STICK=/test/stick NMB_RCFG_PUB=/test/key.pub NMB_RCFG_INITD=$F/initd NMB_RCFG_TICK=1
export NMB_RCFG_SYSUPGRADE=$F/sysupgrade NMB_RCFG_FIRSTBOOT=$F/firstboot NMB_RCFG_REBOOT=$F/reboot NMB_RCFG_READY_S=6
for s in nmb-geo nmbd; do
	printf '#!/bin/sh\n[ "$1" = running ] && exit 0\necho "%s $1" >>%s\n' "$s" "$L" >$F/initd/$s
done
printf '#!/bin/sh\necho "sysupgrade $*" >>%s\n[ "$1" != -T ] || [ ! -e /test/notest ]\n' "$L" >$F/sysupgrade
printf '#!/bin/sh\necho "firstboot $*" >>%s\n' "$L" >$F/firstboot
printf '#!/bin/sh\necho reboot >>%s\n' "$L" >$F/reboot
# df of the chroot cannot see the test's mount table: the stick's free room is a fixed figure
printf '#!/bin/sh\necho "Filesystem 1024-blocks Used Available Capacity Mounted"\necho "/dev/sda1 1000000 0 900000 0%% $2"\n' >$F/df
chmod 0755 $F/initd/* $F/sysupgrade $F/firstboot $F/reboot $F/df
export NMB_RCFG_DF=$F/df
: >/test/fwmounts
mem() { printf 'MemTotal: 24900 kB\nMemAvailable: %s kB\n' "$1" >/test/fwmem; }
mem 20000

pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }

# a key and a signed image with OpenWrt metadata
usign -G -s /test/key.sec -p /test/key.pub -c test >/dev/null 2>&1
head -c 70000 /dev/urandom >/test/fw.bin
printf '{"supported_devices":["tplink,tl-wr1043nd-v1"],"version":{"dist":"OpenWrt","version":"22.03.7","revision":"r20265-x"}}' >/test/meta.in
fwtool -I /test/meta.in /test/fw.bin
usign -S -m /test/fw.bin -s /test/key.sec -x /test/fw.sig
SIG=$(sed -n 2p /test/fw.sig)
SIZE=$(wc -c </test/fw.bin)

start() {
	/bin/sh /usr/libexec/nmb-rcfg serve 2>>/test/fw.err &
	HELPER=$!
	wait_ans state=idle
}
exec 5<>$S/wake

# ask ACTION [FIELD=VALUE...]: the request as nmbd writes it, the wake; rc is its status
n=0
ask() {
	n=$((n + 1))
	{ echo "a=$1"; shift; for f in "$@"; do echo "$f"; done; } >$S/req/r$n
	echo "r$n" >&5
	i=0
	while [ ! -f $S/out/r$n.st ] && [ $i -lt 20 ]; do sleep 1 && i=$((i + 1)); done
	rc=$(cat $S/out/r$n.st 2>/dev/null)
}
# wait_ans TEXT: at most 20 s for an update state that holds TEXT
wait_ans() {
	i=0
	while [ $i -lt 20 ]; do
		grep -q "^$1\$" $S/out/fw 2>/dev/null && return 0
		sleep 1
		i=$((i + 1))
	done
	return 1
}
st() { sed -n "s/^$1=//p" $S/out/fw; }
start

ask fw_prepare size=10 cmd=reboot && [ "$rc" = rc=3 ] && [ "$(st state)" = idle ] && pass fw-unknown-field || fail fw-unknown-field "$rc $(cat $S/out/fw)"
ask fw_reboot && [ "$rc" = rc=3 ] && pass fw-unknown-action || fail fw-unknown-action "$rc"
n=$((n + 1)) && ln -s /etc/shadow $S/req/r$n && echo "r$n" >&5 && sleep 2 && [ "$(cat $S/out/r$n.st)" = rc=3 ] && ! grep -q root $S/out/fw &&
	pass fw-link-refused || fail fw-link-refused "$(cat $S/out/fw)"
ask fw_prepare size=10 sig=short && [ "$(st code)" = no_signature ] && pass fw-no-signature || fail fw-no-signature "$(cat $S/out/fw)"
ask fw_prepare size=99999999 "sig=$SIG" && [ "$(st code)" = bad_size ] && pass fw-bad-size || fail fw-bad-size "$(cat $S/out/fw)"

: >$L
mem 1000
ask fw_prepare "size=$SIZE" "sig=$SIG" && [ "$(st code)" = memory_low ] && grep -q 'nmb-geo start' $L &&
	pass fw-memory-low-way-back || fail fw-memory-low-way-back "$(cat $S/out/fw $L)"
mem 20000

ask fw_prepare "size=$SIZE" "sig=$SIG" && [ "$(st state)" = ready ] && [ "$(st where)" = ram ] && [ "$(st id)" = "r$n" ] && [ -p $S/fw.pipe ] || fail fw-ready "$(cat $S/out/fw)"
cat /test/fw.bin >$S/fw.pipe
if wait_ans state=verified && [ "$(st sha256)" = "$(sha256sum /test/fw.bin | cut -c1-64)" ] && st version | grep -q 'OpenWrt 22.03.7 r20265-x'; then
	pass fw-verified
else
	fail fw-verified "$(cat $S/out/fw /test/fw.err)"
fi
ask show && [ "$rc" = rc=0 ] && [ "$(st state)" = verified ] && pass fw-settings-beside || fail fw-settings-beside "$rc $(cat $S/out/fw)"
: >$L
ask fw_flash && wait_ans state=flashing && grep -q 'nmbd stop' $L && grep -q "sysupgrade $S/fw/fw.bin" $L && pass fw-flash || fail fw-flash "$(cat $S/out/fw $L)"

# a fresh helper for the cases after a flash (the fake sysupgrade returned)
kill $HELPER 2>/dev/null
wait $HELPER 2>/dev/null
start

# a wrong key's signature
usign -G -s /test/k2.sec -p /test/k2.pub -c other >/dev/null 2>&1
usign -S -m /test/fw.bin -s /test/k2.sec -x /test/fw2.sig
ask fw_prepare "size=$SIZE" "sig=$(sed -n 2p /test/fw2.sig)" && cat /test/fw.bin >$S/fw.pipe
wait_ans code=bad_sig && [ ! -e $S/fw/fw.bin ] && pass fw-bad-signature || fail fw-bad-signature "$(cat $S/out/fw)"

# a short upload: the writer ends early
ask fw_prepare "size=$SIZE" "sig=$SIG" && head -c 100 /test/fw.bin >$S/fw.pipe
wait_ans code=short && pass fw-short-upload || fail fw-short-upload "$(cat $S/out/fw)"

# sysupgrade -T refuses the image
touch /test/notest
ask fw_prepare "size=$SIZE" "sig=$SIG" && cat /test/fw.bin >$S/fw.pipe
wait_ans code=test_failed && pass fw-test-failed || fail fw-test-failed "$(cat $S/out/fw)"
rm -f /test/notest

# no upload in READY_S: the way back
: >$L
ask fw_prepare "size=$SIZE" "sig=$SIG" && wait_ans code=timeout && grep -q 'nmb-geo start' $L && pass fw-ready-timeout || fail fw-ready-timeout "$(cat $S/out/fw $L)"

# cancel while ready
ask fw_prepare "size=$SIZE" "sig=$SIG" && ask fw_cancel && [ "$(st state)" = idle ] && [ ! -p $S/fw.pipe ] && pass fw-cancel || fail fw-cancel "$(cat $S/out/fw)"

# the RAM data store's tmpfs at the stick's path is no stick (the RAM-only image)
mkdir -p /test/stick && echo "nmb-ram /test/stick tmpfs rw 0 0" >/test/fwmounts
ask fw_prepare "size=$SIZE" "sig=$SIG" && [ "$(st where)" = ram ] && ask fw_cancel && pass fw-ramdata-no-stick || fail fw-ramdata-no-stick "$(cat $S/out/fw)"

# the data stick: the image goes there, not to RAM
echo "/dev/sda1 /test/stick vfat rw 0 0" >/test/fwmounts
ask fw_prepare "size=$SIZE" "sig=$SIG" && [ "$(st where)" = stick ] && cat /test/fw.bin >$S/fw.pipe
wait_ans state=verified && [ -f /test/stick/.nmb-fw/fw.bin ] && pass fw-stick || fail fw-stick "$(cat $S/out/fw)"
ask fw_cancel && [ ! -e /test/stick/.nmb-fw/fw.bin ] && pass fw-stick-cancel || fail fw-stick-cancel "$(cat $S/out/fw)"
: >/test/fwmounts

# a flash outside verified, a factory reset
ask fw_flash && [ "$rc" = rc=2 ] && [ "$(st code)" = refused ] && pass fw-flash-refused || fail fw-flash-refused "$rc $(cat $S/out/fw)"
: >$L
ask factory && wait_ans state=resetting && grep -q 'firstboot -y' $L && grep -q reboot $L && pass fw-factory || fail fw-factory "$(cat $S/out/fw $L)"
ls -l $S/out/fw | grep -q '^-rw-r-----' && pass fw-state-mode || fail fw-state-mode "$(ls -l $S/out/fw)"
kill $HELPER 2>/dev/null
