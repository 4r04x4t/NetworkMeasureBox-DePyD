#!/bin/sh
# nmb:allow-long-file the guest half is one file on one raw disk (qemu-system.sh gs.img), one case branch per step
# Guest half of the daemon steps of brief RT-1043b section 9 (package RT-1043b3). Runs inside the
# malta/be 22.03.7 guest in busybox ash, as root; never on the PC and never on the router. It only
# observes and prints rows; every judgement is made on the PC by tools/router/qemu-daemon.sh, so
# the self-test can show each judgement its planted fault against qemu-fakes/guest-steps-fake.
# Rows: 'NMB-K name value' (one value), 'NMB-S<n> line' (a line of nmbd --status), 'NMB-W path'
# (a changed file), 'NMB-L line' (a log line). The PID is always found by /proc/<pid>/exe.
# Usage (in the guest): sh /tmp/nmb-gs.sh STEP [ARG]
# Strict mode as every tools script (tools/lib.sh); busybox ash of OpenWrt 22.03.7 has pipefail.
# A command whose failure is itself an observation, or must not end the step, carries '|| :'.
# shellcheck disable=SC3040
set -euo pipefail
EXE=/usr/sbin/nmbd
INIT=/etc/init.d/nmbd
RUN=/tmp/nmb
CRASH=/etc/init.d/nmbdcrash
# A data limit the Go runtime cannot start under (brief section 9, system:crashloop). Not "a few
# pages": the limit is set before ujail runs, and ujail itself has 1,081,344 B of VmData (first
# guest run: 'mmap: ujail: VmData 1081344 exceed data ulimit 65536'), so 64 KiB stopped ujail and
# nmbd never ran. 2 MiB lets ujail through and is far below nmbd's 5,720 kB.
CRASH_DATA='data="2097152 2097152"'
MARK=/tmp/nmb-gs.mark
OUT=/tmp/nmb-gs.out
# the size option of the run root's own tmpfs (the init script's RUNMOUNT; qemu-daemon.sh RUN_SIZE_OPT)
RUN_SIZE_OPT=size=64k
# RAM left free when /tmp is filled under a running daemon (kB)
TMP_RESERVE_KB=8192
# seconds a new daemon runs before the abort step sends SIGABRT: long past its start (the crash
# file is on descriptor 2 within the first second)
ABORT_AFTER_S=5
# the abort step's memory reads (RT-1043b5): at most SETTLE_S seconds for nmbd and its ujail to
# be gone, then the best of MEM_READS reads one second apart
SETTLE_S=15
MEM_READS=3
# Status tries (DIAG-1, O6): a starved QEMU guest can hold the daemon past the client's 2 s answer
# bound. An answer that is no_answer alone is asked again, ASK_TRIES tries at most, ASK_GAP_S s apart;
# each try asked again is a row the PC half prints (qemu-daemon.sh STATUS_TRIES); a daemon that never
# answers is still no_answer after the last try and fails.
ASK_TRIES=3
ASK_GAP_S=5

pids() {
	for p in /proc/[0-9]*; do
		if [ "$(readlink "$p/exe" 2>/dev/null || :)" = "$EXE" ]; then echo "${p#/proc/}"; fi
	done
}

# one_pid: the single nmbd PID, or nothing.
one_pid() {
	# shellcheck disable=SC2046 # one word per PID
	set -- $(pids)
	if [ "$#" -eq 1 ]; then echo "$1"; fi
}

row() { echo "NMB-K $1 $2"; }

# no_answer: the answer in OUT (exit code rc) is the client's no_answer and nothing else, in the
# text form or in the --json form.
no_answer() {
	[ "$rc" -eq 1 ] || return 1
	if grep -qx 'reason: no_answer' "$OUT"; then grep -qx 'daemon: unknown' "$OUT"; return; fi
	grep -q '"known":false' "$OUT" && grep -q '"reason":"no_answer"' "$OUT"
}

# ask NAME ARGS...: nmbd --status ARGS into OUT, asked again while it answers no_answer alone; rows
# NAME_try<k> no_answer for each try asked again and NAME_tries; sets rc.
ask() {
	name=$1
	shift
	k=1
	while :; do
		rc=0
		"$EXE" --status "$@" >"$OUT" 2>&1 || rc=$?
		if [ "$k" -ge "$ASK_TRIES" ] || ! no_answer; then break; fi
		row "${name}_try$k" no_answer
		k=$((k + 1))
		sleep "$ASK_GAP_S"
	done
	row "${name}_tries" "$k"
}

