# shellcheck shell=bash
# shellcheck disable=SC2154 # out, tree, tree0, pid0: set by qemu-system.sh and daemon_steps; krow, skey, gs, tries_ok, tree_now: qemu-daemon.sh's
# The PC half of system:respawn-counts and system:stop, sourced by qemu-daemon.sh (split from it by
# package DIAG-1, which made the stop print its evidence and the counts rule PID-width proof).
set -euo pipefail
# step_counts: after the seven kills of system:respawn (starts 8, unclean 7; no growth). The
# folder holds the same entries and the same bytes but for the PID's digits, which run.json and
# starts.json both carry (DIAG-1: the third guest run's PID went from 4 to 5 digits, +2 bytes).
step_counts() {
	local bad=0 s u n0 b0 p1 want
	tree_now counts-tree
	gs counts status || true
	tries_ok status1 || bad=1
	p1=$(skey 1 pid) n0=${tree0% *} b0=${tree0#* }
	if [[ "$p1" =~ ^[0-9]+$ ]] && [[ "$pid0" =~ ^[0-9]+$ ]]; then
		want="$n0 $((b0 + 2 * (${#p1} - ${#pid0})))"
		[ "$tree" = "$want" ] || { echo "run folder '$tree' after the kills, '$tree0' after the first start (PID $pid0 -> $p1: '$want' expected)"; bad=1; }
	else
		echo "no PID to compare the run folder by: first '${pid0:-none}', now '${p1:-none}'"
		bad=1
	fi
	s=$(skey 1 starts) u=$(skey 1 unclean)
	[ "$s" = 8 ] || { echo "starts '${s:-none}', expected 8"; bad=1; }
	[ "$u" = 7 ] || { echo "unclean '${u:-none}', expected 7"; bad=1; }
	[ "$bad" -eq 1 ] || echo "starts 8, unclean 7, run folder $tree (entries bytes) unchanged"
	return "$bad"
}

step_stop() {
	local bad=0 g r
	gs stop stop || true
	g=$(krow gone_s)
	# the evidence of the stop (DIAG-1, G1): its log lines, the marker, the folder, the crash files
	sed -n 's/^NMB-L //p; s/^NMB-F /folder: /p; s/^NMB-C /crash: /p' <<<"$out"
	{ [[ "$g" =~ ^[0-9]+$ ]] && [ "$g" -le "$STOP_MAX_S" ]; } || { echo "pid gone after '${g:-?}' s (at most $STOP_MAX_S)"; bad=1; }
	grep -q '^NMB-L .*"component_stop"' <<<"$out" || { echo 'no component_stop line in logread'; bad=1; }
	r=$(krow run_json)
	grep -qE '"stop": ?"clean"' <<<"$r" || { echo "run.json without stop clean: $r"; bad=1; }
	tries_ok status1 || bad=1
	[ "$(skey 1 last_restart)" = clean ] || { echo "last_restart '$(skey 1 last_restart)', expected clean"; bad=1; }
	[ "$bad" -eq 1 ] || echo "stopped in $g s, run.json clean, last_restart clean"
	return "$bad"
}
