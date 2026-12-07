#!/bin/sh
# shellcheck disable=SC2015,SC2016,SC2086,SC1090,SC1091 # the init script is the chroot's; "a && pass || fail" lines; a literal $(id) path; ids without spaces
# fetch-cases.sh (RTHTTPS): the cases of /usr/libexec/nmb-fetch, run inside the 22.03.7 rootfs by
# fetch-selftest.sh (busybox ash under qemu-mips). uclient-fetch is /test/fake-fetch: it writes
# its argv to /test/argv and answers as /test/mode says. Prints PASS/FAIL lines.

S=/test/spool
export NMB_FETCH_SPOOL=$S NMB_FETCH_HOSTS=/test/hosts NMB_FETCH_CA=/etc/nmb/ca.pem
export NMB_FETCH_BIN=/test/fake-fetch NMB_FETCH_TMAX=3 NMB_FETCH_UPTIME=/test/uptime
export NMB_FETCH_MEMINFO=/test/meminfo
echo "1234.56 99.00" >/test/uptime
mem() { printf 'MemTotal:          24900 kB
MemFree:            1844 kB
MemAvailable:       %s kB
' "$1" >/test/meminfo; }
mem 6000
mkdir -m 0700 $S $S/req $S/out && mkfifo -m 0600 $S/wake
printf '%s\n' '# comment' speed.cloudflare.com '*.oca.nflxvideo.net' >/test/hosts
/bin/sh /usr/libexec/nmb-fetch serve &
BROKER=$!
exec 4<>$S/wake

pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $2"; }

# ask ID MODE LINES...: the request, a wake-up, and the wait for the status (at most 10 s)
ask() {
	id=$1 mode=$2
	shift 2
	echo "$mode" >/test/mode
	rm -f /test/argv
	printf '%s\n' "$@" >$S/req/$id.tmp && mv $S/req/$id.tmp $S/req/$id
	echo "$id" >&4
	i=0
	while [ ! -f $S/out/$id.st ] && [ $i -lt 15 ]; do
		sleep 1
		i=$((i + 1))
	done
	st=$(cat $S/out/$id.st 2>/dev/null)
}

ask a1 ok m=GET h=speed.cloudflare.com 'p=/__down?bytes=10' n=1000
[ "$st" = rc=0 ] && [ "$(cat $S/out/a1)" = hello ] && pass get-ok || fail get-ok "$st"
want='-q|-T|20|-Y|off|--ca-certificate=/etc/nmb/ca.pem|-O|-|https://speed.cloudflare.com/__down?bytes=10|'
[ "$(cat /test/argv)" = "$want" ] && pass argv-fixed || fail argv-fixed "$(cat /test/argv)"
[ ! -e $S/req/a1 ] && pass req-removed || fail req-removed 'req/a1 left'

ask a2 ok m=GET h=evil.example p=/ n=10
[ "$st" = rc=100 ] && [ ! -e /test/argv ] && pass host-refused || fail host-refused "$st"
ask a3 ok m=GET h=c001.oca.nflxvideo.net p=/speedtest n=10
[ "$st" = rc=0 ] && pass wildcard-one-label || fail wildcard-one-label "$st"
ask a4 ok m=GET h=a.b.oca.nflxvideo.net p=/ n=10
[ "$st" = rc=100 ] && pass wildcard-two-labels-refused || fail wildcard-two-labels-refused "$st"
ask a5 ok m=GET h=oca.nflxvideo.net p=/ n=10
[ "$st" = rc=100 ] && pass wildcard-bare-refused || fail wildcard-bare-refused "$st"
ask a6 ok m=GET h=SPEED.cloudflare.com p=/ n=10
[ "$st" = rc=100 ] && pass host-case-refused || fail host-case-refused "$st"
n=0
for p in '/a b' '/a;b' '/@x' '/a#b' 'x' '/$(id)' "/a'b" '/a\b'; do
	n=$((n + 1))
	ask p$n ok m=GET h=speed.cloudflare.com "p=$p" n=10
	[ "$st" = rc=100 ] || fail path-refused "$p gave $st"
done
pass path-refused
ask b1 ok m=GET h=speed.cloudflare.com p=/ n=1048577
[ "$st" = rc=100 ] && pass size-cap-limit || fail size-cap-limit "$st"
ask b2 ok m=GET h=speed.cloudflare.com p=/ n=0
[ "$st" = rc=100 ] && pass size-zero-refused || fail size-zero-refused "$st"
ask b3 ok m=PUT h=speed.cloudflare.com p=/ n=10
[ "$st" = rc=100 ] && pass method-refused || fail method-refused "$st"
ask b4 ok m=GET h=speed.cloudflare.com p=/ n=10 x=1
[ "$st" = rc=100 ] && pass unknown-key-refused || fail unknown-key-refused "$st"

printf 'token=secret\n' >$S/req/c1.b
ask c1 ok m=POST h=speed.cloudflare.com p=/__up n=100
[ "$st" = rc=0 ] && grep -q -- '--post-file=/test/spool/req/c1.b' /test/argv && ! grep -q secret /test/argv &&
	pass post-body-file || fail post-body-file "$st $(cat /test/argv)"
[ ! -e $S/req/c1.b ] && pass body-removed || fail body-removed 'req/c1.b left'
ask c2 ok m=POST h=speed.cloudflare.com p=/__up n=100
[ "$st" = rc=100 ] && pass post-without-body-refused || fail post-without-body-refused "$st"
ln -s /etc/shadow $S/req/c3.b
ask c3 ok m=POST h=speed.cloudflare.com p=/__up n=100
[ "$st" = rc=100 ] && pass body-link-refused || fail body-link-refused "$st"

ask d1 big m=GET h=speed.cloudflare.com p=/ n=100
[ "$st" = rc=101 ] && [ "$(wc -c <$S/out/d1)" -eq 100 ] && pass answer-cut || fail answer-cut "$st $(wc -c <$S/out/d1)"
ask d2 slow m=GET h=speed.cloudflare.com p=/ n=100
[ "$st" = rc=102 ] && pass time-cap || fail time-cap "$st"
ask d3 err m=GET h=speed.cloudflare.com p=/ n=100
[ "$st" = rc=4 ] && pass fetch-error-code || fail fetch-error-code "$st"

# count mode (d=1): the bytes are counted and dropped, out/ID is b=, t0=, t1=
ask g1 huge m=GET h=speed.cloudflare.com 'p=/__down?bytes=5000000' n=5000000 d=1
b=$(sed -n 's/^b=//p' $S/out/g1)
t0=$(sed -n 's/^t0=//p' $S/out/g1)
t1=$(sed -n 's/^t1=//p' $S/out/g1)
[ "$st" = rc=0 ] && [ "$b" = 5000000 ] && [ "$t1" -ge "$t0" ] && [ "$(wc -c <$S/out/g1)" -lt 64 ] &&
	pass count-mode || fail count-mode "$st $(cat $S/out/g1)"
ask g2 ok m=GET h=speed.cloudflare.com p=/ n=1000 d=1
[ "$st" = rc=0 ] && grep -qx b=5 $S/out/g2 && pass count-short || fail count-short "$st $(cat $S/out/g2)"
ask g3 ok m=GET h=speed.cloudflare.com p=/ n=209715201 d=1
[ "$st" = rc=100 ] && pass count-cap || fail count-cap "$st"
printf 'x\n' >$S/req/g4.b
ask g4 ok m=POST h=speed.cloudflare.com p=/ n=10 d=1
[ "$st" = rc=100 ] && pass count-post-refused || fail count-post-refused "$st"
ask g5 ok m=GET h=speed.cloudflare.com p=/ n=10 d=2
[ "$st" = rc=100 ] && pass count-bad-value || fail count-bad-value "$st"

# RTFIX1: nmbd's stop file, before the fetch and during it; the broker's own memory floor
: >$S/req/s1.stop
ask s1 ok m=GET h=speed.cloudflare.com p=/ n=10
[ "$st" = rc=103 ] && [ ! -e /test/argv ] && [ ! -e $S/req/s1.stop ] && pass stop-queued || fail stop-queued "$st"
(sleep 1 && : >$S/req/s2.stop) &
ask s2 slow m=GET h=speed.cloudflare.com p=/ n=10 d=1
[ "$st" = rc=103 ] && [ ! -e $S/req/s2.stop ] && pass stop-running || fail stop-running "$st"
mem 5000
ask s3 ok m=GET h=speed.cloudflare.com p=/ n=10 d=1
[ "$st" = rc=104 ] && [ ! -e /test/argv ] && pass memory-start-refused || fail memory-start-refused "$st"
ask s4 ok m=GET h=speed.cloudflare.com p=/ n=10
[ "$st" = rc=0 ] && pass memory-start-count-only || fail memory-start-count-only "$st"
mem 6000
(sleep 1 && mem 2000) &
ask s5 slow m=GET h=speed.cloudflare.com p=/ n=10 d=1
[ "$st" = rc=104 ] && pass memory-floor-stop || fail memory-floor-stop "$st"
rm -f /test/meminfo
ask s6 ok m=GET h=speed.cloudflare.com p=/ n=10 d=1
[ "$st" = rc=104 ] && pass meminfo-missing-refused || fail meminfo-missing-refused "$st"
mem 6000

ln -s /etc/passwd $S/req/e1
echo e1 >&4
i=0
while [ ! -f $S/out/e1.st ] && [ $i -lt 10 ]; do sleep 1; i=$((i + 1)); done
[ "$(cat $S/out/e1.st)" = rc=100 ] && pass req-link-refused || fail req-link-refused "$(cat $S/out/e1.st)"
echo '../x' >&4
echo 'AB' >&4
ask f1 ok m=GET h=speed.cloudflare.com p=/ n=10
[ "$st" = rc=0 ] && [ ! -e $S/out/../x.st ] && pass bad-id-ignored || fail bad-id-ignored "$st"
kill $BROKER

# RTFIX1 fault 1: the init script's spool_ready under this busybox (it had called stat, which
# this busybox does not have): a spool of nmb's in root's sticky /tmp, made new over whatever
# was at the path (here a link to a folder that must stay untouched).
grep -q '^nmb:' /etc/passwd || echo 'nmb:x:372:372:nmb:/var:/bin/false' >>/etc/passwd
grep -q '^nmb:' /etc/group || echo 'nmb:x:372:' >>/etc/group
rm -rf /tmp/nmb /tmp/nmb-fetch /test/keep
mkdir /test/keep && : >/test/keep/x && ln -s /test/keep /tmp/nmb-fetch
if (. /etc/init.d/nmb-fetch && spool_ready) 2>/test/init.err && [ -p /tmp/nmb-fetch/wake ] &&
	[ "$(find /tmp/nmb-fetch -maxdepth 0 -type d -user 372 -perm 0700)" = /tmp/nmb-fetch ] && [ -e /test/keep/x ]; then
	pass init-spool-ready
else
	fail init-spool-ready "$(cat /test/init.err)"
fi

# RTFIX2 fault 4: the init scripts of the broker and of nmbd booted in their START order (each
# script's spool or run-folder step, as start_service runs it first): nmbd's own tmpfs on
# /tmp/nmb must not hide the spool, and the spool must still be there after nmbd's step.
rm -rf /tmp/nmb /tmp/nmb-fetch
: >/test/boot.err
for f in $(grep -l '^START=' /etc/init.d/nmb-fetch /etc/init.d/nmbd | while read -r g; do
	echo "$(sed -n 's/^START=//p' "$g") $g"; done | sort -n | cut -d' ' -f2); do
	case "$f" in
	*/nmb-fetch) (. "$f" && spool_ready) 2>>/test/boot.err || echo "spool_ready failed" >>/test/boot.err ;;
	*/nmbd) (. "$f" && rundir_ready) 2>>/test/boot.err || echo "rundir_ready failed" >>/test/boot.err ;;
	esac
