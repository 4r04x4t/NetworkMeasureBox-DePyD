# shellcheck shell=bash
# shellcheck disable=SC2154 # out: set by qemu-system.sh; gs, krow, skey: qemu-daemon.sh's
# system:probe (package M-01) and system:outage (package M-02a) of the daemon steps, sourced by
# qemu-daemon.sh.
set -euo pipefail
# M-01: the probe step waits two minutes and a bit, so that at least one whole minute is finished
readonly PROBE_WAIT_S=130
readonly PROBE_TARGETS=4
readonly PROBE_HEADER='#nmb-probe-minutes/2'

# step_probe (M-01): the daemon measures. Lost minutes count as measured too: what the guest's user
# network answers is not this step's question; the lines are printed for the notes.
step_probe() {
	local bad=0 r lines p1
	gs probe probe "$PROBE_WAIT_S" || true
	r=$(krow pingrange)
	[ "$r" = '372 372' ] || { echo "net.ipv4.ping_group_range '${r:-none}', expected '372 372'"; bad=1; }
	[ "$(krow probe_header)" = "$PROBE_HEADER" ] || { echo "probe.txt header '$(krow probe_header)'"; bad=1; }
	lines=$(krow probe_lines)
	{ [[ "$lines" =~ ^[0-9]+$ ]] && [ "$lines" -ge $((PROBE_TARGETS + 1)) ]; } || { echo "probe.txt has '${lines:-none}' lines, want at least $((PROBE_TARGETS + 1))"; bad=1; }
	tries_ok status1 || bad=1
	[ "$(skey 1 probe)" = ok ] || { echo "status probe '$(skey 1 probe)', expected ok"; bad=1; }
	p1=$(skey 1 probe_1)
	[[ "$p1" =~ ^[0-9.]+\ sent\ [1-9][0-9]*\ lost\ [0-9]+ ]] || { echo "status probe_1 '${p1:-none}'"; bad=1; }
	sed -n 's/^NMB-P /probe minute: /p' <<<"$out"
	[ "$bad" -eq 1 ] || echo "probe: ok, $lines lines in probe.txt, probe_1: $p1"
	return "$bad"
}

# step_outage (M-02a, KF-0025): the guest has no default route, so every ping is refused by its
# network (unsendable) and, lost for more than 15 s, must have opened an outage: the status says
# line down with an outage_current of cause all_targets_lost and no loss by timeout, nmbd --outages
# exits 0 and prints the open outage (a row without end_ts), and the log has its outage_start line.
# A guest that has a default route shows what its line does: the rows are printed and judged only
# for being an answer (no outage is demanded of a line that may answer).
step_outage() {
	local bad=0 route line cur rows open
	gs outage outage || true
	route=$(krow outage_route)
	tries_ok status1 || bad=1
	line=$(skey 1 line) cur=$(skey 1 outage_current)
	rows=$(sed -n 's/^NMB-O //p' <<<"$out")
	open=$(grep -c '^{"start_ts":[0-9]*,"cause":"all_targets_lost"' <<<"$rows" || true)
	sed -n 's/^NMB-O /outage row: /p; s/^NMB-L .*nmbd\[[0-9]*\]: /outage log: /p' <<<"$out"
	echo "line: ${line:-none}; outage_current: ${cur:-none}; outage_store: $(skey 1 outage_store); default route: ${route:-none}"
	[ "$(krow outages_rc)" = 0 ] || { echo "nmbd --outages exit '$(krow outages_rc)'"; bad=1; }
	[[ "$line" =~ ^(up|losing|down|unknown)$ ]] || { echo "status line '${line:-none}'"; bad=1; }
	if [ -n "$route" ]; then
		echo 'the guest has a default route: no outage is demanded'
		return "$bad"
	fi
	[ "$line" = down ] || { echo "status line '${line:-none}', expected down (no route: every ping unsendable)"; bad=1; }
	[[ "$cur" =~ ^[0-9T:Z-]+\ all_targets_lost\ lost_timeout\ 0\ lost_unsendable\ [1-9][0-9]*$ ]] ||
		{ echo "status outage_current '${cur:-none}'"; bad=1; }
	{ [ "$open" -eq 1 ] && ! grep -q '"end_ts"' <<<"$(sed -n '$p' <<<"$rows")"; } ||
		{ echo "nmbd --outages does not end with the open outage ($open open rows)"; bad=1; }
	grep -q '^NMB-L .*"level":"crit".*"event":"outage_start"' <<<"$out" || { echo 'no outage_start line in the log'; bad=1; }
	[ "$bad" -eq 1 ] || echo "outage: ok, open since the start with no route ($cur)"
	return "$bad"
}
