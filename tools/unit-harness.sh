#!/usr/bin/env bash
# The units' sandbox harness of package SMALLGAPS (the Logs page's log verbs): each part's tests
# run under its own unit's [Service] settings (systemd-run with the lines of
# packaging/systemd/<unit>, its User=), so the log socket, the log verbs and the update ring are
# proven under NoNewPrivileges, the system call filter, ProtectSystem and the unit's user. It
# installs nothing and leaves nothing behind (/run/nmb-unit-harness is removed).
#
#   tools/unit-harness.sh build      as the user: builds the test binaries
#   sudo tools/unit-harness.sh run   as root: every part under its unit
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/unit-harness
RUN=/run/nmb-unit-harness

# part: name, package, unit file, tests
parts() {
	printf '%s\n' \
		"ookla ./internal/ooklasvc nmb-ookla.service ^TestLogVerbs" \
		"bot ./cmd/nmb-bot nmb-bot.service ^(TestBotLogSocket|TestHarnessBotLogSocketLocked)$" \
		"update ./internal/update nmb-update.service ^TestLogRing" \
		"update-apply ./cmd/nmb-update-apply nmb-update.service ^TestLogRing$" \
		"iperf3 ./internal/iperfsrv/svc nmb-iperf3.service ^TestHarnessUnit$" \
		"capture ./internal/capture nmb-capture.service ^TestHarnessUnit$" \
		"ooni ./internal/oonisvc nmb-ooni.service ^TestHarnessUnit$" \
		"collector ./internal/collector/server nmb-collector.service ^TestHarnessCollectorUnit$" \
		"botact ./internal/botact nmb-botact.service ^TestHarnessUnit$"
}

build() {
	mkdir -p "$OUT"
	while read -r name pkg _ _; do
		(cd "$ROOT" && go test -c -o "$OUT/$name.test" "$pkg")
	done < <(parts)
	echo "built in $OUT; now: sudo $0 run"
}

# props: the unit's [Service] lines as systemd-run -p arguments, without what starts or places
# the service (ExecStart, Type, Restart, its folders, credentials, write paths). A unit user that
# is not installed (sysusers.d not run, as on a build host) runs as DynamicUser=yes instead: same
# sandbox, a fresh uid, nothing written to /etc.
props() {
	local user
	user=$(awk -F= '/^User=/{print $2}' "$1")
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$1" |
		if [ -n "$user" ] && ! getent passwd "$user" >/dev/null; then grep -Ev '^(User|Group)='; echo DynamicUser=yes; else cat; fi |
		grep -Ev '^(ExecStart|ExecStartPre|ExecReload|Type|Restart|RestartSec|TimeoutStartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode|ReadWritePaths|LoadCredential)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

runPart() {
	local name=$1 unit=$2 tests=$3 rc=0
	mapfile -d '' p < <(props "$ROOT/packaging/systemd/$unit")
	systemd-run --quiet --wait --pipe --collect --unit="nmb-unit-harness-$name" "${p[@]}" \
		--setenv=NMB_TESTBED_TIERS=harness --setenv=NMB_UNIT_HARNESS=1 --setenv=HOME=/tmp --setenv=TMPDIR=/tmp \
		"$RUN/$name.test" -test.run "$tests" -test.v -test.count=1 || rc=$?
	if [ "$rc" = 0 ]; then echo "PASS: $name under $unit"; else echo "FAIL: $name under $unit"; fi
	return "$rc"
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	install -d -m 0755 "$RUN"
	local failed=0
	while read -r name _ unit tests; do
		[ -f "$OUT/$name.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
		install -m 0755 "$OUT/$name.test" "$RUN/$name.test"
		if command -v selinuxenabled >/dev/null && selinuxenabled; then chcon -t bin_t "$RUN/$name.test"; fi
		runPart "$name" "$unit" "$tests" || failed=1
	done < <(parts)
	rm -rf "$RUN"
	exit "$failed"
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
