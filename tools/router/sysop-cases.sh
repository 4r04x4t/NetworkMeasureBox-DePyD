#!/bin/sh
# shellcheck disable=SC2015,SC2016,SC1091,SC2010 # "a && pass || fail"; literal fakes; the chroot's init script; no stat applet: ls -l
# sysop-cases.sh (package RTUI2): the cases of /usr/libexec/nmb-sysop and its init script's
# dir_ready, run inside the 22.03.7 rootfs by fetch-selftest.sh (busybox ash under qemu-mips),
# with the rootfs's own usign, fwtool, jsonfilter and sha256sum. sysupgrade, firstboot, reboot
# and the init scripts are fakes that write what they were asked to /test/sysop.log.
# Prints PASS/FAIL lines.

D=/test/sysop
L=/test/sysop.log
F=/test/sysfake
mkdir -p $F/initd
export NMB_SYSOP_DIR=$D NMB_SYSOP_MEMINFO=/test/sysmem NMB_SYSOP_DROP=/test/drop NMB_SYSOP_MOUNTS=/test/sysmounts
export NMB_SYSOP_STICK=/test/stick NMB_SYSOP_PUB=/test/key.pub NMB_SYSOP_INITD=$F/initd NMB_SYSOP_TICK=1
export NMB_SYSOP_SYSUPGRADE=$F/sysupgrade NMB_SYSOP_FIRSTBOOT=$F/firstboot NMB_SYSOP_REBOOT=$F/reboot NMB_SYSOP_READY_S=6
for s in nmb-fetch nmb-geo nmbd; do
	printf '#!/bin/sh\n[ "$1" = running ] && exit 0\necho "%s $1" >>%s\n' "$s" "$L" >$F/initd/$s
