#!/usr/bin/env bash
# The whole gate of a package (work plan 2.4): measures clock jumps first (tools/clockjump, 30 s;
# a jump is a warning on the first line, never a failure), then runs every step, always all of
# them, in this order: prepare, deps, build matrix, analysis, tests, fuzzing, the requirements
# register check, scans of the tree and of dist/, and the gate's own self-test; then prints what
# ran where with its exit code, and the tests that did not run (from testbed.tsv; never counted
# as passed).
# Exit status: 0 all passed, 1 a step failed, 2 a usage or environment error (refusal to run as
# root, wrong toolchain, bad knob, a script that could not start).
# Knobs: NMB_GATE_JOBS (1-4, default 2), NMB_FUZZTIME (default 30s), NMB_TOOLS_DIR,
# NMB_PRIVATE_VALUES, NMB_SRC (see docs/DEVELOPMENT.md).
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/lib.sh"
[ "$#" -eq 0 ] || nmb_die "usage: tools/gate.sh (no arguments; run the single scripts for parts)"
nmb_init

# clock_check: tools/clockjump once per gate, before the tests (brief F-06 5.1.5, 5.10 point 7):
# its line, or why there is none. It never fails the gate: the fake clock makes the tests
# independent of jumps, and the number explains a flaky test that waits in real time.
clock_check() {
	local out rc=0
	if ! nmb_build_helper clockjump >/dev/null 2>&1; then
		printf 'not measured: tools/clockjump did not build\n'
		return 0
	fi
	out=$("$NMB_BIN/clockjump") || rc=$?
	case "$rc:$out" in
	[01]:"clock jumps in 30 s: "[0-9]*) printf '%s\n' "$out" ;;
	*) printf 'not measured: tools/clockjump exited %s\n' "$rc" ;;
	esac
}

# not_run_table: the tests of testbed.tsv (run N), testbed-box.tsv (run N-box) and testbed-arm.tsv
# (run N-arm) that did not run in any of them, with the ids the briefs name with them (brief F-06
# 5.7.3, 5.10 point 6); they are listed apart and never counted as passed.
not_run_table() {
	local tsv="$NMB_OUT/testbed.tsv" f
	local -a all=("$tsv")
	printf '\n## Tests not run (%s)\n' "$tsv"
	if [ ! -f "$tsv" ]; then
		printf 'no testbed.tsv: no test of the namespace or guest tier ran in this gate (see test:N)\n'
		return 0
	fi
	for f in "$NMB_OUT/testbed-box.tsv" "$NMB_OUT/testbed-arm.tsv"; do
		[ ! -f "$f" ] || all+=("$f")
	done
	nmb_build_helper tierreport && "$NMB_BIN/tierreport" notrun -briefs docs/briefs "${all[@]}"
}

clock=$(clock_check)
case "$clock" in
"clock jumps in 30 s: 0") ;;
*) printf 'WARNING: %s (the wall clock moved against the monotonic clock during the check; not a failure, see docs/DEVELOPMENT.md)\n' "$clock" ;;
esac
{
	printf 'date (UTC)\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	printf 'commit\t%s\n' "$(git rev-parse HEAD)"
	printf 'tree\t%s\n' "$(if [ -z "$(git status --porcelain)" ]; then echo clean; else echo 'uncommitted changes'; fi)"
	printf 'machine\t%s, %s threads, %s MiB RAM\n' "$(uname -m)" "$(nproc)" "$(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo)"
	printf 'go\t%s\n' "$(go version)"
	printf 'jobs\t%s\nfuzz time\t%s\n' "$NMB_GATE_JOBS" "$NMB_FUZZTIME"
	printf 'private list\t%s\n' "$(if [ -n "${NMB_PRIVATE_VALUES:-}" ]; then echo used; else echo 'not used'; fi)"
	printf 'clock jump check\t%s\n' "$clock"
} >"$NMB_OUT/environment.tsv"
cat -- "$NMB_OUT/environment.tsv"

worst=0
script() {
	local rc=0
	printf '\n## %s\n' "$*"
	"$NMB_ROOT/tools/$1" "${@:2}" || rc=$?
	if [ "$rc" -eq 2 ]; then
		worst=2
	elif [ "$rc" -ne 0 ] && [ "$worst" -eq 0 ]; then
		worst=1
	fi
	printf '%s\t%s\t%s\t-\n' "script:$1 ${*:2}" "PC" "$rc" >>"$NMB_OUT/summary.tsv"
}

script prepare.sh
script deps.sh
script build-matrix.sh
# RT-1043a: the TL-WR1043ND v1 router build, its size budget and every unit test under
# qemu-mips-static; with NMB_ROUTER_ROOTFS also the OpenWrt 22.03.7 userland steps.
if [ -n "${NMB_ROUTER_ROOTFS:-}" ]; then
	script router/build.sh --rootfs "$NMB_ROUTER_ROOTFS"
else
	script router/build.sh
fi
# RT-1043c/RT-1043a2: the QEMU runners against fakes (hermetic; init script, flags, symlink case).
script router/qemu-selftest.sh
script analyse.sh
script test.sh
script fuzz.sh
script register.sh
script scan.sh tree dist
script gate-selftest.sh

printf '\n## Summary (%s)\n' "$NMB_OUT/summary.tsv"
failed=0
while IFS=$'\t' read -r name where rc secs; do
	mark=$(nmb_step_mark "$where")
	if [ "$rc" != 0 ]; then
		mark=FAILED
		failed=$((failed + 1))
	fi
	printf '%-7s rc %-3s %5ss  %-44s %s\n' "$mark" "$rc" "$secs" "$name" "$where"
done <"$NMB_OUT/summary.tsv"
if [ -f "$NMB_OUT/sizes.tsv" ]; then
	printf '\nBinary sizes (bytes, stripped, -trimpath):\n'
	cat -- "$NMB_OUT/sizes.tsv"
fi
if ! not_run_table; then
	printf 'the not-run table could not be printed: counted as a failed entry\n'
	failed=$((failed + 1))
fi
printf '\nNot done by this gate: shifting the real clock (static binaries; tests use the fake clock of\n'
printf 'internal/testbed/clock); ICMP in the offline namespace of runs A-G (unprivileged ping is off\n'
printf 'there); mips tests run under qemu-mips-static in tools/router/build.sh (router tag, not in the\n'
printf 'namespace), mipsle tests are compiled, not run; run Q (QEMU system guests, part F-06c) is not\n'
printf 'wired yet; the namespace tier runs without the race detector (run N); the history scan runs\n'
printf 'before a push (tools/scan.sh history), not per package.\n'
if [ "$worst" -eq 0 ] && [ "$failed" -ne 0 ]; then
	worst=1
fi
printf '\ngate: exit %s (%s failed entries)\n' "$worst" "$failed"
exit "$worst"
