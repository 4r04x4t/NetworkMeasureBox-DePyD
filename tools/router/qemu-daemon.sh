# shellcheck shell=bash
# shellcheck disable=SC2154 # out, log, npid, gs_file, gs_size, init, hour, shour: set by qemu-system.sh
# PC half of the daemon steps of brief RT-1043b section 9 (package RT-1043b3), sourced by
# qemu-system.sh. The guest half (guest-steps.sh) is attached as a second raw IDE disk, read to
# /tmp/nmb-gs.sh, and prints rows; every rule is applied here, on those rows:
#   system:daemon-start  system:procd (one PID 10 s after start, the same PID 60 s after) and
#                        system:jail (Seccomp 2 on every thread, parent /sbin/ujail) both passed
#   system:oom           /proc/<pid>/oom_score_adj is 500
#   system:probe         (M-01) PROBE_WAIT_S after the start: net.ipv4.ping_group_range is "372 372",
#                        RUN/nmbd/probe.txt starts with the format 1 header and holds at least one
#                        finished minute of every target (PROBE_MIN_LINES lines), and nmbd --status
#                        says probe ok with a probe_1 line of sent > 0; the minute lines are printed
#   system:outage        (M-02a, KF-0025) after system:probe: the guest has no default route, so the
#                        outage engine must show an open outage (status line down, outage_current
#                        with no loss by timeout, nmbd --outages ending with the open row, an
#                        outage_start log line): qemu-probe.sh
#   system:status        nmbd --status twice: exit 0, daemon ok, sandbox installed, gomaxprocs 1,
#                        mem_limit_bytes 5242880, starts 1, uptime_s growing. Every status call of
#                        every step is asked again while it answers no_answer alone, STATUS_TRIES
#                        tries at most (DIAG-1, O6: QEMU starvation); each retry is printed
#   system:respawn       (qemu-system.sh) then: starts 8, unclean 7, the run folder's entries and
#                        bytes equal to those after the first start
#   system:stop          PID gone within 3 s, a component_stop log line, run.json with stop clean;
#                        after start: last_restart clean; the stop's log lines, run.json, the run
#                        folder and the crash files are printed (DIAG-1, G1)
#   system:rss           after 5 minutes: VmRSS, VmData, RssAnon, RssFile, RssShmem, go_sys_kb,
#                        MemAvailable printed; judged (DIAG-1, G2) is the daemon's own memory, RssAnon
#                        plus the RssShmem that is not the binary's (own_kb): on a tmpfs root (the
#                        malta initramfs) the binary's pages count as Shmem, at most its size;
#                        own_kb <= RSS_OWN_MAX_KB. VmRSS is printed only
#   system:writes        files changed by start, 2 minutes, --status, stop, minus those of the control
#                        run (never started): only names under /tmp/nmb
#   system:etc-ro, system:etc-full, system:tmp-full, system:crashloop, system:crashloop-early,
#   system:ssh, system:boot-order, system:log   as the brief's table says (rules at each function;
#                        tmp-full and the two crash loops as brief RT-1043b4 changed them)
#   system:speedtest     (M-04a) a person's speed test through the daemon: qemu-speed.sh
#   system:hour          (--hour) 12 rounds of 5 minutes: every --status exit 0, one PID, VmRSS at the
#                        end within 256 kB of the first figure
#   system:status-hour   (--status-hour; RT-1043b6) 60 rounds of 60 s, each with nmbd --status --json:
#                        every call exit 0, one PID, RssAnon every round; no RssAnon above the first
#                        by more than SH_GROWTH_KB, and the highest of the last 20 rounds not above the
#                        highest of rounds 21-40 by more than SH_FLAT_KB (brief RT-1043b6 notes 5).
#                        These rules see only a leak over about 12.8 kB per call (256 kB in 20 calls);
#                        the leak proof is the unit test TestStatusCallsLeaveNoHeap (B6-R1)
set -euo pipefail
readonly GS=/tmp/nmb-gs.sh
readonly GS_DISK=/dev/sdb
readonly WANT_OOM=500
# the status tries of guest-steps.sh (ASK_TRIES): a call answered no_answer alone is asked again
readonly STATUS_TRIES=3
readonly STOP_MAX_S=3
readonly CRASH_S=300
readonly CRASH_MAX_STARTS=11
# log lines allowed per start of the crash loop of a running daemon (RT-1043b4: ujail's two, the
# daemon's start lines and its one crash_trace line; the runtime's text goes to the crash file).
# M-01 adds the probe's start lines: probe_start, and at the first tick probe_socket_open and
# probe_store (the first guest run saw 49 lines for 5 starts; 8 per start would allow 48)
readonly CRASH_LINES_PER_START=11
# the crash file's bound: the init script's fsize
readonly CRASH_FILE_MAX=16384
# the loop of a runtime that cannot start (the residual of brief RT-1043b4 section 3): the
# runtime's own text, some 37 lines per start, still reaches the log
readonly CRASH_EARLY_S=120
readonly CRASH_EARLY_MAX_STARTS=5
readonly CRASH_EARLY_LINES_PER_START=40
readonly CRASH_MEM_SLACK_KB=512
# seconds the abort step may take beyond CRASH_S (guest-steps.sh: stop and 3 s, 2 x SETTLE_S 15,
# 2 x MEM_READS 3, the start of each daemon), not taken from --timeout
readonly CRASH_STEP_EXTRA_S=120
# the run root's own tmpfs (RT-1043b4): its size option and the most a fill of it may take
readonly RUN_SIZE_OPT=size=64k
readonly RUN_MAX_B=65536
# what /tmp may lose meanwhile while the run root is filled (other programs write there too)
readonly TMP_ROOM_SLACK_KB=16
# what the abort loop may leave changed: the daemon's fixed names, rc.common's lock, the guest
# half's own files
readonly CRASH_FILES_OK='/tmp/nmb-gs.*|/tmp/lock|/tmp/lock/procd_nmbd(crash)?\.lock|/tmp/nmb/nmbd(/(run\.json|starts\.json|ctl\.sock|crash\.txt|lastcrash\.txt|probe\.txt|\.probe\.txt\.[0-9]+\.[0-9a-f]{16}\.tmp))?'

