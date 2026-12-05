#!/usr/bin/env bash
# General build of nmbd (PC amd64, Raspberry Pi arm64, arm v7; package P-10a): the guards the
# router build has in tools/router/build.sh, for the full profile (verifier findings F2, F5, F6
# of the round on 6ba80a7).
#   general:deps        (deps.sh) the module's packages in the full build are the reviewed list,
#                       only the reviewed ones import unsafe or reflect, none has a go:linkname line
#   general:build       nmbd for linux/amd64, linux/arm64 and linux/arm GOARM=7, CGO off, -trimpath,
#                       -s -w, into dist/linux-<target>/nmbd; each records CGO_ENABLED=0, its target
#                       and no build tag at all (the tag nmbprobe opens the daemon body without the
#                       proof of the seccomp filter), and is statically linked (no interpreter, no
#                       dynamic section: REQ-RM-0007, -0210, REQ-PP-0030; TestFullBinaryStatic of
#                       brief P-10a 7)
#   general:probes      no built nmbd holds routerd.RunUnfiltered or the text of a test helper
#                       (fullprobe, daemonprobe); the check is first shown a built fullprobe, which
#                       holds both, so that it cannot pass by finding nothing
#   general:test-probe  the tests that need the tag nmbprobe (the daemon body with the full
#                       profile's parts on a fake clock: REQ-RM-0001; the helper's own body test)
#                       on the PC, and under QEMU user mode for arm64 and arm v7 when the PC has it
#   general:ping-range  the cases of packaging/nmbd-ping-range.sh (made-up range files)
# Usage: tools/general/build.sh [--no-qemu]   (from anywhere; it runs in the repository root)
# Exit: 0 all steps ok, 1 a step failed.
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../lib.sh"

readonly TARGETS='amd64:linux-amd64: arm64:linux-arm64: arm:linux-armv7:GOARM=7'
readonly UNFILTERED='nmb/internal/routerd.RunUnfiltered'
# The texts of the test helpers (tools/general/fullprobe and tools/router/daemonprobe, const marker).
readonly -a HELPER_MARKS=('fullprobe: test helper of P-10a, never packaged' 'daemonprobe: test helper of RT-1043b1, never packaged')
readonly PROBE_PACKAGES='./internal/fulld ./tools/general/fullprobe'

qemu=1
while [ "$#" -gt 0 ]; do
	case "$1" in
	--no-qemu) qemu=0; shift ;;
	*) nmb_die "usage: tools/general/build.sh [--no-qemu]" ;;
	esac
done
nmb_init
export GOOS=linux CGO_ENABLED=0