status_rows() {
	ask "status$1"
	sed "s/^/NMB-S$1 /" "$OUT"
	row "status$1_rc" "$rc"
}

# tree: number of entries and bytes of the regular files below the run folder, without the
# probe's minute file and its temporary copy (M-01: it grows with every minute by design and has
# its own step, system:probe).
tree() {
	row tree_n "$(find "$RUN" ! -name probe.txt ! -name '.probe.txt.*' | wc -l)"
	# shellcheck disable=SC2038 # the run folder holds fixed names only
	row tree_b "$(find "$RUN" -type f ! -name probe.txt ! -name '.probe.txt.*' | xargs cat 2>/dev/null | wc -c)"
}

kb() { awk -v k="$1:" '$1 == k { print $2 }' "$2"; }

mem_avail() { kb MemAvailable /proc/meminfo; }

up_ms() { awk '{ printf "%d\n", $1 * 1000 }' /proc/uptime; }
# exe_fs: the file system type of the mount that holds EXE (the longest mount point before it).
exe_fs() {
	awk -v e="$EXE" '{ m = $2; if ((m == "/" || index(e, m "/") == 1) && length(m) >= best) { best = length(m); t = $3 } } END { print t }' /proc/mounts
}

# exe_rows: the binary's size in kB (rounded up) and its file system (DIAG-1, G2: tmpfs on the malta
# initramfs, where the binary's pages count as the daemon's RssShmem).
exe_rows() {
	row exe_kb "$((($(wc -c <"$EXE") + 1023) / 1024))"
	row exe_fs "$(exe_fs)"
}

# wait_gone PID S: seconds until PID is gone, or S+1.
wait_gone() {
	n=0
	while [ "$n" -le "$2" ]; do
		[ -e "/proc/$1" ] || { echo "$n"; return; }
		sleep 1
		n=$((n + 1))
	done
	echo "$n"
}

# ours PROCDIR: status 0 when the process is nmbd or the ujail that runs it (/proc/PID/cmdline names
# nmbd). Any ujail would not do: in the second guest run of RT-1043b5 a wait for every ujail never
# ended, other services of the image may run jailed too
ours() {
	case "$(readlink "$1/exe" 2>/dev/null || :)" in
	"$EXE") return 0 ;;
	/sbin/ujail) grep -qaF -- "$EXE" "$1/cmdline" 2>/dev/null ;;
	*) return 1 ;;
	esac
}

# settle S: waits until neither nmbd nor its ujail is left, at most S seconds; prints the seconds
# waited, or "timeout" (RT-1043b5: a read 2 s after the stop came 1,048 kB low)
settle() {
	n=0
	while [ "$n" -lt "$1" ]; do
		busy=''
		for p in /proc/[0-9]*; do
			if ours "$p"; then busy=1; fi
		done
		[ -n "$busy" ] || { echo "$n"; return 0; }
		sleep 1
		n=$((n + 1))
	done
	echo timeout
}

# mem_best N: the highest MemAvailable of N reads one second apart (memory the kernel frees a
# moment after a process is gone is counted)
mem_best() {
	best=0 i=0
	while [ "$i" -lt "$1" ]; do
		m=$(mem_avail)
		[ "$m" -le "$best" ] || best=$m
		i=$((i + 1))
		[ "$i" -ge "$1" ] || sleep 1
	done
	echo "$best"
}

# changed: every file changed since MARK outside /proc, /sys and /dev.
changed() {
	{ find / \( -path /proc -o -path /sys -o -path /dev \) -prune -o -newer "$MARK" -print || :; } |
		awk -v m="$MARK" -v o="$OUT" '$0 != m && $0 != o' | sort | sed 's/^/NMB-W /'
}

# crash_copy: the init script with only its limits line changed (its data value set to CRASH_DATA).
crash_copy() {
	tab=$(printf '\t')
	sed "/^${tab}procd_set_param limits /s/ data=\"[0-9]* [0-9]*\"/ $CRASH_DATA/" "$INIT" >"$CRASH"
	chmod 755 "$CRASH"
}