done
if [ ! -s /test/boot.err ] && grep -q ' /tmp/nmb tmpfs ' /proc/mounts && [ -p /tmp/nmb-fetch/wake ] &&
	[ -d /tmp/nmb-fetch/req ] && [ -d /tmp/nmb-fetch/out ] && [ -d /tmp/nmb/nmbd ]; then
	pass boot-order-spool
else
	fail boot-order-spool "$(cat /test/boot.err) $(grep ' /tmp/nmb ' /proc/mounts)"
fi
umount /tmp/nmb 2>/dev/null

# RTFIX2 fault 5: /usr/sbin/nmb-speedtest (no Go process) against a stand-in for nmbd's tick: it
# takes speed.ask, answers queued, then done; a stop; a wrong verb.
D=/test/run && mkdir -p $D
export NMB_SPEED_DIR=$D NMB_SPEED_WAIT=20
fake_nmbd() {
	i=0
	while [ $i -lt 15 ]; do
		if [ -f $D/speed.ask ]; then
			id=$(sed -n 's/^id=//p' $D/speed.ask) verb=$(sed -n 's/^verb=//p' $D/speed.ask)
			rm -f $D/speed.ask
			if [ "$verb" = stop ]; then
				echo "{\"id\":\"$id\",\"code\":\"stopped\",\"stopped\":[4]}" >$D/speed.ans
				return
			fi
			echo "{\"id\":\"$id\",\"code\":\"accepted\",\"job\":{\"job_id\":4,\"state\":\"queued\",\"rows\":[]}}" >$D/speed.ans
			sleep 3
			echo "{\"id\":\"$id\",\"code\":\"accepted\",\"job\":{\"job_id\":4,\"state\":\"done\",\"outcome\":\"ok\",\"rows\":[]}}" >$D/speed.ans
			return
		fi
		sleep 1
		i=$((i + 1))
	done
}
fake_nmbd &
out=$(/bin/sh /usr/sbin/nmb-speedtest run)
case "$?:$out" in 0:*'"state":"done","outcome":"ok"'*) pass speedtest-file-run ;; *) fail speedtest-file-run "$out" ;; esac
wait
fake_nmbd &
out=$(/bin/sh /usr/sbin/nmb-speedtest stop)
case "$?:$out" in 0:*'"code":"stopped"'*) pass speedtest-file-stop ;; *) fail speedtest-file-stop "$out" ;; esac
wait
/bin/sh /usr/sbin/nmb-speedtest bogus 2>/dev/null
[ $? = 2 ] && pass speedtest-file-usage || fail speedtest-file-usage "no usage exit"