# the package's fw4 rule file (brief RT-1043b5): its one rule line is what system:fw looks for
FW_RULE_FILE="$(dirname -- "${BASH_SOURCE[0]}")/files/etc/nmbd/fw4-ports.nft"
readonly FW_RULE_FILE
readonly LOG_LEN=512
# shellcheck source=tools/router/qemu-stop.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/qemu-stop.sh"
# shellcheck source=tools/router/qemu-rss.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/qemu-rss.sh"
# shellcheck source=tools/router/qemu-shour.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/qemu-shour.sh"
# shellcheck source=tools/router/qemu-probe.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/qemu-probe.sh"
# shellcheck source=tools/router/qemu-speed.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/qemu-speed.sh"
readonly STATUS_ROWS='^daemon: ok$
^sandbox: installed$
^gomaxprocs: 1$
^mem_limit_bytes: 5242880$'

# krow NAME: the value of the last 'NMB-K NAME value' row in out.
krow() {
	sed -n "s/^NMB-K $1 //p" <<<"$out" | sed -n '$p'
}

# srows N: the nmbd --status lines of call N in out.
srows() {
	sed -n "s/^NMB-S$1 //p" <<<"$out"
}

# skey N KEY: the value of KEY in status call N.
skey() {
	srows "$1" | sed -n "s/^$2: //p" | sed -n '$p'
}

# gs NAME ARGS...: runs the guest half with ARGS, the console lines in out. The mark carries a
# serial number: a mark seen before on the console would end the wait at once.
gs_seq=0
gs() {
	local name=$1
	shift
	gs_seq=$((gs_seq + 1))
	guest_out "gs-$name$gs_seq" "sh $GS $*"
}

