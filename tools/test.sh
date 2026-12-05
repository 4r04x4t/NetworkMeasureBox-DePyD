#!/usr/bin/env bash
# The test runs of the gate (work plan 2.4, brief F-00 4.3.1, brief F-06 5.10 point 1), hermetic:
# a fresh empty HOME and TMPDIR for every run (the run fails when anything is left in them), no
# test cache, and the repository must be unchanged afterwards. Runs A-G have no network: a new
# network namespace with loopback only, as the real user without capabilities. Run N is started
# by this process before it re-executes itself into that namespace, because the set-uid newuidmap
# is refused inside it (brief F-06 5.4.1, 8.4): every test of run N makes its own user, network
# and mount namespaces (netns.Run) and runs nothing outside them (hermeticcheck's shape rule).
# Usage: tools/test.sh [RUN...]   (default: N N-arm A B C D E F G)
#   N      amd64: the namespace tier, exactly the tests that hermeticcheck -list-tier netns names,
#          twice: in box mode first (step test:N-box: NMB_TESTBED_ON_BOX=1, no module loading,
#          only tier.Feature("box") tests, the PC must not change at all), then as run N
#   N-arm  amd64 bed, the ARM probes of TestArmBinaryInHostMadeNamespace built for arm64 and arm v7
#          and run under qemu-*-static inside a node (brief F-06 5.4.4, decision Q4); not run, with
#          the reason, when the kernel has no binfmt handler with the F flag for them
#   A  amd64 with the race detector (needs cgo: test binaries only), TZ=UTC
#   B  amd64 with CGO_ENABLED=0, shuffled, TZ=Pacific/Chatham; it also checks that every test
#      that declares the netns tier at run time is in run N's list (tierreport declared)
#   C  arm64 under qemu-aarch64-static, TZ=UTC        D  the same shuffled, TZ=Pacific/Chatham
#   E  arm v7 under qemu-arm-static, TZ=UTC           F  the same shuffled, TZ=Pacific/Chatham
#   G  mips and mipsle (softfloat): test binaries compiled, not run
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/lib.sh"
nmb_init

readonly OTHER_TZ=Pacific/Chatham
readonly WHERE_N="PC amd64, own namespace per test (netns.Run)"
readonly WHERE_NBOX="PC amd64, own namespace per test (netns.Run), box mode: no module loading"
# NMB_GATE_HOST_RUN=1: a run on a developer's host that must not be changed (owner rule): a test
# that needs a missing host program, device or knob (/usr/bin/iperf3, /dev/ppp, NMB_OPENVPN_BIN:
# reason host-tool-missing) is then an accepted not-run, named in the log and counted, never
# silent. Unset (the full gate): host-tool-missing is a finding like every other refused reason.
HOST_RUN_REASON=
case ${NMB_GATE_HOST_RUN:-} in
'') ;;
1) HOST_RUN_REASON=,host-tool-missing ;;
*) nmb_die "NMB_GATE_HOST_RUN must be 1 or unset" ;;
esac
readonly HOST_RUN_REASON
readonly WHERE_NARM="PC amd64 bed, arm64 and arm v7 probes under QEMU user mode (N-arm)"

