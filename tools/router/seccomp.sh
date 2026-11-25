#!/usr/bin/env bash
# router:seccomp-trace and router:seccomp-drift of tools/router/build.sh (packages RT-1043a3-2,
# RT-1043b1, RT-1043b2; brief RT-1043a3 5.3, brief RT-1043b 5.4, 6.2).
#   trace NMBD  runs nmbd --help and --version, jailprobe --once, jailprobe --once --net (SPD-1:
#               the speed engines' sockets on loopback), daemonprobe --once twice (the
#               router daemon's body) and daemonprobe --status (the daemon serving its control
#               socket and the status client asking it) and daemonprobe --probe (the daemon with its
#               ICMP probe on the loopback address, M-01) under qemu-mips-static -strace, and
#               scans the system call sites of the three linked programs (seccompgen scan).
#               daemonprobe is built with the tag nmbprobe, which alone has a way into the daemon
#               body without the proof of the filter; its tests in that build run here, on the PC.
#   drift       seccompgen check (allow list = trace after the first seccomp call, generated file
#               up to date), runtime (runtime group = the toolchain's SYS_ names), justify (every
#               allowed call has its source), linked (no linked call the filter refuses but the
#               reviewed ones), on the files of the last trace.
# Usage: tools/router/seccomp.sh trace NMBD | drift   (run from the repository root by
#        tools/router/build.sh, which exports the build target, the result folder NMB_GATE_OUT
#        and NMB_GATE_JOBS, and gives PROBE_TAGS and PROBE_TESTS for trace).   Exit: 0 or 1.
set -euo pipefail

readonly OUT=${NMB_GATE_OUT:?the result folder of tools/router/build.sh}
: "${NMB_GATE_JOBS:?}"

# step_seccomp_trace (RT-1043a3 5.3): the traces the drift step compares the allow list with.
# qemu-user answers seccomp with ENOSYS, so the program runs on unfiltered; the trace after the
# first seccomp line is its own path. -D keeps the trace apart from the program's output.
step_seccomp_trace() {
	local probe="$OUT/router-jailprobe" dprobe="$OUT/router-daemonprobe" run
	go build -p "$NMB_GATE_JOBS" -tags router -trimpath -ldflags='-s -w' -o "$probe" ./tools/router/jailprobe
	# The helper's build: vet and its own tests on the PC (the gate's other steps do not set
	# the tag), then the mips build that is traced.
	env -u GOOS -u GOARCH -u GOMIPS go vet -tags "$PROBE_TAGS" ./tools/router/daemonprobe ./internal/routerd
	env -u GOOS -u GOARCH -u GOMIPS go test -p "$NMB_GATE_JOBS" -count=1 -tags "$PROBE_TAGS" -run "$PROBE_TESTS" ./tools/router/daemonprobe ./internal/routerd
	go build -p "$NMB_GATE_JOBS" -tags "$PROBE_TAGS" -trimpath -ldflags='-s -w' -o "$dprobe" ./tools/router/daemonprobe
	for run in help:--help version:--version; do
		qemu-mips-static -strace -D "$OUT/seccomp-trace-${run%%:*}.log" "$NMBD" "${run#*:}" >/dev/null
	done
	qemu-mips-static -strace -D "$OUT/seccomp-trace-probe.log" "$probe" --once
	trace_net "$probe"
	trace_daemon "$dprobe"
	wc -l -- "$OUT"/seccomp-trace-*.log
	step_seccomp_scan "$probe" "$dprobe"
}

# trace_net JAILPROBE (SPD-1, brief SPD-1 R4, D3): the speed engines' sockets, made through
# internal/netx on loopback with the link pinned to lo. A run that does not end with its
# "net ok" line did not make them all and fails; the failure shows the probe's exit code and
# its output (FIX-netxdl: a bare out=$(...) under set -e ended the step before either was printed).
trace_net() {
	local out rc=0
	out=$(qemu-mips-static -strace -D "$OUT/seccomp-trace-net.log" "$1" --once --net) || rc=$?
	[ "$rc" -eq 0 ] || { printf 'jailprobe --once --net exited %s:\n%s\n' "$rc" "$out"; return 1; }
	grep -qx 'jailprobe: net ok' <<<"$out" || { printf 'jailprobe --net did not make its sockets:\n%s\n' "$out"; return 1; }
}