banner() {
	rm -f /tmp/nmb-gs.banner
	(sleep 4 | nc 127.0.0.1 22 >/tmp/nmb-gs.banner 2>/dev/null) &
	sleep 5
	kill $! 2>/dev/null || :
	b=$(grep -m1 -o 'SSH-[0-9.]*-[A-Za-z0-9_.]*' /tmp/nmb-gs.banner || :)
	row "ssh_$1" "${b:-none}"
}

start_and_status() {
	"$INIT" start || :
	sleep 10
	status_rows "$1"
	"$INIT" stop || :
	sleep 3
	row "after_stop_pids" "$(pids | wc -l)"
}

case "${1:-}" in
status)
	status_rows 1
	# the details are renewed every 15 s
	sleep 16
	status_rows 2
	;;
oom) row oom "$(cat "/proc/${2:-}/oom_score_adj")" ;;
probe)
	# M-01: after ARG seconds, the group range, the probe's minute file and one status answer
	sleep "${2:-0}"
	row pingrange "$(tr '\t' ' ' </proc/sys/net/ipv4/ping_group_range)"
	row probe_header "$(head -n 1 "$RUN/nmbd/probe.txt" 2>/dev/null || :)"
	row probe_lines "$(wc -l <"$RUN/nmbd/probe.txt" 2>/dev/null || echo 0)"
	sed -n '2,$s/^/NMB-P /p' "$RUN/nmbd/probe.txt" 2>/dev/null || :
	status_rows 1
	;;
outage)
	# M-02a: the default route (none in this guest: every ping is refused), one status answer, the
	# rows of nmbd --outages, and the daemon's outage log lines
	row outage_route "$(awk 'NR > 1 && $2 == "00000000" { print $1; exit }' /proc/net/route)"
	status_rows 1
	rc=0
	"$EXE" --outages >"$OUT" 2>&1 || rc=$?
	sed 's/^/NMB-O /' "$OUT"
	row outages_rc "$rc"
	logread | sed -n '/"event":"outage_/s/^/NMB-L /p'
	;;
tree) tree ;;
stop)
	p=$(one_pid)
	row pid_before "${p:-none}"
	# DIAG-1 (G1): the stop's log lines (nmbd's, ujail's exit line, procd's), the init script's time,
	# the time until the PID was gone, the folder and the crash files
	l0=$(logread | wc -l)
	t0=$(up_ms)
	"$INIT" stop || :
	row stop_ms "$(($(up_ms) - t0))"
	row gone_s "$(wait_gone "${p:-0}" 3)"
	row gone_ms "$(($(up_ms) - t0))"
	sleep 1
	logread | awk -v s="$((l0 + 1))" 'NR >= s && /nmbd|procd|jail/ { print "NMB-L " $0 }'
	row run_json "$(cat "$RUN/nmbd/run.json")"
	# shellcheck disable=SC2012 # the run folder holds fixed names only; the listing is printed, not parsed
	ls -l "$RUN/nmbd" | sed 's/^/NMB-F /'
	for c in crash.txt lastcrash.txt; do
		if [ -s "$RUN/nmbd/$c" ]; then head -n 3 "$RUN/nmbd/$c" | sed "s/^/NMB-C $c: /"; fi
	done
	"$INIT" start || :
	sleep 10
	status_rows 1
	;;
rss)
	sleep "${2:-0}"
	p=$(one_pid)
	row vmrss "$(kb VmRSS "/proc/$p/status")"
	row vmdata "$(kb VmData "/proc/$p/status")"
	row rssanon "$(kb RssAnon "/proc/$p/status")"
	row rssfile "$(kb RssFile "/proc/$p/status")"
	row rssshmem "$(kb RssShmem "/proc/$p/status")"
	exe_rows
	row memavail "$(mem_avail)"
	status_rows 1
	;;
writes)
	"$INIT" stop || :
	sleep 3
	touch "$MARK"
	sleep 1
	if [ "${2:-}" = real ]; then "$INIT" start || :; fi
	sleep 120
	"$EXE" --status >/dev/null 2>&1 || :
	"$INIT" stop || :
	sleep 3
	changed
	;;
