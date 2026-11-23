# shellcheck shell=bash
# shellcheck disable=SC2154 # out: set by qemu-system.sh; krow and gs: qemu-daemon.sh's
# The PC half of system:status-hour (package RT-1043b6, brief docs/briefs/RT-1043b6.md), sourced
# by qemu-daemon.sh: one nmbd --status --json a minute for an hour, and the RssAnon rules.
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

# max_rows NAME FROM TO: the highest value of rows NAME_FROM .. NAME_TO, or nothing when one is
# missing or not a number.
max_rows() {
	local i v m=''
	for i in $(seq "$2" "$3"); do
		v=$(krow "$1_$i")
		[[ "$v" =~ ^[0-9]+$ ]] || return 0
		{ [ -n "$m" ] && [ "$v" -le "$m" ]; } || m=$v
	done
	echo "$m"
}

step_status_hour() {
	local i rc first top early late bad=0
	gs shour statushour "$SH_ROUNDS" "$SH_PERIOD_S" || true
	for i in $(seq "$SH_ROUNDS"); do
		rc=$(krow "shour_rc_$i")
		echo "round $i: --status --json $rc, RssAnon $(krow "RssAnon_$i") kB, VmRSS $(krow "VmRSS_$i") kB, VmHWM $(krow "VmHWM_$i") kB, go_heap_kb $(krow "heap_$i"), pid $(krow "pid_$i")"
		[ "$rc" = 0 ] || bad=1
	done
	[ "$(sed -n 's/^NMB-K pid_[0-9]* //p' <<<"$out" | sort -u | grep -c .)" -eq 1 ] || { echo 'the PID changed'; bad=1; }
	first=$(krow RssAnon_1) top=$(max_rows RssAnon 1 "$SH_ROUNDS")
	early=$(max_rows RssAnon $((SH_ROUNDS / 3 + 1)) $((SH_ROUNDS * 2 / 3)))
	late=$(max_rows RssAnon $((SH_ROUNDS * 2 / 3 + 1)) "$SH_ROUNDS")
	if ! [[ "$first" =~ ^[0-9]+$ ]] || [ -z "$top" ] || [ -z "$early" ] || [ -z "$late" ]; then
		echo 'an RssAnon figure is missing'
		return 1
	fi
	echo "these rules see a leak over about 12.8 kB per call only; the leak proof is TestStatusCallsLeaveNoHeap (B6-R1)"
	echo "RssAnon: first $first kB, highest $top kB, highest of rounds $((SH_ROUNDS / 3 + 1))-$((SH_ROUNDS * 2 / 3)) $early kB, of the last third $late kB"
	[ "$top" -le $((first + SH_GROWTH_KB)) ] || { echo "RssAnon rose by more than $SH_GROWTH_KB kB"; bad=1; }
	[ "$late" -le $((early + SH_FLAT_KB)) ] || { echo "RssAnon still rising in the last third (more than +$SH_FLAT_KB kB)"; bad=1; }
	return "$bad"
}