send_gs() {
	local want got
	want=$(sha256sum -- "$gs_file" | cut -d' ' -f1)
	guest gs-send "head -c $gs_size $GS_DISK >$GS && sha256sum $GS" || return 1
	got=$(tr -d '\r' <"$log" | grep -oE "^[0-9a-f]{64}  $GS\$" | sed -n '$p' | cut -d' ' -f1)
	[ "$got" = "$want" ] || { echo "guest $GS sha256 '$got', expected $want"; return 1; }
}

# tries_ok NAME: the guest asked call NAME (status1, hour_3, ...) at most STATUS_TRIES times; a
# call asked again is printed, so a starved guest is seen in the output and never hidden. A daemon
# that does not answer at all is still no_answer after the last try and fails on its exit code.
tries_ok() {
	local n
	n=$(krow "$1_tries")
	{ [[ "$n" =~ ^[1-9][0-9]*$ ]] && [ "$n" -le "$STATUS_TRIES" ]; } ||
		{ echo "call $1: tries '${n:-none}' (1 to $STATUS_TRIES)"; return 1; }
	[ "$n" -eq 1 ] || echo "call $1: no_answer $((n - 1)) times, then asked again (try $n of $STATUS_TRIES; QEMU starvation)"
}

# status_ok N: the rows every healthy answer has, and exit code 0.
status_ok() {
	local row bad=0 rc
	tries_ok "status$1" || bad=1
	rc=$(krow "status$1_rc")
	[ "$rc" = 0 ] || { echo "nmbd --status (call $1) exit code '${rc:-none}'"; bad=1; }
	while IFS= read -r row; do
		srows "$1" | grep -qE -- "$row" || { echo "call $1: no status line /$row/"; bad=1; }
	done <<<"$STATUS_ROWS"
	return "$bad"
}

step_oom() {
	gs oom oom "$npid" || true
	local v
	v=$(krow oom)
	[ "$v" = "$WANT_OOM" ] || { echo "oom_score_adj '${v:-none}', expected $WANT_OOM"; return 1; }
	echo "oom_score_adj $v"
}

step_status() {
	local bad=0 u1 u2 s
	gs status status || true
	status_ok 1 || bad=1
	status_ok 2 || bad=1
	s=$(skey 1 starts)
	[ "$s" = 1 ] || { echo "starts '${s:-none}', expected 1"; bad=1; }
	u1=$(skey 1 uptime_s) u2=$(skey 2 uptime_s)
	{ [[ "$u1" =~ ^[0-9]+$ ]] && [[ "$u2" =~ ^[0-9]+$ ]] && [ "$u2" -gt "$u1" ]; } ||
		{ echo "uptime_s not growing: '${u1:-none}' then '${u2:-none}'"; bad=1; }
	# M-04b (brief M-04b D1, R2): the guest has no settings file, so the schedule of the speed tests
	# is off in the jailed daemon: it starts nothing by itself
	s=$(skey 1 speed_sched_state)
	[ "$s" = off ] || { echo "speed_sched_state '${s:-none}', expected off (no settings file)"; bad=1; }
	[ "$bad" -eq 1 ] || echo "status: ok twice, uptime_s $u1 -> $u2, speed_sched_state $s"
	return "$bad"
}

# tree_now [NAME]: sets tree to 'entries bytes' of the run folder.
tree_now() {
	gs "${1:-tree}" tree || true
	tree="$(krow tree_n) $(krow tree_b)"
}

# step_writes: the control run first, then the real one; only names under /tmp/nmb may differ.
step_writes() {
	local control real extra
	gs writes-control writes control || true
	control=$(sed -n 's/^NMB-W //p' <<<"$out")
	gs writes-real writes real || true
	real=$(sed -n 's/^NMB-W //p' <<<"$out")
	extra=$(comm -13 <(sort -u <<<"$control") <(sort -u <<<"$real") | grep -v '^/tmp/nmb\(/\|$\)' || true)
	printf 'changed: control %s, real %s names\n' "$(grep -c . <<<"$control" || true)" "$(grep -c . <<<"$real" || true)"
	[ -z "$extra" ] || { printf 'written outside /tmp/nmb:\n%s\n' "$extra"; return 1; }
	grep -q '^/tmp/nmb/nmbd/run.json$' <<<"$real" || { echo 'the real run changed no run.json (the list proves nothing)'; return 1; }
}