ro)
	"$INIT" stop || :
	sleep 3
	if mount -o remount,ro / 2>/dev/null; then
		row ro_how root
	elif mount -o bind /etc /etc && mount -o remount,bind,ro /etc; then
		row ro_how etc-bind
	else
		row ro_how none
	fi
	if touch /etc/nmb-gs-probe 2>/dev/null; then
		row ro_writable yes
		rm -f /etc/nmb-gs-probe
	else
		row ro_writable no
	fi
	start_and_status 1
	mount -o remount,rw / 2>/dev/null || :
	umount /etc 2>/dev/null || :
	row ro_undone "$(touch /etc/nmb-gs-probe 2>/dev/null && rm -f /etc/nmb-gs-probe && echo yes || echo no)"
	;;
etcfull)
	"$INIT" stop || :
	sleep 3
	mkdir -p /etc/nmb
	mount -t tmpfs -o size=64k tmpfs /etc/nmb || :
	dd if=/dev/zero of=/etc/nmb/fill bs=1k 2>/dev/null || :
	row etc_free "$(df /etc/nmb | awk 'NR == 2 { print $4 }')"
	start_and_status 1
	umount /etc/nmb || :
	;;
tmpfull)
	"$INIT" stop || :
	sleep 3
	row tmp_size "$(df /tmp | awk 'NR == 2 { print $2 }')"
	row mem_total "$(kb MemTotal /proc/meminfo)"
	# The run root is the daemon's own small tmpfs (RT-1043b4: the init script mounted it at the
	# first start). /tmp is a tmpfs of half the RAM: filled to its limit it takes the RAM, and
	# the guest kernel panicked ('System is deadlocked on memory', first guest run of RT-1043b3).
	# So it is the run root that is filled to its limit, as root, beside the daemon's files.
	# the top mount at the run root (the last line of the table). Only the run root's own tmpfs
	# of RUN_SIZE_OPT is filled: no mount would fill /tmp itself, and any other tmpfs (half the
	# RAM, say) could deadlock the guest; the step stops here and the PC half fails it
	mnt=$(awk -v p="$RUN" '$2 == p { m = $3 " " $4 } END { print m }' /proc/mounts)
	row run_mount "$mnt"
	case "$mnt" in
	tmpfs\ *) ;;
	*) exit 0 ;;
	esac
	case ",${mnt#tmpfs }," in
	*",$RUN_SIZE_OPT,"*) ;;
	*) exit 0 ;;
	esac
	row run_size "$(df "$RUN" | awk 'NR == 2 { print $2 }')"
	# B4-R8: /tmp keeps its room while the run root is filled; the RAM it takes is recorded
	row tmp_free0 "$(df /tmp | awk 'NR == 2 { print $4 }')"
	row fill_mem0 "$(mem_avail)"
	dd if=/dev/zero of="$RUN/fill" bs=1k 2>/dev/null || :
	row fill_mem1 "$(mem_avail)"
	row tmp_free1 "$(df /tmp | awk 'NR == 2 { print $4 }')"
	row fill_b "$(wc -c <"$RUN/fill")"
	row run_free "$(df "$RUN" | awk 'NR == 2 { print $4 }')"
	tree
	rc=0
	"$INIT" start >"$OUT" 2>&1 || rc=$?
	row start_rc "$rc"
	sed 's/^/NMB-L /' "$OUT"
	sleep 10
	tree
	row full_pids "$(pids | wc -l)"
	status_rows 1
	row alive yes
	"$INIT" stop || :
	sleep 3
	rm -f "$RUN/fill"
	# /tmp filled while the daemon runs, but never past MemAvailable less TMP_RESERVE_KB
	"$INIT" start || :
	sleep 10
	free_kb=$(df /tmp | awk 'NR == 2 { print $4 }')
	fill_kb=$(($(mem_avail) - TMP_RESERVE_KB))
	[ "$fill_kb" -le "$free_kb" ] || fill_kb=$free_kb
	[ "$fill_kb" -gt 0 ] || fill_kb=0
	dd if=/dev/zero of=/tmp/nmb-gs.fill bs=1k count="$fill_kb" 2>/dev/null || :
	row tmp_filled_kb "$fill_kb"
	row tmp_free_after "$(df /tmp | awk 'NR == 2 { print $4 }')"
	status_rows 2
	rm -f /tmp/nmb-gs.fill
	row alive2 yes
	;;