# trace_daemon DAEMONPROBE (RT-1043b1, brief RT-1043b 6.2): the router daemon's body, which nmbd
# refuses to run under qemu-user. Two runs on one run root (folder nmbd, mode 0750): a first
# start, then one that reads the first's markers and sweeps a planted temporary file. A run
# without a component_stop line and a clean run marker is not the daemon's path and fails.
# Then a third run (RT-1043b2): the daemon with its control socket and the status client
# against it, with the machine's own boot source (trace_status).
trace_daemon() {
	local root n out rc=0
	root=$(mktemp -d)
	# shellcheck disable=SC2064 # the folder of this call
	trap "rm -rf -- '$root'" RETURN
	mkdir -m 0750 -- "$root/nmbd"
	chmod 0750 -- "$root/nmbd"
	for n in 1 2; do
		[ "$n" -eq 1 ] || : >"$root/nmbd/.run.json.1.0123456789abcdef.tmp"
		out=$(qemu-mips-static -strace -D "$OUT/seccomp-trace-daemon$n.log" "$1" --run-root "$root" --uid "$(id -u)" --once) || rc=$?
		[ "$rc" -eq 0 ] || { printf 'daemonprobe run %s exited %s:\n%s\n' "$n" "$rc" "$out"; return 1; }
		grep -q '"event":"component_stop"' <<<"$out" || { printf 'daemonprobe run %s did not stop cleanly:\n%s\n' "$n" "$out"; return 1; }
		grep -q '"stop":"clean"' -- "$root/nmbd/run.json" || { echo "daemonprobe run $n left no clean run marker"; return 1; }
		[ ! -e "$root/nmbd/.run.json.1.0123456789abcdef.tmp" ] || { echo 'the planted temporary file was not swept'; return 1; }
	done
	trace_status "$1" "$root" || return 1
	trace_probe "$1" "$root" || return 1
	printf 'daemonprobe: four runs, entries: %s\n' "$(cd -- "$root/nmbd" && echo *)"
}

# trace_probe DAEMONPROBE ROOT (M-01): the daemon with its ICMP probe, pinging the loopback address
# over the datagram ICMP socket for a few seconds, then a clean stop. It runs in a user and
# network namespace of its own (unshare, the caller mapped to uid 0 there) whose
# net.ipv4.ping_group_range is set to "0 0" and whose lo is up: the gate's own environment may
# have no datagram ICMP for the caller's group (a fresh namespace has the range off), and the
# PC's range is never touched. The run must show the socket open, and the trace sendto, recvmsg
# and setsockopt; a run whose probe had no socket is not the probe's path and fails.
trace_probe() {
	local out want rc=0
	# shellcheck disable=SC2016 # expanded by the inner sh
	out=$(unshare --user --map-root-user --net sh -c 'echo "0 0" >/proc/sys/net/ipv4/ping_group_range && ip link set lo up && exec "$@"' sh \
		qemu-mips-static -strace -D "$OUT/seccomp-trace-daemon4.log" "$1" --run-root "$2" --uid 0 --probe) || rc=$?
	[ "$rc" -eq 0 ] || { printf 'daemonprobe --probe exited %s:\n%s\n' "$rc" "$out"; return 1; }
	for want in '"event":"probe_start"' '"event":"probe_socket_open"' '"event":"component_stop"'; do
		grep -qF -- "$want" <<<"$out" || { printf 'daemonprobe --probe: no %s in:\n%s\n' "$want" "$out"; return 1; }
	done
	# qemu's -strace may glue one thread's call to the end of another's unfinished line
	# ("nanosleep(...)1608146 setsockopt(...)"), as seccompgen's callsInLine allows; so the call is
	# looked for anywhere in a line, as "<pid> NAME(", not only at the line start.
	for want in sendto recvmsg setsockopt; do
		grep -qE "(^|[^0-9])[0-9]+ $want\(" -- "$OUT/seccomp-trace-daemon4.log" || { echo "daemonprobe --probe: no $want in its trace"; return 1; }
	done
}