# after_ok: the daemon answered --status (call 1) and was gone after stop.
after_ok() {
	local bad=0
	status_ok 1 || bad=1
	[ "$(krow after_stop_pids)" = 0 ] || { echo "nmbd processes after stop: $(krow after_stop_pids)"; bad=1; }
	return "$bad"
}

step_etc_ro() {
	gs etc-ro ro || true
	local how
	how=$(krow ro_how)
	echo "read-only by: ${how:-none}"
	[ "$how" = root ] || [ "$how" = etc-bind ] || { echo 'nothing was made read-only'; return 1; }
	[ "$(krow ro_writable)" = no ] || { echo '/etc still writable'; return 1; }
	[ "$(krow ro_undone)" = yes ] || echo 'note: /etc not writable again after the step'
	after_ok
}

step_etc_full() {
	gs etc-full etcfull || true
	[ "$(krow etc_free)" = 0 ] || { echo "/etc/nmb not full: $(krow etc_free) kB free"; return 1; }
	after_ok
}

# step_tmp_full (RT-1043b4, B4-R8): the run root is the daemon's own tmpfs of RUN_SIZE_OPT, and a
# fill of it as root stops within RUN_MAX_B; started with it full: exit 0, no byte added (b1 <= b0), at most
# one process, the shell answers, --status answers degraded with run_write_failed; /tmp filled
# (bounded by RAM) while the daemon runs: --status still answers.
step_tmp_full() {
	local bad=0 b0 b1 mnt t0 t1
	gs tmp-full tmpfull || true
	mnt=$(krow run_mount)
	printf 'run root: %s, %s kB; filled by root with %s bytes, %s kB free\n' "${mnt:-not a mount}" "$(krow run_size)" \
		"$(krow fill_b)" "$(krow run_free)"
	printf 'start with the run root full: exit code %s; /tmp %s kB of %s kB RAM\n' \
		"$(krow start_rc)" "$(krow tmp_size)" "$(krow mem_total)"
	sed -n 's/^NMB-L //p' <<<"$out"
	b0=$(sed -n 's/^NMB-K tree_b //p' <<<"$out" | sed -n 1p)
	b1=$(sed -n 's/^NMB-K tree_b //p' <<<"$out" | sed -n 2p)
	echo "run root bytes $b0 -> $b1, entries $(sed -n 's/^NMB-K tree_n //p' <<<"$out" | tr '\n' ' ')"
	if [[ "$mnt" != "tmpfs "* ]] || [[ ",${mnt#tmpfs }," != *",$RUN_SIZE_OPT,"* ]]; then
		echo "the run root is not its own tmpfs of $RUN_SIZE_OPT"
		bad=1
	fi
	{ [[ "$(krow fill_b)" =~ ^[0-9]+$ ]] && [ "$(krow fill_b)" -le "$RUN_MAX_B" ]; } ||
		{ echo "the run root took $(krow fill_b) bytes (at most $RUN_MAX_B)"; bad=1; }
	[ -n "$(krow run_size)" ] ||
		{ echo "the step stopped before the fill: the run root is not its own tmpfs of $RUN_SIZE_OPT"; return 1; }
	echo "MemAvailable while the run root was filled: $(krow fill_mem0) -> $(krow fill_mem1) kB"
	# B4-R8: /tmp kept its room (another program may take a little of it meanwhile)
	t0=$(krow tmp_free0) t1=$(krow tmp_free1)
	echo "/tmp free while the run root was filled: $t0 -> $t1 kB"
	{ [[ "$t0" =~ ^[0-9]+$ ]] && [[ "$t1" =~ ^[0-9]+$ ]] && [ "$t1" -ge $((t0 - TMP_ROOM_SLACK_KB)) ]; } ||
		{ echo "/tmp lost room while the run root was filled: $t0 -> $t1 kB (slack $TMP_ROOM_SLACK_KB)"; bad=1; }
	[ "$(krow run_free)" = 0 ] || { echo 'the run root was not full'; bad=1; }
	# not more bytes: fewer is right (the daemon removes the run marker of the run before when it
	# cannot write its own, brief RT-1043b 3.7; seen in the first guest run of RT-1043b4)
	{ [[ "$b0" =~ ^[0-9]+$ ]] && [[ "$b1" =~ ^[0-9]+$ ]] && [ "$b1" -le "$b0" ]; } ||
		{ echo 'bytes were written with the run root full'; bad=1; }
	[ "$(krow start_rc)" = 0 ] || { echo "start exited $(krow start_rc)"; bad=1; }
	[ "$(krow full_pids)" -le 1 ] 2>/dev/null || { echo "nmbd processes: '$(krow full_pids)'"; bad=1; }
	srows 1 | grep -qx 'daemon: degraded' || { echo '--status did not answer degraded with the run root full'; bad=1; }
	srows 1 | grep -q '^errors: .*run_write_failed' || { echo 'no run_write_failed with the run root full'; bad=1; }
	echo "with the root full: $(srows 1 | grep -E '^(daemon|reason|errors):' | tr '\n' ' ')"
	echo "/tmp filled by $(krow tmp_filled_kb) kB under the running daemon, $(krow tmp_free_after) kB left"
	status_ok 2 || bad=1
	{ [ "$(krow alive)" = yes ] && [ "$(krow alive2)" = yes ]; } || { echo 'the shell did not answer'; bad=1; }
	return "$bad"
}