abort)
	# RT-1043b4: a crash of the running daemon, from outside and with no test hook: SIGABRT,
	# which nmbd does not take, so the Go runtime ends it with its dump on descriptor 2. Each
	# new daemon gets it ABORT_AFTER_S seconds after it appeared, for $2 seconds.
	"$INIT" stop || :
	sleep 3
	row mem0_wait "$(settle "$SETTLE_S")"
	touch "$MARK"
	l0=$(logread | wc -l)
	row mem0 "$(mem_best "$MEM_READS")"
	"$INIT" start || :
	end=$(($(date +%s) + ${2:-300}))
	last='' n=0
	while [ "$(date +%s)" -lt "$end" ]; do
		p=$(one_pid)
		if [ -n "$p" ] && [ "$p" != "$last" ]; then
			sleep "$ABORT_AFTER_S"
			if kill -ABRT "$p" 2>/dev/null; then n=$((n + 1)); fi
			last=$p
		fi
		sleep 1
	done
	row aborts "$n"
	logread | awk -v s="$((l0 + 1))" 'NR >= s { print "NMB-L " $0 }'
	last_f=$RUN/nmbd/lastcrash.txt
	if [ -f "$last_f" ]; then
		row last_b "$(wc -c <"$last_f")"
		row last_head "$(head -n 1 "$last_f")"
	else
		row last_b none
	fi
	"$INIT" stop || :
	# after the stop, as mem0 was taken: with no daemon running (the first guest run of RT-1043b4
	# took it with the last daemon alive, and its 5 MB counted as a loss), once neither nmbd nor
	# its ujail is left (bounded), the best of MEM_READS reads (RT-1043b5: 2 s after the stop it read
	# 1,048 kB low, and 10,560 kB a few seconds later)
	row mem1_wait "$(settle "$SETTLE_S")"
	row mem1 "$(mem_best "$MEM_READS")"
	changed
	row alive yes
	;;
crash)
	"$INIT" stop || :
	sleep 3
	crash_copy
	row crash_diff "$(awk 'NR == FNR { a[FNR] = $0; n = FNR; next } a[FNR] != $0 { d++ } END { print d + (FNR != n) }' "$INIT" "$CRASH")"
	touch "$MARK"
	l0=$(logread | wc -l)
	row mem0 "$(mem_avail)"
	"$CRASH" start || :
	sleep "${2:-300}"
	row mem1 "$(mem_avail)"
	logread | awk -v s="$((l0 + 1))" 'NR >= s { print "NMB-L " $0 }'
	"$CRASH" stop || :
	sleep 2
	changed
	rm -f "$CRASH"
	row alive yes
	;;
ssh)
	"$INIT" start || :
	sleep 10
	banner running
	"$INIT" stop || :
	sleep 3
	banner stopped
	crash_copy
	"$CRASH" start || :
	sleep 35
	banner crashloop
	"$CRASH" stop || :
	rm -f "$CRASH"
	"$INIT" start || :
	sleep 10
	p=$(one_pid)
	kill -STOP "$p" || :
	banner sigstop
	kill -CONT "$p" || :
	"$INIT" stop || :
	sleep 3
	mv "$EXE" /tmp/nmb-gs.exe
	"$INIT" start || :
	sleep 5
	banner removed
	"$INIT" stop || :
	mv /tmp/nmb-gs.exe "$EXE"
	;;
bootorder) for f in /etc/rc.d/*; do row rc "${f##*/}"; done ;;
log)
	# every line procd passed from nmbd's stdout, and the longest of them
	logread | sed -n '/nmbd\[[0-9]*\]/s/^/NMB-L /p'
	# U-B4: what procd and logd pass of one stdout line of LEN bytes (a mark, then x up to LEN)
	len=${2:-1024}
	line=$(awk -v n="$len" 'BEGIN { s = "NMBLEN"; while (length(s) < n) s = s "x"; print s }')
	cat >/etc/init.d/nmbgslen <<EOF