# trace_status DAEMONPROBE ROOT (RT-1043b2, brief RT-1043b 5.2, 6.2): the daemon serves its
# control socket and the status client asks it, plain and as JSON, in one traced process. The
# run must show the whole path: the socket made (0660), a known record in the state ok with
# the boot id of this machine in it, and the clean stop. Anything less is not the status path
# and fails, so that the trace cannot be that of a run that never served.
trace_status() {
	local out mode want
	# SPD-1 round 2 (F8): the speed foundation too, on a folder of the run (settings, a stick whose
	# ring rotates, usage), and the results client after the status client.
	# M-04a (brief M-04a R15): and a person's iPerf3 test through the daemon's runner against a
	# local iperf3 3.16 server (the gate PC's, as M-09a's interop test), download and upload, so
	# that the engine's calls (getrusage, TCP_INFO) are in the trace.
	local port spid rc=0
	command -v iperf3 >/dev/null || { echo 'router:seccomp-trace needs iperf3 (the partner of the traced speed test)'; return 1; }
	port=$((20000 + $$ % 30000))
	# two tests one after the other: "both" is a download test, then an upload test
	{ iperf3 -s -1 -B 127.0.0.1 -p "$port" --idle-timeout 120 && iperf3 -s -1 -B 127.0.0.1 -p "$port" --idle-timeout 60; } >/dev/null 2>&1 &
	spid=$!
	mkdir -m 0700 -- "$2/speed" "$2/speed/conf" "$2/speed/mnt" "$2/speed/mnt/nmb-data" "$2/speed/mnt/nmb-data/nmb"
	printf '[data_cap]\nperiod = day\n[iperf]\ntarget_host = 127.0.0.1\ntarget_port = %s\nduration = 3\nparallel = 2\nauto_direction = both\n' "$port" >"$2/speed/conf/nmb.conf"
	chmod 0600 -- "$2/speed/conf/nmb.conf"
	out=$(qemu-mips-static -strace -D "$OUT/seccomp-trace-daemon3.log" "$1" --run-root "$2" --uid "$(id -u)" --status --speed "$2/speed") || rc=$?
	pkill -P "$spid" 2>/dev/null || true
	kill "$spid" 2>/dev/null || true
	wait "$spid" 2>/dev/null || true
	[ "$rc" -eq 0 ] || { printf 'daemonprobe --status --speed exited %s:\n%s\n' "$rc" "$out"; return 1; }
	grep -qxF -- 'daemonprobe: results exit 0 rows 30' <<<"$out" || { printf 'daemonprobe --status --speed: the results client did not get the rows:\n%s\n' "$out"; return 1; }
	grep -qxF -- 'daemonprobe: speedtest exit 0 rows 1' <<<"$out" || { printf 'daemonprobe --status --speed: the speed test did not end ok:\n%s\n' "$out"; return 1; }
	grep -q 'getrusage' -- "$OUT/seccomp-trace-daemon3.log" || { echo 'the traced speed test made no getrusage'; return 1; }
	for want in '"event":"status_listen_ok"' '"event":"component_stop"' '"known":true,"record":{"format":"nmb-status/1","component":"nmbd","state":"ok"'; do
		grep -qF -- "$want" <<<"$out" || { printf 'daemonprobe --status: no %s in:\n%s\n' "$want" "$out"; return 1; }
	done
	for want in 'daemon: ok' 'profile: router' 'last_restart: clean' 'starts: 3' 'unclean: 0'; do
		grep -qxF -- "$want" <<<"$out" || { printf 'daemonprobe --status: no line "%s" in:\n%s\n' "$want" "$out"; return 1; }
	done
	grep -qE '"boot":"[0-9a-f]{8}","mono":[0-9]+' <<<"$out" || { echo 'daemonprobe --status: the lines carry no boot stamp'; return 1; }
	[ -S "$2/nmbd/ctl.sock" ] || { echo 'daemonprobe --status left no control socket'; return 1; }
	mode=$(stat -c %a -- "$2/nmbd/ctl.sock")
	[ "$mode" = 660 ] || { echo "the control socket has mode $mode, want 660"; return 1; }
	grep -q '"stop":"clean"' -- "$2/nmbd/run.json" || { echo 'daemonprobe --status left no clean run marker'; return 1; }
}