# loop_counts: starts (one ident nmbd[<ujail pid>] each) and lines of the NMB-L rows in out.
loop_counts() {
	starts=$(sed -n 's/^NMB-L .*nmbd\[\([0-9]*\)\].*/\1/p' <<<"$out" | sort -u | grep -c . || true)
	lines=$(grep -c '^NMB-L ' <<<"$out" || true)
}

# mem_kept: MemAvailable after the loop at most CRASH_MEM_SLACK_KB below the figure before.
mem_kept() {
	local m0 m1
	m0=$(krow mem0) m1=$(krow mem1)
	echo "MemAvailable $m0 -> $m1 kB"
	{ [[ "$m0" =~ ^[0-9]+$ ]] && [[ "$m1" =~ ^[0-9]+$ ]] && [ "$m1" -ge $((m0 - CRASH_MEM_SLACK_KB)) ]; } ||
		{ echo "MemAvailable fell: $m0 -> $m1 kB"; return 1; }
}

# settled ROW: the guest saw neither nmbd nor its ujail left before it read MemAvailable (RT-1043b5:
# the read 2 s after the stop came 1,048 kB low); the row is the seconds waited or "timeout"
settled() {
	local w
	w=$(krow "$1")
	echo "$1: ${w:-none} s until neither nmbd nor its ujail was left"
	[[ "$w" =~ ^[0-9]+$ ]] || { echo "$1: nmbd or its ujail still running when MemAvailable was read"; return 1; }
}

