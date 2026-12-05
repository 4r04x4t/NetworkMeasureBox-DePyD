#!/bin/bash
# The DNS blocker extras' root harness (package G4): TestHarnessExtras (local names answered to
# the owner's segment only, on the real UDP loop, port 53); G4b: query statistics with clients as hashes as user nmb-adblock under
# packaging/systemd/nmb-adblock.service's [Service] settings, in a network namespace of its own
# (systemd-run NetworkNamespacePath), so the running service and the machine are never touched.
#
#   tools/adblock-extras-harness.sh build    as the user: builds the test binary
#   sudo tools/adblock-extras-harness.sh run as root: runs it under the unit's sandbox
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/adblock-extras-harness
NS=nmbabx
UNIT=$ROOT/packaging/systemd/nmb-adblock.service

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/serve.test" ./internal/adblock/serve)
	chmod 0755 "$OUT" "$OUT/serve.test"
	echo "built $OUT; now: sudo $0 run"
}

# props prints one -p argument per [Service] setting of the unit, without the ones that would
# touch the running service (its folders) or are the service's own start.
props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$UNIT" |
		grep -Ev '^(ExecStart|ExecStartPre|ExecReload|Type|Restart|RestartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode|ConfigurationDirectory|LoadCredential|ConditionPathExists|PrivateNetwork|NetworkNamespacePath|WatchdogSec|NotifyAccess)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

# BIN is a root-owned copy of the binary outside /home: the unit's ProtectHome=yes hides $OUT.
BIN=

cleanup() {
	set +e
	ip netns del "$NS" 2>/dev/null
	[ -n "$BIN" ] && rm -rf -- "$BIN"
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -x "$OUT/serve.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
	id nmb-adblock >/dev/null || { echo "the nmb-adblock user is needed" >&2; exit 2; }
	trap cleanup EXIT
	BIN=$(mktemp -d /run/nmbabx.XXXXXX)
	install -m 0755 "$OUT/serve.test" "$BIN/serve.test"
	chmod 0755 "$BIN"
	ip netns add "$NS"
	ip -n "$NS" link set lo up
	local -a p
	mapfile -d '' p < <(props)
	echo "== TestHarnessExtras as nmb-adblock under $(basename "$UNIT")"
	systemd-run --quiet --wait --pipe --collect "${p[@]}" -p "NetworkNamespacePath=/run/netns/$NS" \
		-p "Environment=NMB_ADBLOCK_HARNESS=extras NMB_TESTBED_TIERS=harness" -p "ReadOnlyPaths=$BIN" \
		"$BIN/serve.test" -test.run '^TestHarnessExtras$' -test.v -test.count=1
	echo "adblock extras harness: passed"
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
