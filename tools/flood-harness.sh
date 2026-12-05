#!/bin/bash
# The flood protection's root harness (package SEC-FLOOD2): TestHarnessFlood (the nmb_flood
# table, router and standalone forms) as user nmb-netd under packaging/systemd/nmb-netd.service's
# [Service] settings, and TestHarnessBucket (nmb-adblock's per-client bucket, ANY refusal and
# source check on the real UDP loop, port 53) as user nmb-adblock under nmb-adblock.service's,
# each in a network namespace of its own (systemd-run NetworkNamespacePath), so the running
# services and the machine's firewall are never touched.
#
#   tools/flood-harness.sh build    as the user: builds the two test binaries
#   sudo tools/flood-harness.sh run as root: runs both under the units' sandboxes
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/flood-harness
NS=nmbflood

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/firewall.test" ./internal/netd/firewall)
	(cd "$ROOT" && go test -c -o "$OUT/serve.test" ./internal/adblock/serve)
	chmod 0755 "$OUT" "$OUT"/*.test
	echo "built $OUT; now: sudo $0 run"
}

# props prints one -p argument per [Service] setting of unit $1, without the ones that would
# touch the running service (its folders) or are the service's own start.
props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$1" |
		grep -Ev '^(ExecStart|ExecStartPre|ExecReload|Type|Restart|RestartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode|ConfigurationDirectory|LoadCredential|ConditionPathExists|PrivateNetwork|NetworkNamespacePath|WatchdogSec|NotifyAccess)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

cleanup() {
	set +e
	ip netns del "$NS" 2>/dev/null
}

one() { # unit test-binary test-name harness-value
	local unit=$ROOT/packaging/systemd/$1.service
	local -a p
	mapfile -d '' p < <(props "$unit")
	echo "== $3 as $1 under $(basename "$unit")"
	systemd-run --quiet --wait --pipe --collect "${p[@]}" -p "NetworkNamespacePath=/run/netns/$NS" \
		-p "Environment=NMB_FLOOD_HARNESS=$4 NMB_TESTBED_TIERS=harness" -p "ReadOnlyPaths=$OUT" \
		"$OUT/$2" -test.run "^$3\$" -test.v -test.count=1
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	if ! [ -x "$OUT/firewall.test" ] || ! [ -x "$OUT/serve.test" ]; then echo "run '$0 build' first" >&2; exit 2; fi
	if ! id nmb-netd >/dev/null || ! id nmb-adblock >/dev/null; then echo "the nmb-netd and nmb-adblock users are needed" >&2; exit 2; fi
	trap cleanup EXIT
	ip netns add "$NS"
	ip -n "$NS" link set lo up
	ip -n "$NS" link add wan0 type dummy
	ip -n "$NS" link add lan0 type dummy
	ip -n "$NS" link set wan0 up
	ip -n "$NS" link set lan0 up
	one nmb-netd firewall.test TestHarnessFlood netd
	one nmb-adblock serve.test TestHarnessBucket adblock
	echo "flood harness: both passed"
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