# repo_state: the status of the tracked files, and name, size and modification time of every
# untracked file, ignored ones included (build/, dist/), except this gate run's own folder.
repo_state() {
	local list="$NMB_OUT/.untracked.$$" rel=${NMB_OUT#"$NMB_ROOT"/} f
	local -a all keep=()
	git status --porcelain=v1 -uall || return 1
	git ls-files -z --others >"$list" || return 1
	mapfile -d '' all <"$list"
	rm -f -- "$list"
	for f in "${all[@]}"; do
		case "$f" in
		"$rel"/*) ;;
		*) keep+=("$f") ;;
		esac
	done
	[ "${#keep[@]}" -eq 0 ] || stat --printf '%n\t%s\t%.9Y\n' -- "${keep[@]}"
}

# unchanged COMMAND...: runs the command and fails when the repository changed meanwhile, ignored
# paths included. The command runs in a subshell with errexit on, never as a condition (bash
# would ignore errexit in every function it calls).
unchanged() {
	local before after rc
	before=$(repo_state) || return 1
	set +e
	(
		set -euo pipefail
		"$@"
	)
	rc=$?
	set -e
	after=$(repo_state) || return 1
	if [ "$before" != "$after" ]; then
		printf 'the tests changed the repository:\n%s\n' "$(diff <(printf '%s\n' "$before") <(printf '%s\n' "$after") || true)"
		return 1
	fi
	return "$rc"
}

run_A() { CGO_ENABLED=1 TZ=UTC nmb_hermetic go test -race -count=1 -p "$NMB_GATE_JOBS" ./...; }
# run_B: also the backstop for run N's list. tier.Need prints its NMB-NOT-RUN line however a test
# calls it; a test that declares the netns tier at run time but is not in hermeticcheck's list
# would run in no run at all, so tierreport declared fails the step (brief F-06 5.4.1 (a), 5.7).
# What went to stderr (the leftovers of nmb_hermetic) is printed last, where the gate's tail of
# a failed step's log shows it.
run_B() {
	local json="$NMB_OUT/run-B.json" list="$NMB_OUT/netns-declared.tsv" rc=0
	netns_list "$list" || return 1
	nmb_build_helper tierreport || return 1
	CGO_ENABLED=0 TZ=$OTHER_TZ nmb_hermetic go test -json -count=1 -shuffle=on -p "$NMB_GATE_JOBS" ./... >"$json" 2>"$json.err" || rc=1
	"$NMB_BIN/tierreport" declared -list "$list" "$json" || rc=1
	cat -- "$json.err"
	# The test output is only in the JSON file, so the failed tests are named last, where the
	# kept tail of the step's log shows them.
	if grep -F '"Action":"fail"' -- "$json" >"$json.fail"; then
		printf 'run B: failed tests (go test -json fail events):\n'
		cat -- "$json.fail"
	fi
	return "$rc"
}

# test_packages ARCH: "import-path<TAB>folder" of every package with tests for that architecture.
test_packages() {
	GOARCH=$1 GOARM=7 GOMIPS=softfloat go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{"\t"}}{{.Dir}}{{end}}' ./...
}

# cross_run ARCH QEMU TZ [FLAG...]: compiles each package's test binary and runs it under QEMU
# user mode from the package folder (QEMU empty: compile only). A failing package does not stop
# the run: every package is compiled and run, and the failed ones are named at the end.
cross_run() {
	local arch=$1 qemu=$2 tz=$3 pkg dir bin list n=0
	local -a failed=()
	shift 3
	if [ -n "$qemu" ]; then
		local name=$qemu
		qemu=$(command -v "$name") || {
			printf '%s is not installed\n' "$name"
			return 1
		}
	fi
	bin=$(mktemp -d "$NMB_OUT/testbin.XXXXXX") || return 1
	list=$(test_packages "$arch") || return 1
	while IFS=$'\t' read -r pkg dir; do
		[ -n "$pkg" ] || continue
		if ! GOARCH=$arch GOARM=7 GOMIPS=softfloat go test -c -o "$bin/${pkg//\//-}.test" "$pkg"; then
			failed+=("$pkg (compile)")
			continue
		fi
		n=$((n + 1))
		[ -n "$qemu" ] || continue
		printf '%s %s\n' "$(basename -- "$qemu")" "$pkg"
		(cd -- "$dir" && TZ=$tz nmb_hermetic "$qemu" "$bin/${pkg//\//-}.test" -test.count=1 "$@") || failed+=("$pkg")
	done <<<"$list"
	rm -rf -- "$bin"
	printf '%s: %s test binaries\n' "$arch" "$n"
	if [ "${#failed[@]}" -gt 0 ]; then
		printf '%s: failed: %s\n' "$arch" "${failed[*]}"
		return 1
	fi
	[ "$n" -gt 0 ]
}

run_C() { cross_run arm64 qemu-aarch64-static UTC; }
run_D() { cross_run arm64 qemu-aarch64-static "$OTHER_TZ" -test.shuffle=on; }
run_E() { cross_run arm qemu-arm-static UTC; }
run_F() { cross_run arm qemu-arm-static "$OTHER_TZ" -test.shuffle=on; }
run_G() {
	cross_run mips "" UTC || return 1
	cross_run mipsle "" UTC
}

where_of() {
	case "$1" in
	A | B) printf 'PC amd64, %s' "$NMB_WHERE_NET" ;;
	C | D) printf 'QEMU user mode arm64 on the PC, %s' "$NMB_WHERE_NET" ;;
	E | F) printf 'QEMU user mode arm v7 on the PC, %s' "$NMB_WHERE_NET" ;;
	G) printf 'PC, compile only' ;;
	esac
}

# netns_list FILE: "import path<TAB>-run pattern" of every package with netns-tier tests, from
# the source (hermeticcheck -list-tier netns, brief F-06 5.8).
netns_list() {
	nmb_build_helper hermeticcheck || return 1
	"$NMB_BIN/hermeticcheck" -list-tier netns . >"$1"
}

# netns_go LIST JSON RUN VAR=VALUE...: each package's netns tests of LIST in one go test -json run
# with the command of brief F-06 5.10 point 1, the extra variables set; the stream goes to JSON,
# what goes to stderr (the leftovers of nmb_hermetic) to JSON.err, which the run prints last.
# Every process of the run carries the token NMB_GATE_BED_RUN, and none may outlive it
# (nmb_bed_leftovers, whose result goes to JSON.left, which the run prints just before JSON.err).
netns_go() {
	local list=$1 json=$2 run=$3 pkg pattern rc=0 token
	shift 3
	token="${NMB_OUT##*/}-$run-$$"
	: >"$json"
	: >"$json.err"
	while IFS=$'\t' read -r pkg pattern; do
		printf 'go test -run %s %s (%s)\n' "$pattern" "$pkg" "$*"
		GOARCH=amd64 NMB_TESTBED_TIERS=netns GOPROXY=off GOFLAGS=-mod=readonly \
			nmb_hermetic env "$@" "NMB_GATE_BED_RUN=$token" go test -json -count=1 -p "$NMB_GATE_JOBS" -run "$pattern" "$pkg" >>"$json" 2>>"$json.err" || rc=1
	done <"$list"
	nmb_bed_leftovers "$run" "$token" >"$json.left" || rc=1
	return "$rc"
}