# step_crashloop (RT-1043b4, B4-R9): SIGABRT to every new daemon for CRASH_S seconds. At most
# CRASH_MAX_STARTS starts and CRASH_LINES_PER_START log lines per start; every line of nmbd is
# one of its JSON lines or one of ujail's (none of the runtime's text); one crash_trace line for
# each start after a crash; lastcrash.txt within CRASH_FILE_MAX bytes and starting with the
# runtime's SIGABRT line; only the daemon's fixed names changed; MemAvailable not falling.
step_crashloop() {
	local bad=0 starts lines files stack traces last logged
	# the guest's wait for this one command: the loop, the stops, two settles and their reads
	# (RT-1043b5: with --timeout 300 the runner gave up on it before its rows came)
	# shellcheck disable=SC2034 # read by guest (qemu-system.sh) through bash's dynamic scope
	local given=$timeout_s
	local timeout_s=$((CRASH_S + CRASH_STEP_EXTRA_S))
	# never shorter than --timeout (DIAG-1: a loaded PC slows the guest's clock)
	[ "$timeout_s" -ge "$given" ] || timeout_s=$given
	gs crashloop abort "$CRASH_S" || true
	loop_counts
	traces=$(grep -c '^NMB-L .*nmbd\[[0-9]*\]: {.*"event":"crash_trace"' <<<"$out" || true)
	stack=$(grep '^NMB-L .*nmbd\[[0-9]*\]: ' <<<"$out" | grep -vE 'nmbd\[[0-9]+\]: (\{.*\}|jail: .*)$' || true)
	last=$(krow last_b)
	files=$(sed -n 's/^NMB-W //p' <<<"$out" | grep -vxE "$CRASH_FILES_OK" || true)
	printf 'abort loop %s s: %s aborts, %s starts seen in the log, %s log lines, %s crash_trace lines\n' \
		"$CRASH_S" "$(krow aborts)" "$starts" "$lines" "$traces"
	echo "lastcrash.txt: ${last:-none} bytes, first line '$(krow last_head)'"
	grep '"event":"crash_trace"' <<<"$out" | sed -n '$s/^NMB-L //p'
	[ "$starts" -ge 2 ] || { echo 'fewer than two starts: no crash was followed by a start'; bad=1; }
	[ "$starts" -le "$CRASH_MAX_STARTS" ] || { echo "$starts starts (at most $CRASH_MAX_STARTS)"; bad=1; }
	[ "$lines" -le $((CRASH_LINES_PER_START * (starts + 1))) ] || { echo "$lines log lines (at most $CRASH_LINES_PER_START per start)"; bad=1; }
	[ -z "$stack" ] || { printf 'lines of nmbd that are neither its JSON nor ujail'"'"'s (the runtime'"'"'s text):\n%s\n' "$(head -5 <<<"$stack")"; bad=1; }
	# IMG-1 guest run 1: the loop can end right after procd started the last daemon, whose
	# "jail: exec-ing" line is read before any line of its own; that start had not yet written its
	# crash_trace (lastcrash.txt already held the new trace), so the rule counts the starts that
	# wrote a JSON line, and at most one start may be unlogged
	logged=$(sed -n 's/^NMB-L .*nmbd\[\([0-9]*\)\]: {.*/\1/p' <<<"$out" | sort -u | grep -c . || true)
	{ [ "$traces" -ge $((logged - 1)) ] && [ "$traces" -le "$starts" ] && [ "$logged" -ge $((starts - 1)) ]; } ||
		{ echo "$traces crash_trace lines for $starts starts, $logged of them logged (one per logged start after a crash)"; bad=1; }
	{ [[ "$last" =~ ^[0-9]+$ ]] && [ "$last" -gt 0 ] && [ "$last" -le "$CRASH_FILE_MAX" ]; } ||
		{ echo "lastcrash.txt: '${last:-none}' bytes (1 to $CRASH_FILE_MAX)"; bad=1; }
	[[ "$(krow last_head)" == SIGABRT* ]] || { echo 'lastcrash.txt does not start with the runtime'"'"'s SIGABRT line'; bad=1; }
	[ -z "$files" ] || { printf 'files changed during the loop:\n%s\n' "$files"; bad=1; }
	settled mem0_wait || bad=1
	settled mem1_wait || bad=1
	mem_kept || bad=1
	[ "$(krow alive)" = yes ] || { echo 'the console did not answer'; bad=1; }
	return "$bad"
}

