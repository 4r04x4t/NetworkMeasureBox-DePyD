#!/usr/bin/env bash
# nmb-components-apply's root harness (package COMP): the helper's tests (install into a fake
# root tree, backup, audit line, refusal of a symlinked target and of a folder others may write,
# the ostree path) run as root under nmb-components.service's own [Service] settings (systemd-run,
# a transient unit), so the file work is proven under the unit's sandbox. The tests use a fake
# tree in the unit's private /tmp and a recorded program runner: no package manager, no systemctl,
# nothing below /etc or /usr is touched, nothing stays behind.
#
#   tools/components-harness.sh build      as the user: builds the test binary
#   sudo tools/components-harness.sh run   as root: the tests under the sandbox
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/components-harness
UNIT=$ROOT/packaging/systemd/nmb-components.service

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && CGO_ENABLED=0 go test -c -o "$OUT/components.test" ./internal/components)
	echo "built $OUT/components.test; now: sudo $0 run"
}

props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$UNIT" |
		grep -Ev '^(ExecStart|Type|TimeoutStartSec|StateDirectory|StateDirectoryMode)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -f "$OUT/components.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
	local run=/run/nmb-components-harness rc=0
	install -d -m 0755 "$run"
	install -m 0755 "$OUT/components.test" "$run/components.test"
	if command -v selinuxenabled >/dev/null && selinuxenabled; then chcon -t bin_t "$run/components.test"; fi
	local p
	mapfile -d '' p < <(props)
	systemd-run --quiet --wait --pipe --collect --unit=nmb-components-harness "${p[@]}" \
		--setenv=HOME=/tmp --setenv=TMPDIR=/tmp \
		"$run/components.test" -test.v -test.count=1 -test.skip '^TestTSVMatchesInstallerCopy$' || rc=$?
	rm -rf "$run"
	if [ "$rc" = 0 ]; then echo "PASS: helper tests under the nmb-components unit sandbox"; else echo FAIL; exit 1; fi
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