# run_N LIST: run N. tools/tierreport prints the stream, writes testbed.tsv and fails the run when a
# test ran without its NMB-TIER netns line or a listed test has no result (5.4.1 (c)); the PC may
# change only by the module side effect of 5.4.4 (nmb_host_check).
run_N() {
	local json="$NMB_OUT/run-N.json" rc=0 before after
	nmb_build_helper tierreport
	printf 'starting process: uid %s, uid_map %s\n' "$(id -u)" "$(tr -s ' \n' ' ' </proc/self/uid_map)"
	before=$(nmb_host_facts)
	netns_go "$1" "$json" N NMB_TESTBED_ALLOW_MODULE_LOAD=1 || rc=1
	"$NMB_BIN/tierreport" check -mode netns -list "$1" -allow-notrun "knob-unset$HOST_RUN_REASON" -tsv "$NMB_OUT/testbed.tsv" "$json" || rc=1
	after=$(nmb_host_facts)
	nmb_host_check N "$before" "$after" || rc=1
	cat -- "$json.left"
	cat -- "$json.err"
	return "$rc"
}

# run_N_box LIST: the same tests in box mode (brief F-06 5.4.7): NMB_TESTBED_ON_BOX=1 and no module
# loading, so only tier.Feature("box") tests run and every builder checks /proc/modules and
# modules.builtin first. The run fails when it made no bed, and the PC must not change at all.
run_N_box() {
	local json="$NMB_OUT/run-N-box.json" rc=0 before after
	nmb_build_helper tierreport
	before=$(nmb_host_facts)
	netns_go "$1" "$json" N-box NMB_TESTBED_ON_BOX=1 || rc=1
	"$NMB_BIN/tierreport" check -mode netns -box -list "$1" -allow-notrun "not-a-box-test,module-not-loaded$HOST_RUN_REASON" -tsv "$NMB_OUT/testbed-box.tsv" "$json" || rc=1
	after=$(nmb_host_facts)
	nmb_host_check N-box "$before" "$after" || rc=1
	cat -- "$json.left"
	cat -- "$json.err"
	return "$rc"
}

# binfmt_ready NAME: the kernel's binfmt_misc handler NAME is enabled with the F flag (the
# interpreter opened when it was registered, so it works inside the bed's mount namespace).
binfmt_ready() {
	local f="/proc/sys/fs/binfmt_misc/$1"
	[ -r "$f" ] && grep -qx enabled "$f" && grep -qE '^flags: .*F' "$f"
}

# run_N_arm: run N-arm (brief F-06 5.4.4, decision Q4): the ARM probes are built here for arm64
# and arm v7; the amd64 bed starts them inside a node, where the kernel runs them under
# qemu-*-static. The step fails unless TestArmBinaryInHostMadeNamespace passed.
run_N_arm() {
	local json="$NMB_OUT/run-N-arm.json" list="$NMB_OUT/netns-arm.tsv" rc=0 before after
	local a64="$NMB_OUT/armprobe-arm64" a7="$NMB_OUT/armprobe-armv7"
	nmb_build_helper tierreport
	GOARCH=arm64 go build -trimpath -o "$a64" ./internal/testbed/netns/armprobe
	GOARCH=arm GOARM=7 go build -trimpath -o "$a7" ./internal/testbed/netns/armprobe
	printf 'nmb/internal/testbed/netns\t^(TestArmBinaryInHostMadeNamespace)$\n' >"$list"
	before=$(nmb_host_facts)
	netns_go "$list" "$json" N-arm NMB_TESTBED_ALLOW_MODULE_LOAD=1 "NMB_TESTBED_ARM_PROBES=$a64,$a7" || rc=1
	"$NMB_BIN/tierreport" check -mode netns -list "$list" -tsv "$NMB_OUT/testbed-arm.tsv" "$json" || rc=1
	if ! grep -q $'\tTestArmBinaryInHostMadeNamespace\tnetns\tpass\t' "$NMB_OUT/testbed-arm.tsv"; then
		printf 'run N-arm: TestArmBinaryInHostMadeNamespace did not pass\n'
		rc=1
	fi
	after=$(nmb_host_facts)
	nmb_host_check N-arm "$before" "$after" || rc=1
	cat -- "$json.left"
	cat -- "$json.err"
	return "$rc"
}