# step_crashloop_early (B4-R10): the loop of brief RT-1043b section 9 as RT-1043b3 ran it, now
# the residual: a copy of the init script with a data limit the Go runtime cannot start under,
# CRASH_EARLY_S seconds. The runtime dies before nmbd's first statement, so its text still
# reaches the log; the old bound of CRASH_EARLY_LINES_PER_START lines per start holds; no file
# is written at all.
step_crashloop_early() {
	local bad=0 starts lines files
	gs crashloop-early crash "$CRASH_EARLY_S" || true
	[ "$(krow crash_diff)" = 1 ] || { echo "the copy differs in $(krow crash_diff) lines (expected the limits line only)"; bad=1; }
	loop_counts
	# rc.common's lock file of the copy's own start and stop (the same name every time; the writes
	# control run has it too) and the guest half's own files are not the loop's
	files=$(sed -n 's/^NMB-W //p' <<<"$out" | grep -vxE '/tmp/nmb-gs.*|/tmp/lock|/tmp/lock/procd_nmbdcrash\.lock' || true)
	printf 'early crash loop %s s: %s starts seen in the log, %s log lines\n' "$CRASH_EARLY_S" "$starts" "$lines"
	[ "$starts" -ge 1 ] || { echo 'no start seen in the log: the loop cannot be counted'; bad=1; }
	[ "$starts" -le "$CRASH_EARLY_MAX_STARTS" ] || { echo "$starts starts (at most $CRASH_EARLY_MAX_STARTS)"; bad=1; }
	[ "$lines" -le $((CRASH_EARLY_LINES_PER_START * (starts + 1))) ] || { echo "$lines log lines"; bad=1; }
	mem_kept || bad=1
	[ -z "$files" ] || { printf 'files changed during the loop:\n%s\n' "$files"; bad=1; }
	[ "$(krow alive)" = yes ] || { echo 'the console did not answer'; bad=1; }
	return "$bad"
}

step_ssh() {
	local s b bad=0
	gs ssh ssh || true
	for s in running stopped crashloop sigstop removed; do
		b=$(krow "ssh_$s")
		echo "ssh banner, nmbd $s: ${b:-none}"
		[[ "$b" == SSH-* ]] || bad=1
	done
	return "$bad"
}

# step_boot_order: S99nmbd, dropbear and network start earlier; the init script's text has no loop,
# sleep, network call or wait.
step_boot_order() {
	local n d w bad=0
	gs boot-order bootorder || true
	d=$(sed -n 's/^NMB-K rc S\([0-9]*\)dropbear$/\1/p' <<<"$out")
	w=$(sed -n 's/^NMB-K rc S\([0-9]*\)network$/\1/p' <<<"$out")
	n=$(sed -n 's/^NMB-K rc S\([0-9]*\)nmbd$/\1/p' <<<"$out")
	echo "start numbers: dropbear ${d:-none}, network ${w:-none}, nmbd ${n:-none}"
	[ "$n" = 99 ] || { echo 'no /etc/rc.d/S99nmbd'; bad=1; }
	{ [ -n "$d" ] && [ "$((10#$d))" -lt 99 ] && [ -n "$w" ] && [ "$((10#$w))" -lt 99 ]; } || bad=1
	init_text_ok "$init" || bad=1
	return "$bad"
}

# init_text_ok FILE: no loop, sleep, wait or network tool in the init script (comments aside).
init_text_ok() {
	local hit
	hit=$(sed 's/#.*//' -- "$1" | grep -nwE 'while|until|for|sleep|wait|wget|uclient-fetch|nc|ping|ntpd|ubus' || true)
	[ -z "$hit" ] || { printf 'init script may hold up the boot:\n%s\n' "$hit"; return 1; }
}

# step_log: every nmbd JSON line in logread ends whole ('}'); a line of LOG_LEN bytes from a procd
# instance arrives whole (U-B4).
step_log() {
	local bad=0 lines cut sent got
	gs log log "$LOG_LEN" || true
	# the daemon's own lines (a JSON object each); the Go runtime's stack lines of the crash loop
	# (stderr, 'runtime.throw({0x23a4da, 0x18})') are not the daemon's log and are not judged here
	lines=$(sed -n 's/^NMB-L //p' <<<"$out" | grep -o 'nmbd\[[0-9]*\]: {.*' || true)
	cut=$(grep -vc '}$' <<<"$lines" || true)
	sent=$(krow len_sent) got=$(krow len_got)
	printf 'nmbd lines in logread: %s, not ending in }: %s; procd line of %s bytes arrived with %s\n' \
		"$(grep -c . <<<"$lines" || true)" "$cut" "$sent" "${got:-none}"
	[ "$cut" -eq 0 ] || bad=1
	[ "$got" = "$sent" ] || { echo "a $sent-byte line was cut to ${got:-0}"; bad=1; }
	echo 'masking of a planted secret on this path: not run (no outside input reaches a daemon log line)'
	return "$bad"
}

