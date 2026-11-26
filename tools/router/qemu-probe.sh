# shellcheck shell=bash
# shellcheck disable=SC2154 # out: set by qemu-system.sh; gs, krow, skey: qemu-daemon.sh's
# system:probe of the daemon steps (package M-01), sourced by qemu-daemon.sh.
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