# target_env SPEC: the environment of one target of TARGETS, one assignment per line.
target_env() {
	local arch=${1%%:*} variant=${1##*:}
	printf 'GOARCH=%s\n' "$arch"
	[ -z "$variant" ] || printf '%s\n' "$variant"
}

target_dir() {
	local rest=${1#*:}
	printf '%s' "${rest%%:*}"
}

step_deps() {
	bash "$NMB_ROOT/tools/general/deps.sh"
}

# static_elf BIN: no interpreter and no dynamic section (a Go program built with CGO off).
static_elf() {
	local headers
	headers=$(readelf -lW -- "$1")
	if grep -qE '^\s*(INTERP|DYNAMIC)\s' <<<"$headers"; then
		printf '%s has an interpreter or a dynamic section: it is not statically linked\n' "$1"
		return 1
	fi
}

step_build() {
	local spec out info want
	local -a env
	for spec in $TARGETS; do
		mapfile -t env < <(target_env "$spec")
		out="$NMB_ROOT/dist/$(target_dir "$spec")/nmbd"
		mkdir -p -- "${out%/*}"
		env "${env[@]}" go build -p "$NMB_GATE_JOBS" -trimpath -ldflags='-s -w' -o "$out" ./cmd/nmbd
		info=$(go version -m "$out")
		for want in CGO_ENABLED=0 GOOS=linux -trimpath=true "${env[@]}"; do
			grep -qxF -- "	build	$want" <<<"$info" || {
				printf '%s lacks the build setting %s (as the whole line)\n' "$out" "$want"
				return 1
			}
		done
		if grep -E '^[[:space:]]build[[:space:]]-tags=' <<<"$info"; then
			printf '%s was built with a tag: the full build has none\n' "$out"
			return 1
		fi
		static_elf "$out"
		printf '%s: %s bytes, no tag, static\n' "${out#"$NMB_ROOT"/}" "$(stat -c %s -- "$out")"
	done
}

# holds BIN TEXT: the file holds the text.
holds() {
	grep -a -q -F -- "$2" "$1"
}

step_probes() {
	local spec bin mark probe="$NMB_OUT/general-fullprobe" plain="$NMB_OUT/general-fullprobe-notag"
	# The check must be able to find what it looks for: a helper built with the tag holds the
	# unfiltered entry and its own text; built without the tag it holds its text and not the entry.
	GOARCH=amd64 go build -p "$NMB_GATE_JOBS" -tags nmbprobe -trimpath -ldflags='-s -w' -o "$probe" ./tools/general/fullprobe
	GOARCH=amd64 go build -p "$NMB_GATE_JOBS" -trimpath -ldflags='-s -w' -o "$plain" ./tools/general/fullprobe
	holds "$probe" "$UNFILTERED" || { echo "the built fullprobe does not hold $UNFILTERED: the check for it proves nothing"; return 1; }
	holds "$probe" "${HELPER_MARKS[0]}" || { echo 'the built fullprobe does not hold its own text: the check for it proves nothing'; return 1; }
	holds "$plain" "${HELPER_MARKS[0]}" || { echo 'fullprobe without the tag does not hold its own text'; return 1; }
	if holds "$plain" "$UNFILTERED"; then echo "fullprobe built without the tag nmbprobe holds $UNFILTERED"; return 1; fi
	for spec in $TARGETS; do
		bin="$NMB_ROOT/dist/$(target_dir "$spec")/nmbd"
		if holds "$bin" "$UNFILTERED"; then echo "$bin holds $UNFILTERED: it was built with the tag nmbprobe"; return 1; fi
		for mark in "${HELPER_MARKS[@]}"; do
			if holds "$bin" "$mark"; then echo "$bin holds the text of a test helper: $mark"; return 1; fi
		done
		printf '%s: no unfiltered entry, no helper text\n' "${bin#"$NMB_ROOT"/}"
	done
	rm -f -- "$probe" "$plain"
}

step_test_probe() {
	# shellcheck disable=SC2086 # a list of packages
	go vet -tags nmbprobe $PROBE_PACKAGES
	# shellcheck disable=SC2086
	GOARCH=amd64 go test -p "$NMB_GATE_JOBS" -count=1 -tags nmbprobe $PROBE_PACKAGES
}

# step_test_probe_qemu ARCH QEMU [VARIANT]: the same tests under QEMU user mode.
step_test_probe_qemu() {
	local -a env=("GOARCH=$1")
	[ -z "${3:-}" ] || env+=("$3")
	# shellcheck disable=SC2086
	env "${env[@]}" go test -p "$NMB_GATE_JOBS" -count=1 -tags nmbprobe -exec "$2" $PROBE_PACKAGES
}

step_ping_range() {
	bash "$NMB_ROOT/tools/general/ping-range-cases.sh"
}

cd -- "$NMB_ROOT"
command -v readelf >/dev/null || nmb_die "readelf (binutils) is needed"
nmb_run_step general:deps "PC" step_deps
nmb_run_step general:build "PC (cross build linux/amd64, arm64, arm v7, CGO_ENABLED=0)" step_build
nmb_run_step general:probes "PC" step_probes
nmb_run_step general:test-probe "PC, tag nmbprobe" step_test_probe
if [ "$qemu" -eq 1 ] && command -v qemu-aarch64-static >/dev/null && command -v qemu-arm-static >/dev/null; then
	nmb_run_step general:test-probe-arm64 "PC, qemu-aarch64-static user mode, tag nmbprobe" step_test_probe_qemu arm64 qemu-aarch64-static
	nmb_run_step general:test-probe-armv7 "PC, qemu-arm-static user mode, tag nmbprobe" step_test_probe_qemu arm qemu-arm-static GOARM=7
else
	printf 'general:test-probe-arm64 and -armv7 not run: no QEMU user mode on this machine, or --no-qemu\n'
fi
nmb_run_step general:ping-range "PC, made-up files" step_ping_range
nmb_finish
