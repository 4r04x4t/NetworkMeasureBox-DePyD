# shellcheck shell=bash
# shellcheck disable=SC2154 # out: set by qemu-system.sh; krow and gs: qemu-daemon.sh's
# PC half of system:speedtest (package M-04a, brief M-04a R4, R7), sourced by qemu-daemon.sh: a
# person's iPerf3 test through the running daemon in the guest, judged on the rows of
# guest-steps.sh (speedtest): nmbd --speedtest as root against the iperf3 server the PC forwards
# (NMB_QEMU_IPERF_PORT) or, without it, against the forward's address with no route: one row printed
# and stored (nmbd --results exit 0, the same id), with status ok and a download rate, or, without
# the PC's server, a stored row that is not ok and carries a reason code.
set -euo pipefail
# The PC's end of the guest's one network forward (qemu-system.sh NMB_QEMU_IPERF_PORT, M-04a).
readonly IPERF_FWD_HOST=10.0.2.100
readonly SPEED_ROW_RE='"status":"(ok|error|skipped_busy)"'

# step_speedtest: a person's speed test through the running daemon (brief M-04a R4, R7).
step_speedtest() {
	local port=${NMB_QEMU_IPERF_PORT:-5201} net='' line id res bad=0 rc
	[ -z "${NMB_QEMU_IPERF_PORT:-}" ] || net=net
	gs speedtest speedtest "$IPERF_FWD_HOST" "$port" $net || true
	echo "guest default route: '$(krow speed_route)' (address: '$(krow speed_addr)', route: '$(krow speed_gw)')"
	line=$(sed -n 's/^NMB-T //p' <<<"$out" | grep -E "$SPEED_ROW_RE" | sed -n '$p')
	[ -n "$line" ] || { printf 'no row from nmbd --speedtest:\n%s\n' "$(grep '^NMB-T ' <<<"$out")"; return 1; }
	echo "speedtest row: $line"
	id=$(sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p' <<<"$line")
	rc=$(krow speed_rc)
	[ "$(krow results_rc)" = 0 ] || { echo "nmbd --results exit '$(krow results_rc)'"; bad=1; }
	res=$(sed -n 's/^NMB-R //p' <<<"$out" | grep -F "\"id\":$id," | sed -n '$p')
	{ [ -n "$id" ] && [ -n "$res" ]; } || { echo "row ${id:-none} not in nmbd --results"; bad=1; }
	if [ -n "$net" ]; then
		{ [ "$rc" = 0 ] && grep -q '"status":"ok"' <<<"$line" && grep -qE '"down_bps":[1-9]' <<<"$line"; } ||
			{ echo "with the PC's server: exit '$rc', not an ok row with a download rate"; bad=1; }
	else
		{ [ "$rc" = 1 ] && ! grep -q '"status":"ok"' <<<"$line" && grep -qE '"reason_code":"[a-z_]+"' <<<"$line"; } ||
			{ echo "without a server: exit '$rc', not a stored row with a reason code"; bad=1; }
	fi
	[ "$bad" -eq 1 ] || echo "results row: $res"
	return "$bad"
}