# fw_place: reads chain input as nft lists it (stdin) and prints "placed" when every rule line of
# FW_RULE_FILE is in it exactly once, after the loopback accept and before the established accept
# and every zone jump (fw4's chain-prepend place); else what is wrong
fw_place() {
	local rules
	rules=$(grep -v '^[[:space:]]*#' -- "$FW_RULE_FILE" | grep .)
	awk -v rules="$rules" '
		BEGIN { want = split(rules, r, "\n"); for (i = 1; i <= want; i++) mine[r[i]] = 1 }
		{ line = $0; sub(/^[ \t]+/, "", line); sub(/[ \t]+$/, "", line) }
		line == "iifname \"lo\" accept" || line ~ /^iifname "lo" accept comment / { lo = 1 }
		line ~ /^ct state established,related accept/ { est = 1 }
		line ~ / jump input_[a-z0-9_]+( |$)/ { jump = 1 }
		line in mine { seen[line]++; if (!lo || est || jump) bad = 1; next }
		index(line, "nmbd-ports") { other++ }
		END {
			for (l in mine) if (seen[l] != 1) { print "a rule is in chain input " seen[l] + 0 " times"; exit }
			if (bad) print "a rule is not between the loopback accept and the established accept"
			else if (other) print "another line names nmbd-ports"
			else print "placed"
		}'
}

# fw_include (B5-R11): fw4 restart exits 0, and chain input of what it loaded holds the package's
# rule at its place (fw_place)
fw_include() {
	local rc=0 placed
	guest_out fw 'fw4 restart && nft list chain inet fw4 input' || rc=$?
	[ "$rc" -eq 0 ] || { echo "fw4 restart or nft list ended with $rc"; return 1; }
	placed=$(sed -n '/^table inet fw4 {$/,/^}$/p' <<<"$out" | fw_place)
	echo "the package's rule in chain input: $placed"
	[ "$placed" = placed ]
}

# daemon_steps: after system:procd, in the order the counters need (starts 1, then 8 after the kills).
daemon_steps() {
	local tree tree0 pid0 ok=0
	run_step system:gs send_gs || return 0
	run_step system:jail jail_rows || ok=1
	result system:daemon-start "$ok"
	run_step system:limits limit_rows || true
	run_step system:oom step_oom || true
	# early, as in RT-1043c2's order. Every run before RT-1043b5 saw exit 1 with no output: the
	# package had no fw4 include for the grep to find
	run_step system:fw fw_include || true
	run_step system:status step_status || true
	run_step system:probe step_probe || true
	# before the speed test, which gives the guest a route when the PC's NIC is attached
	run_step system:outage step_outage || true
	run_step system:speedtest step_speedtest || true
	tree_now
	tree0=$tree pid0=$npid
	echo "run folder after the first start: $tree0 (entries bytes)"
	if [ "$hour" -eq 1 ]; then
		run_step system:clock-again guest_clock || true
		run_step system:hour step_hour || true
		return 0
	fi
	if [ "$shour" -eq 1 ]; then
		run_step system:clock-again guest_clock || true
		run_step system:status-hour step_status_hour || true
		return 0
	fi
	if run_step system:respawn respawn_kills; then run_step system:respawn-counts step_counts || true; fi
	run_step system:stop step_stop || true
	# the guest's clock once more (DIAG-1 round 2): it ran away after the boot as well as before
	run_step system:clock-again guest_clock || true
	run_step system:rss step_rss5 || true
	run_step system:writes step_writes || true
	run_step system:etc-ro step_etc_ro || true
	run_step system:etc-full step_etc_full || true
	run_step system:tmp-full step_tmp_full || true
	run_step system:crashloop step_crashloop || true
	run_step system:crashloop-early step_crashloop_early || true
	run_step system:ssh step_ssh || true
	run_step system:boot-order step_boot_order || true
	run_step system:log step_log || true
	# brief RT-1043a3's last guest step, on the real daemon (B-R42); it leaves the daemon stopped
	run_step system:user-clash user_clash || true
}
