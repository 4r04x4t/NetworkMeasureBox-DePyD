#!/usr/bin/env bash
# nmb-ookla's root harness (package AUTO follow-up): the server list verb's program run under
# nmb-ookla.service's own unit sandbox (systemd-run with the [Service] settings of
# packaging/systemd/nmb-ookla.service, user nmb-ookla), in a private temporary home, so the
# list is proven under NoNewPrivileges, the system call filter and ProtectSystem. It needs the
# installed, pinned program (/var/lib/nmb-ookla) and leaves nothing behind.
#
#   tools/ookla-harness.sh build      as the user: builds the test binary
#   sudo tools/ookla-harness.sh run   as root: one server list under the sandbox
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/ookla-harness
UNIT=$ROOT/packaging/systemd/nmb-ookla.service

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/ooklasvc.test" ./internal/ooklasvc)
	echo "built $OUT/ooklasvc.test; now: sudo $0 run"
}

props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$UNIT" |
		grep -Ev '^(ExecStart|ExecStartPre|ExecReload|Type|Restart|RestartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode|ReadWritePaths)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -f "$OUT/ooklasvc.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
	id nmb-ookla >/dev/null || { echo "no nmb-ookla user" >&2; exit 2; }
	local run=/run/nmb-ookla-harness rc=0
	install -d -m 0755 "$run"
	install -m 0755 "$OUT/ooklasvc.test" "$run/ooklasvc.test"
	# Under SELinux a program in /run runs in a domain that may not start the Ookla program
	# (EACCES); the installed nmb-ookla is in /usr/bin (bin_t), so the copy gets that type.
	if command -v selinuxenabled >/dev/null && selinuxenabled; then chcon -t bin_t "$run/ooklasvc.test"; fi
	mapfile -d '' p < <(props)
	systemd-run --quiet --wait --pipe --collect --unit=nmb-ookla-harness "${p[@]}" \
		--setenv=NMB_TESTBED_TIERS=harness --setenv=NMB_OOKLA_HARNESS=1 --setenv=HOME=/tmp --setenv=TMPDIR=/tmp \
		"$run/ooklasvc.test" -test.run '^TestHarness(ServerList|Failover)$' -test.v -test.count=1 || rc=$?
	rm -rf "$run"
	if [ "$rc" = 0 ]; then echo "PASS: server list under the nmb-ookla unit sandbox"; else echo FAIL; exit 1; fi
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
