#!/usr/bin/env bash
# general:seccomp-trace, general:seccomp-drift and general:seccomp-enforce (package P-10a-1,
# brief P-10a B1): the seccomp allow lists of the general build, checked the way the router's
# are (tools/router/seccomp.sh), for one architecture per call.
#   trace ARCH    builds the full nmbd and tools/general/fullprobe (tag nmbprobe) for ARCH and
#                 runs, under QEMU user mode with -strace: nmbd --help, --version and --daemon
#                 (which refuses: QEMU user mode has no seccomp), and the whole workload of
#                 tools/general/seccomp-workload.sh in a private user and network namespace
#                 (the four targets on lo, an outage, the web page with a login, an iPerf3
#                 test against a local iperf3 server, two starts, the password set and
#                 cleared), and in a namespace with a made-up /etc, /run and /var/lib (mode
#                 direct) nmbd's foreground LibreSpeed run (--speedtest-direct) against
#                 tools/general/lsfake and root's clients that read /etc/passwd (--status,
#                 --outages, --results, --speedtest, --speedtest-cancel, --web-password). QEMU
#                 answers the seccomp call with ENOSYS, so the programs run on unfiltered and the
#                 trace after the first seccomp line is everything they call. The shipped nmbd
#                 refuses every one of those modes there, so the helper runs them in its system
#                 modes: the same code on the same places, without the proof only.
#   drift ARCH    seccompgen -arch ARCH check (allow list = trace, generated file up to date),
#                 runtime (runtime group = the toolchain's SYS_ names without the reviewed
#                 unused ones) and justify (every allowed call has its source), on the files
#                 of the last trace.
#   enforce ARCH MODE
#                 on a kernel that runs ARCH programs itself (amd64 on a PC; arm64 and arm on a
#                 64-bit Pi): the same workload with the filter ON (the helper's lines must
#                 say "installed"), MODE netns or host as in seccomp-workload.sh; with netns
#                 also the mode direct with the shipped nmbd itself, filter on. With strace
#                 in PATH the run is traced, every call after the seccomp call that the filter
#                 answered EPERM or ENOSYS is listed, and the list must be the reviewed one
#                 (internal/sandbox/refused_linux_ARCH.txt); a call ended by a signal fails.
# Usage: tools/general/seccomp.sh trace|drift ARCH | enforce ARCH netns|host
#        (from the repository root; NMB_GATE_OUT is the result folder, NMB_GATE_JOBS the build
#        jobs; enforce host takes NMB_IPERF_HOST and NMB_IPERF_PORT and NMB_RUN_SECONDS).
# Exit: 0 or 1; 2 for a usage error.
set -euo pipefail

readonly OUT_ROOT=${NMB_GATE_OUT:?the result folder}
: "${NMB_GATE_JOBS:?}"
readonly PROBE_TAGS=nmbprobe
readonly SANDBOX=internal/sandbox
readonly TRACES='help version refuse webset daemon1 daemon2 webclear direct rootwebset rootstatus rootoutages rootresults rootspeed rootcancel'

usage() {
	echo 'usage: tools/general/seccomp.sh trace|drift ARCH | enforce ARCH netns|host   (ARCH: amd64, arm64 or arm)' >&2
	exit 2
}

case "${2:-}" in
amd64) readonly QEMU=qemu-x86_64-static ;;
arm64) readonly QEMU=qemu-aarch64-static ;;
arm) readonly QEMU=qemu-arm-static ;;
*) usage ;;
esac
readonly ARCH=$2
readonly OUT="$OUT_ROOT/general-seccomp-$ARCH"

# seccompgen ARGS...: the tool runs on the PC, whatever the build target is.
seccompgen() {
	env -u GOOS -u GOARCH -u GOARM -u GOMIPS go run ./tools/router/seccompgen "$@"
}