# seccompgen FILE-ARGS...: the tool runs on the PC, whatever the build target is.
seccompgen() {
	env -u GOOS -u GOARCH -u GOMIPS go run ./tools/router/seccompgen "$@"
}

# step_seccomp_scan JAILPROBE DAEMONPROBE: the system call sites of the linked code (seccompgen
# scan), which justify and linked read in router:seccomp-drift.
#   shipped   the three programs exactly as built above (-s -w; the scan takes the functions
#             from Go's own table, which a stripped program keeps)
#   noinline  the same three programs built without inlining and with their symbol table, so
#             that every function has its own body (justify names functions). The scan runs
#             twice on each, with the functions from Go's table and from the ELF symbol
#             table; the two listings must be the same.
step_seccomp_scan() {
	local probe=$1 dprobe=$2 pkg name bin tags
	seccompgen scan -bin "$NMBD" >"$OUT/seccomp-sites-nmbd-shipped.txt"
	seccompgen scan -bin "$probe" >"$OUT/seccomp-sites-jailprobe-shipped.txt"
	seccompgen scan -bin "$dprobe" >"$OUT/seccomp-sites-daemonprobe-shipped.txt"
	for pkg in nmbd:./cmd/nmbd jailprobe:./tools/router/jailprobe daemonprobe:./tools/router/daemonprobe; do
		name=${pkg%%:*}
		bin="$OUT/seccomp-scan-$name.bin"
		tags=router
		[ "$name" != daemonprobe ] || tags=$PROBE_TAGS
		go build -p "$NMB_GATE_JOBS" -tags "$tags" -trimpath -gcflags=all=-l -o "$bin" "${pkg#*:}"
		seccompgen scan -funcs pclntab -bin "$bin" >"$OUT/seccomp-sites-$name-noinline.txt"
		seccompgen scan -funcs symtab -bin "$bin" >"$OUT/seccomp-sites-$name-noinline-symtab.txt"
		rm -f -- "$bin"
		cmp -- "$OUT/seccomp-sites-$name-noinline.txt" "$OUT/seccomp-sites-$name-noinline-symtab.txt" || {
			echo "the scan of $name differs between Go's function table and the ELF symbol table"
			return 1
		}
	done
	wc -l -- "$OUT"/seccomp-sites-*.txt
}

step_seccomp_drift() {
	local goroot n
	local -a traces=() shipped=() noinline=()
	goroot=$(env -u GOOS -u GOARCH -u GOMIPS go env GOROOT)
	for n in help version probe net daemon1 daemon2 daemon3 daemon4; do traces+=(-trace "$OUT/seccomp-trace-$n.log"); done
	for n in nmbd jailprobe daemonprobe; do
		shipped+=(-sites "$OUT/seccomp-sites-$n-shipped.txt")
		noinline+=(-sites "$OUT/seccomp-sites-$n-noinline.txt")
	done
	seccompgen check -dir internal/sandbox "${traces[@]}"
	seccompgen runtime -dir internal/sandbox \
		-asm "$goroot/src/runtime/sys_linux_mipsx.s" \
		-asm "$goroot/src/internal/runtime/syscall/linux/defs_linux_mipsx.go"
	seccompgen justify -dir internal/sandbox -src "$goroot/src" "${traces[@]}" "${noinline[@]}"
	# The reverse: every call the linked programs can issue against the filter, in the code
	# as shipped and in the build without inlining (the functions of the reviewed file).
	seccompgen linked -dir internal/sandbox "${shipped[@]}" "${noinline[@]}"
}

case "${1:-}" in
trace)
	NMBD=${2:?the built nmbd}
	: "${PROBE_TAGS:?}" "${PROBE_TESTS:?}"
	step_seccomp_trace
	;;
drift) step_seccomp_drift ;;
*)
	echo 'usage: tools/router/seccomp.sh trace NMBD | drift' >&2
	exit 2
	;;
esac