done
printf '#!/bin/sh\necho "sysupgrade $*" >>%s\n[ "$1" != -T ] || [ ! -e /test/notest ]\n' "$L" >$F/sysupgrade
printf '#!/bin/sh\necho "firstboot $*" >>%s\n' "$L" >$F/firstboot
printf '#!/bin/sh\necho reboot >>%s\n' "$L" >$F/reboot
# df of the chroot cannot see the test's mount table: the stick's free room is a fixed figure
printf '#!/bin/sh\necho "Filesystem 1024-blocks Used Available Capacity Mounted"\necho "/dev/sda1 1000000 0 900000 0%% $2"\n' >$F/df
chmod 0755 $F/initd/* $F/sysupgrade $F/firstboot $F/reboot $F/df
export NMB_SYSOP_DF=$F/df
: >/test/sysmounts
mem() { printf 'MemTotal: 24900 kB\nMemAvailable: %s kB\n' "$1" >/test/sysmem; }
mem 20000

pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }

# the init script's folder, as the router makes it
mkdir -p $D/old && ln -s /etc $D/old/link
if (. /etc/init.d/nmb-sysop && dir_ready) 2>/test/sysinit.err && [ -p $D/wake ] && [ ! -e $D/old ] &&
	ls -ld $D | grep -q '^drwxr-xr-x .* root ' && ls -ld $D/in | grep -q '^drwx------ .* nmb ' && ls -l $D/wake | grep -q '^prw--w---- .* root *nmb '; then
	pass sysop-dir-ready
else
	fail sysop-dir-ready "$(cat /test/sysinit.err; ls -la $D)"
fi

# a key and a signed image with OpenWrt metadata
usign -G -s /test/key.sec -p /test/key.pub -c test >/dev/null 2>&1
head -c 70000 /dev/urandom >/test/fw.bin
printf '{"supported_devices":["tplink,tl-wr1043nd-v1"],"version":{"dist":"OpenWrt","version":"22.03.7","revision":"r20265-x"}}' >/test/meta.in
fwtool -I /test/meta.in /test/fw.bin
usign -S -m /test/fw.bin -s /test/key.sec -x /test/fw.sig
SIG=$(sed -n 2p /test/fw.sig)
SIZE=$(wc -c </test/fw.bin)

/bin/sh /usr/libexec/nmb-sysop serve 2>/test/sysop.err &
HELPER=$!
exec 5<>$D/wake

# ask ID VERB [FIELD=VALUE...]: the request as nmbd writes it, the wake, the answer of this id
n=0
ask() {
	n=$((n + 1))
	rid="r$n" verb=$1
	shift
	{ printf 'id=%s\nverb=%s\n' "$rid" "$verb"; for f in "$@"; do echo "$f"; done; } >$D/in/ask.tmp && mv $D/in/ask.tmp $D/in/ask
	echo go >&5
	wait_ans "id=$rid"
}
# wait_ans TEXT: at most 20 s for an answer that holds TEXT
wait_ans() {
	i=0
	while [ $i -lt 20 ]; do
		grep -q "^$1\$" $D/ans 2>/dev/null && return 0
		sleep 1
		i=$((i + 1))
	done
	return 1
}
st() { sed -n "s/^$1=//p" $D/ans; }

ask prepare size=10 cmd=reboot && [ "$(st code)" = refused ] && [ "$(st state)" = idle ] && pass sysop-unknown-field || fail sysop-unknown-field "$(cat $D/ans)"
ask reboot && [ "$(st code)" = refused ] && pass sysop-unknown-verb || fail sysop-unknown-verb "$(cat $D/ans)"
ask prepare "sig=$SIG" "size=$SIZE" && [ "$(st code)" = refused ] && pass sysop-field-order || fail sysop-field-order "$(cat $D/ans)"
ln -s /etc/shadow $D/in/ask && echo go >&5 && sleep 2 && [ "$(st code)" = refused ] && ! grep -q root $D/ans && pass sysop-link-refused || fail sysop-link-refused "$(cat $D/ans)"
ask prepare size=10 sig=short && [ "$(st code)" = no_signature ] && pass sysop-no-signature || fail sysop-no-signature "$(cat $D/ans)"
ask prepare size=99999999 "sig=$SIG" && [ "$(st code)" = bad_size ] && pass sysop-bad-size || fail sysop-bad-size "$(cat $D/ans)"

: >$L
mem 1000
ask prepare "size=$SIZE" "sig=$SIG" && [ "$(st code)" = memory_low ] && grep -q 'nmb-fetch start' $L && grep -q 'nmb-geo start' $L &&
	pass sysop-memory-low-way-back || fail sysop-memory-low-way-back "$(cat $D/ans $L)"
mem 20000

# upload ID FILE: the bytes of FILE into the FIFO, as nmbd does
ask prepare "size=$SIZE" "sig=$SIG" && [ "$(st state)" = ready ] && [ "$(st where)" = ram ] && [ -p $D/fw.pipe ] || fail sysop-ready "$(cat $D/ans)"
cat /test/fw.bin >$D/fw.pipe
if wait_ans state=verified && [ "$(st sha256)" = "$(sha256sum /test/fw.bin | cut -c1-64)" ] && st version | grep -q 'OpenWrt 22.03.7 r20265-x'; then
	pass sysop-verified
else
	fail sysop-verified "$(cat $D/ans /test/sysop.err)"
fi
: >$L
ask flash && wait_ans state=flashing && grep -q 'nmbd stop' $L && grep -q "sysupgrade $D/fw.bin" $L && pass sysop-flash || fail sysop-flash "$(cat $D/ans $L)"

# a fresh helper for the cases after a flash (the fake sysupgrade returned)
kill $HELPER 2>/dev/null
wait $HELPER 2>/dev/null
/bin/sh /usr/libexec/nmb-sysop serve 2>>/test/sysop.err &
HELPER=$!
wait_ans state=idle

# a wrong key's signature
usign -G -s /test/k2.sec -p /test/k2.pub -c other >/dev/null 2>&1
usign -S -m /test/fw.bin -s /test/k2.sec -x /test/fw2.sig
ask prepare "size=$SIZE" "sig=$(sed -n 2p /test/fw2.sig)" && cat /test/fw.bin >$D/fw.pipe
wait_ans code=bad_sig && [ ! -e $D/fw.bin ] && pass sysop-bad-signature || fail sysop-bad-signature "$(cat $D/ans)"

# a short upload: the writer ends early
ask prepare "size=$SIZE" "sig=$SIG" && head -c 100 /test/fw.bin >$D/fw.pipe
wait_ans code=short && pass sysop-short-upload || fail sysop-short-upload "$(cat $D/ans)"

# sysupgrade -T refuses the image
touch /test/notest
ask prepare "size=$SIZE" "sig=$SIG" && cat /test/fw.bin >$D/fw.pipe
wait_ans code=test_failed && pass sysop-test-failed || fail sysop-test-failed "$(cat $D/ans)"
rm -f /test/notest

# no upload in READY_S: the way back
: >$L
ask prepare "size=$SIZE" "sig=$SIG" && wait_ans code=timeout && grep -q 'nmb-fetch start' $L && pass sysop-ready-timeout || fail sysop-ready-timeout "$(cat $D/ans $L)"

# cancel while ready
ask prepare "size=$SIZE" "sig=$SIG" && ask cancel && [ "$(st state)" = idle ] && [ ! -p $D/fw.pipe ] && pass sysop-cancel || fail sysop-cancel "$(cat $D/ans)"

# the RAM data store's tmpfs at the stick's path is no stick (the RAM-only image)
mkdir -p /test/stick && echo "nmb-ram /test/stick tmpfs rw 0 0" >/test/sysmounts
ask prepare "size=$SIZE" "sig=$SIG" && [ "$(st where)" = ram ] && ask cancel && pass sysop-ramdata-no-stick || fail sysop-ramdata-no-stick "$(cat $D/ans)"

# the data stick: the image goes there, not to RAM
echo "/dev/sda1 /test/stick vfat rw 0 0" >/test/sysmounts
ask prepare "size=$SIZE" "sig=$SIG" && [ "$(st where)" = stick ] && cat /test/fw.bin >$D/fw.pipe
wait_ans state=verified && [ -f /test/stick/.nmb-fw/fw.bin ] && pass sysop-stick || fail sysop-stick "$(cat $D/ans)"
ask cancel && [ ! -e /test/stick/.nmb-fw/fw.bin ] && pass sysop-stick-cancel || fail sysop-stick-cancel "$(cat $D/ans)"
: >/test/sysmounts

# a flash outside verified, a factory reset
ask flash && [ "$(st code)" = refused ] && pass sysop-flash-refused || fail sysop-flash-refused "$(cat $D/ans)"
: >$L
ask factory && wait_ans state=resetting && grep -q 'firstboot -y' $L && grep -q reboot $L && pass sysop-factory || fail sysop-factory "$(cat $D/ans $L)"
ls -l $D/ans | grep -q '^-rw-r--r--' && pass sysop-answer-mode || fail sysop-answer-mode "$(ls -l $D/ans)"
kill $HELPER 2>/dev/null