fail_with_file() {
	cat -- "$1"
	return 1
}

# step_N: run N as one step; with no netns test declared it says so and runs nothing.
step_N() {
	local list="$NMB_OUT/netns-tests.tsv"
	if ! GOPROXY=off netns_list "$list" 2>"$list.err"; then
		nmb_run_step "test:N" "$WHERE_N" fail_with_file "$list.err"
		return 0
	fi
	if [ ! -s "$list" ]; then
		printf 'run N: no netns tests declared\n'
		nmb_run_step "test:N" "$WHERE_N, skipped: no netns tests declared" printf 'run N: no netns tests declared\n'
		return 0
	fi
	printf 'run N: packages with netns tests: %s (list: %s)\n' "$(wc -l <"$list")" "$list"
	nmb_run_step "test:N-box" "$WHERE_NBOX" unchanged run_N_box "$list"
	nmb_run_step "test:N" "$WHERE_N" unchanged run_N "$list"
}

# step_N_arm: run N-arm as one step, or its "not run" with the reason.
step_N_arm() {
	local h
	for h in qemu-aarch64 qemu-arm; do
		if ! binfmt_ready "$h"; then
			printf 'run N-arm: not run: no enabled binfmt handler %s with the F flag\n' "$h"
			nmb_run_step "test:N-arm" "$WHERE_NARM, not run: no binfmt handler $h with the F flag" \
				printf 'not run: no binfmt handler %s with the F flag (see docs/DEVELOPMENT.md)\n' "$h"
			return 0
		fi
	done
	nmb_run_step "test:N-arm" "$WHERE_NARM" unchanged run_N_arm
}

run_wrapped() {
	local r
	for r in "$@"; do
		nmb_run_step "test:$r" "$(where_of "$r")" unchanged "run_$r"
	done
}

# in_offline_namespace: true in the re-executed copy inside the offline namespace (the marker is
# never trusted alone, as in nmb_go_offline).
in_offline_namespace() {
	[ "${NMB_IN_OFFLINE:-}" = 1 ] && nmb_net_isolated
}

# offline_runs RUN...: the runs A-G in a subshell, because nmb_go_offline ends the process it
# runs in once the re-executed copy has finished. Without the namespace they run here, and the
# step count then includes run N.
offline_runs() (
	set -e
	nmb_go_offline "$NMB_ROOT/tools/test.sh" "$@"
	run_wrapped "$@"
	nmb_finish
)

# outer RUN...: the plain process. Run N first (if asked), then the runs A-G in the offline
# namespace through a re-executed test.sh, or here with the network when the namespace cannot be
# made (nmb_go_offline says NOT OFFLINE). Returns 1 when a step of either failed, 2 when the
# offline runs ended with a usage or environment error.
outer() {
	local rc=0 r
	local -a wrapped=()
	for r in "$@"; do
		case "$r" in
		N) step_N ;;
		N-arm) step_N_arm ;;
		*) wrapped+=("$r") ;;
		esac
	done
	if [ "${#wrapped[@]}" -eq 0 ]; then
		nmb_finish
		return 0
	fi
	set +e
	offline_runs "${wrapped[@]}"
	rc=$?
	set -e
	if [ "$NMB_FAILED" -ne 0 ] && [ "$rc" -eq 0 ]; then
		printf 'gate: run N failed in test.sh, before the offline runs\n'
		rc=1
	fi
	return "$rc"
}

nmb_hermetic_init || nmb_die "go env failed"
runs=("$@")
[ "${#runs[@]}" -gt 0 ] || runs=(N N-arm A B C D E F G)
for r in "${runs[@]}"; do
	case "$r" in
	N | N-arm | [A-G]) ;;
	*) nmb_die "unknown run $r" ;;
	esac
done
if in_offline_namespace; then
	case " ${runs[*]} " in
	*" N "* | *" N-arm "*) nmb_die "runs N and N-arm start outside the offline namespace (brief F-06 5.4.1): run tools/test.sh N from a plain shell" ;;
	esac
	nmb_go_offline "$NMB_ROOT/tools/test.sh" "${runs[@]}"
	run_wrapped "${runs[@]}"
	nmb_finish
else
	outer "${runs[@]}"
fi