# build_programs: the full nmbd as shipped and the helper, both for ARCH, without cgo.
build_programs() {
	mkdir -p -- "$OUT"
	local pkg
	for pkg in nmbd:./cmd/nmbd fullprobe:./tools/general/fullprobe; do
		env CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" GOARM=7 go build -p "$NMB_GATE_JOBS" -tags "$PROBE_TAGS" -trimpath \
			-ldflags='-s -w' -o "$OUT/${pkg%%:*}" "${pkg#*:}"
	done
	# the LibreSpeed partner runs on the machine itself, whatever ARCH is
	env -u GOOS -u GOARCH -u GOARM CGO_ENABLED=0 go build -p "$NMB_GATE_JOBS" -trimpath -o "$OUT/lsfake" ./tools/general/lsfake
	# nmbd has no file with the tag: the build above is the shipped one. The helper's own tests
	# in the build that has a body run on the PC.
	env -u GOOS -u GOARCH -u GOARM go vet -tags "$PROBE_TAGS" ./tools/general/fullprobe
	env -u GOOS -u GOARCH -u GOARM go test -p "$NMB_GATE_JOBS" -count=1 -tags "$PROBE_TAGS" ./tools/general/fullprobe
}

# fresh_root: an empty folder of this run; removed when the calling function returns.
fresh_root() {
	WORK=$(mktemp -d)
	mkdir -- "$WORK/root"
}

step_trace() {
	local run out rc
	command -v "$QEMU" >/dev/null || { echo "general:seccomp-trace needs $QEMU"; return 1; }
	build_programs
	rm -f -- "$OUT"/trace-*.log "$OUT"/run-*.out
	for run in help:--help version:--version; do
		"$QEMU" -strace -D "$OUT/trace-${run%%:*}.log" "$OUT/nmbd" "${run#*:}" >/dev/null
	done
	# The shipped nmbd refuses to start where the filter cannot be installed.
	rc=0
	out=$("$QEMU" -strace -D "$OUT/trace-refuse.log" "$OUT/nmbd" --daemon 2>&1) || rc=$?
	if [ "$rc" -ne 1 ] || ! grep -q 'seccomp filter not installed; refusing to start' <<<"$out"; then
		printf 'nmbd --daemon under QEMU user mode exited %s, want the refusal and 1:\n%s\n' "$rc" "$out"
		return 1
	fi
	fresh_root
	# shellcheck disable=SC2064 # the folder of this call
	trap "rm -rf -- '$WORK'" RETURN
	env NMB_TRACE=qemu NMB_QEMU="$QEMU" unshare --user --map-root-user --net \
		bash tools/general/seccomp-workload.sh netns "$WORK/root" "$OUT" "$OUT/fullprobe"
	# the shipped nmbd refuses --speedtest-direct and root's clients under QEMU user mode (above):
	# the helper's system modes run the same code there
	env NMB_TRACE=qemu NMB_QEMU="$QEMU" NMB_LSFAKE="$OUT/lsfake" unshare --user --map-root-user --net --mount \
		bash tools/general/seccomp-workload.sh direct "$WORK/root" "$OUT" "$OUT/fullprobe"
	grep -q '"sandbox_state"' -- "$OUT/run-daemon1.out" || { echo 'the traced run does not say its sandbox state'; return 1; }
	rc=0
	out=$("$QEMU" "$OUT/nmbd" --speedtest-direct 2>&1) || rc=$?
	if [ "$rc" -ne 1 ] || ! grep -q 'seccomp filter not installed; refusing to start' <<<"$out"; then
		printf 'nmbd --speedtest-direct under QEMU user mode exited %s, want the refusal and 1:\n%s\n' "$rc" "$out"
		return 1
	fi
	wc -l -- "$OUT"/trace-*.log
}

step_drift() {
	local goroot n
	local -a traces=()
	goroot=$(env -u GOOS -u GOARCH -u GOARM -u GOMIPS go env GOROOT)
	for n in $TRACES; do traces+=(-trace "$OUT/trace-$n.log"); done
	seccompgen check -arch "$ARCH" -dir "$SANDBOX" "${traces[@]}"
	seccompgen runtime -arch "$ARCH" -dir "$SANDBOX" \
		-asm "$goroot/src/runtime/sys_linux_$ARCH.s" \
		-asm "$goroot/src/internal/runtime/syscall/linux/defs_linux_$ARCH.go"
	seccompgen justify -arch "$ARCH" -dir "$SANDBOX" -src "$goroot/src" "${traces[@]}"
}

# refused_calls LOG...: "name<TAB>errno" of every call the filter refused, after the first
# seccomp call of each strace log: EPERM, and ENOSYS (a number outside the table, or clone3).
refused_calls() {
	awk '
		FNR == 1 { on = 0 }
		!on { if ($0 ~ /^[0-9]+ +seccomp\(/) on = 1; next }
		/ = -1 (EPERM|ENOSYS) / {
			name = $2; sub(/\(.*/, "", name)
			if (name == "<...") { name = $3 }
			err = ($0 ~ / = -1 EPERM /) ? "EPERM" : "ENOSYS"
			print name "\t" err
		}' "$@" | LC_ALL=C sort -u
}

step_enforce() {
	local mode=$1 traced=none log
	local -a logs=()
	[ -x "$OUT/fullprobe" ] || build_programs
	if command -v strace >/dev/null; then traced=strace; fi
	rm -f -- "$OUT"/trace-*.log "$OUT"/run-*.out
	fresh_root
	# shellcheck disable=SC2064 # the folder of this call
	trap "rm -rf -- '$WORK'" RETURN
	if [ "$mode" = netns ]; then
		env NMB_TRACE="$traced" unshare --user --map-root-user --net \
			bash tools/general/seccomp-workload.sh netns "$WORK/root" "$OUT" "$OUT/fullprobe"
		env NMB_TRACE="$traced" NMB_LSFAKE="$OUT/lsfake" unshare --user --map-root-user --net --mount \
			bash tools/general/seccomp-workload.sh direct "$WORK/root" "$OUT" "$OUT/nmbd"
	else
		env NMB_TRACE="$traced" bash tools/general/seccomp-workload.sh host "$WORK/root" "$OUT" "$OUT/fullprobe"
	fi
	grep -q '"sandbox_state".*"installed"' -- "$OUT/run-daemon1.out" || {
		echo 'general:seccomp-enforce: the daemon did not run under its filter (no "installed" in its sandbox_state line)'
		return 1
	}
	if grep -l -E '\+\+\+ killed by SIG|^[0-9]+ +--- SIGSYS' -- "$OUT"/run-*.out "$OUT"/trace-*.log 2>/dev/null; then
		echo 'general:seccomp-enforce: a process was ended by a signal'
		return 1
	fi
	[ "$traced" = strace ] || { echo "general:seccomp-enforce $ARCH $mode: ok under the filter (no strace here: the refused calls were not listed)"; return 0; }
	for log in "$OUT"/trace-*.log; do logs+=("$log"); done
	refused_calls "${logs[@]}" >"$OUT/refused-seen.txt"
	grep -v '^#' -- "$SANDBOX/refused_linux_$ARCH.txt" | cut -f1,2 | LC_ALL=C sort -u >"$OUT/refused-reviewed.txt"
	# Every refused call must be reviewed; a reviewed line a run does not show is not an error
	# (the host mode makes no outage and may make no speed test).
	if ! LC_ALL=C comm -23 "$OUT/refused-seen.txt" "$OUT/refused-reviewed.txt" | grep . ; then
		echo "general:seccomp-enforce $ARCH $mode: ok under the filter; refused and reviewed: $(tr '\t\n' ' ,' <"$OUT/refused-seen.txt")"
		return 0
	fi
	echo "general:seccomp-enforce: the calls above were refused by the filter and are not reviewed in $SANDBOX/refused_linux_$ARCH.txt"
	return 1
}

case "${1:-}" in
trace) step_trace ;;
drift) step_drift ;;
enforce)
	[ "${3:-}" = netns ] || [ "${3:-}" = host ] || usage
	step_enforce "$3"
	;;
*) usage ;;
esac