#!/bin/sh /etc/rc.common
USE_PROCD=1
start_service() {
	procd_open_instance
	procd_set_param command /bin/echo $line
	procd_set_param stdout 1
	procd_close_instance
}
EOF
	chmod 755 /etc/init.d/nmbgslen
	/etc/init.d/nmbgslen start || :
	sleep 3
	/etc/init.d/nmbgslen stop || :
	rm -f /etc/init.d/nmbgslen
	got=$(logread | awk 'match($0, /NMBLENx*/) { g = substr($0, RSTART, RLENGTH) } END { print g }')
	row len_sent "$len"
	row len_got "${#got}"
	;;
hour)
	# $2 rounds of 300 s; VmRSS after the first and after the last
	"$INIT" start || :
	sleep 10
	i=1
	while [ "$i" -le "${2:-0}" ]; do
		sleep 300
		p=$(one_pid)
		row "rss_$i" "$(kb VmRSS "/proc/$p/status")"
		row "pid_$i" "${p:-none}"
		ask "hour_$i"
		row "hour_rc_$i" "$rc"
		i=$((i + 1))
	done
	;;
statushour)
	# $2 rounds of $3 s (RT-1043b6): after each, the daemon's RssAnon, RssShmem (DIAG-1), VmRSS and VmHWM, its PID,
	# then one nmbd --status --json with its exit code and the go_heap_kb of the record
	"$INIT" start || :
	sleep 10
	exe_rows
	i=1
	while [ "$i" -le "${2:-0}" ]; do
		sleep "${3:-60}"
		p=$(one_pid)
		for k in RssAnon RssShmem VmRSS VmHWM; do row "${k}_$i" "$(kb "$k" "/proc/$p/status" 2>/dev/null || :)"; done
		row "pid_$i" "${p:-none}"
		ask "shour_$i" --json
		row "shour_rc_$i" "$rc"
		row "heap_$i" "$(sed -n 's/.*"go_heap_kb":\([0-9]*\).*/\1/p' "$OUT")"
		i=$((i + 1))
	done
	;;
speedtest)
	# M-04a (brief M-04a R4, R7): a person's iPerf3 test through the running daemon against
	# $2:$3. With the PC's NIC (NMB_QEMU_IPERF_PORT of qemu-system.sh) the guest gets 10.0.2.15
	# on br-lan and a default route, and $2 is the PC's forward; without it there is no route and
	# the row is stored as skipped. The settings are this step's only, and removed after it.
	if [ -n "${4:-}" ]; then
		# what each command answered is a row (a guest without the address or route says why)
		row speed_addr "$(ip addr add 10.0.2.15/24 dev br-lan 2>&1 || ifconfig br-lan:1 10.0.2.15 netmask 255.255.255.0 up 2>&1 || :)"
		row speed_gw "$(ip route add default via 10.0.2.2 dev br-lan 2>&1 || route add default gw 10.0.2.2 br-lan 2>&1 || :)"
		row speed_routes "$(tr '\n' ';' </proc/net/route)"
	fi
	row speed_route "$(awk 'NR > 1 && $2 == "00000000" { print $1; exit }' /proc/net/route)"
	mkdir -p /etc/nmb
	conf=/etc/nmb/nmb.conf
	had=0
	if [ -e "$conf" ]; then had=1; cp -p "$conf" /tmp/nmb-gs.conf; fi
	# download only: the PC's forward (slirp, then nc) queues an upload, so the server's receiving
	# time is many times the client's window and the engine refuses the upload as impossible
	# (check_failed server_time_outside_window, seen in guest run 2 of M-04a)
	printf '[iperf]\ntarget_host = %s\ntarget_port = %s\nduration = 3\nparallel = 2\nauto_direction = download\n' "${2:-}" "${3:-}" >"$conf"
	chmod 0644 "$conf"
	rc=0
	"$EXE" --speedtest >"$OUT" 2>&1 || rc=$?
	sed 's/^/NMB-T /' "$OUT"
	row speed_rc "$rc"
	rc=0
	"$EXE" --results >"$OUT" 2>&1 || rc=$?
	sed 's/^/NMB-R /' "$OUT"
	row results_rc "$rc"
	if [ "$had" -eq 1 ]; then mv /tmp/nmb-gs.conf "$conf"; else rm -f "$conf"; fi
	;;
*)
	echo "guest-steps: unknown step $1" >&2
	exit 2
	;;
esac
