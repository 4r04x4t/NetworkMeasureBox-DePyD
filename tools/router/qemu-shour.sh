# shellcheck shell=bash
# shellcheck disable=SC2154 # out: set by qemu-system.sh; krow and gs: qemu-daemon.sh's
# The PC half of system:status-hour (package RT-1043b6, brief docs/briefs/RT-1043b6.md), sourced
# by qemu-daemon.sh: one nmbd --status --json a minute for an hour, and the memory rules (on RssAnon
# until DIAG-1; now on the daemon's own memory, own_kb, as system:rss judges it).
set -euo pipefail
# RT-1043b6: one status call a minute for an hour. The heap may fill to the Go runtime's minimum goal
# at GOGC 50 (2 MiB) before a collection must run, and the scavenger keeps 10 % over the goal: 2,304
# kB over the first figure. Each 20 rounds hold at least one collection (the device's RssAnon fell
# after 10 minutes; the runtime forces one every 2 minutes), so the highest figure of rounds 21-40 and
# that of rounds 41-60 are peaks of the same saw tooth: a leak of more than 12.8 kB a call (SH_FLAT_KB
# over 20 calls) raises the second by more than SH_FLAT_KB. A smaller leak passes this step (the
# self-test's shour-leak12-ok shows it); the leak proof is TestStatusCallsLeaveNoHeap (B6-R1). A saw
# tooth slower than one collection in 20 rounds would fail the second rule without a leak.
readonly SH_ROUNDS=60
readonly SH_PERIOD_S=60
readonly SH_GROWTH_KB=2304
readonly SH_FLAT_KB=256

# max_own FROM TO: the highest own figure of rounds FROM .. TO, or nothing when one is missing.
max_own() {
	local i m=''
	for i in $(seq "$1" "$2"); do
		[[ "${own[$i]:-}" =~ ^[0-9]+$ ]] || return 0
		{ [ -n "$m" ] && [ "${own[$i]}" -le "$m" ]; } || m=${own[$i]}
	done
	echo "$m"
}

# step_status_hour: the rules are on the daemon's own memory (own_kb of qemu-daemon.sh, as
# system:rss judges it; DIAG-1): RssAnon plus the RssShmem that is not the binary's. On the
# device it is RssAnon plus RssShmem; on the malta guest the binary's pages are taken out.
step_status_hour() {
	local i rc first top early late anon shm exe fs bad=0
	local -a own=()
	gs shour statushour "$SH_ROUNDS" "$SH_PERIOD_S" || true
	exe=$(krow exe_kb) fs=$(krow exe_fs)
	{ [[ "$exe" =~ ^[0-9]+$ ]] && [[ "$fs" =~ ^[a-z0-9]+$ ]]; } || { echo "no size or file system of the binary: '$exe' '$fs'"; return 1; }
	for i in $(seq "$SH_ROUNDS"); do
		rc=$(krow "shour_rc_$i") anon=$(krow "RssAnon_$i") shm=$(krow "RssShmem_$i")
		own[i]=''
		if [[ "$anon" =~ ^[0-9]+$ ]] && [[ "$shm" =~ ^[0-9]+$ ]]; then own[i]=$(own_kb "$anon" "$shm" "$exe" "$fs"); fi
		echo "round $i: --status --json $rc, own ${own[i]:-none} kB (RssAnon ${anon:-none}, RssShmem ${shm:-none}), VmRSS $(krow "VmRSS_$i") kB, VmHWM $(krow "VmHWM_$i") kB, go_heap_kb $(krow "heap_$i"), pid $(krow "pid_$i")"
		[ "$rc" = 0 ] || bad=1
		tries_ok "shour_$i" || bad=1
	done
	[ "$(sed -n 's/^NMB-K pid_[0-9]* //p' <<<"$out" | sort -u | grep -c .)" -eq 1 ] || { echo 'the PID changed'; bad=1; }
	first=${own[1]} top=$(max_own 1 "$SH_ROUNDS")
	early=$(max_own $((SH_ROUNDS / 3 + 1)) $((SH_ROUNDS * 2 / 3)))
	late=$(max_own $((SH_ROUNDS * 2 / 3 + 1)) "$SH_ROUNDS")
	if ! [[ "$first" =~ ^[0-9]+$ ]] || [ -z "$top" ] || [ -z "$early" ] || [ -z "$late" ]; then
		echo 'an own memory figure is missing'
		return 1
	fi
	echo "these rules see a leak over about 12.8 kB per call only; the leak proof is TestStatusCallsLeaveNoHeap (B6-R1)"
	echo "own memory: first $first kB, highest $top kB, highest of rounds $((SH_ROUNDS / 3 + 1))-$((SH_ROUNDS * 2 / 3)) $early kB, of the last third $late kB"
	[ "$top" -le $((first + SH_GROWTH_KB)) ] || { echo "own memory rose by more than $SH_GROWTH_KB kB"; bad=1; }
	[ "$late" -le $((early + SH_FLAT_KB)) ] || { echo "own memory still rising in the last third (more than +$SH_FLAT_KB kB)"; bad=1; }
	return "$bad"
}
