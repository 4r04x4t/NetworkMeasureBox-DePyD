#!/usr/bin/env bash
# nmb-ovpn's root harness (brief N-14 5): the controller test binary and the real openvpn program
# run under nmb-ovpn.service's own sandbox (systemd-run with the [Service] settings of
# packaging/systemd/nmb-ovpn.service, user nmb-ovpn or systemd's DynamicUser of that name, so
# nothing under /etc changes) inside a network
# namespace; a real openvpn client in a second namespace connects over a veth pair, is seen,
# deleted and refused again. Nothing is left behind (namespaces, files).
#
#   tools/ovpn-harness.sh build      as the user: builds the test binary
#   sudo tools/ovpn-harness.sh run   as root: the tunnel under the sandbox
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/ovpn-harness
UNIT=$ROOT/packaging/systemd/nmb-ovpn.service
NS=nmbovh-s
NC=nmbovh-c
RUN=/run/nmb-ovpn-harness
HUSER=nmb-ovpn

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/svc.test" ./internal/ovpn/svc)
	echo "built $OUT/svc.test; now: sudo $0 run"
}

props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$UNIT" |
		grep -Ev '^(ExecStart|Type|Restart|RestartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode|User|Group)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

cleanup() {
	if [ -f "$RUN/client.pid" ]; then kill "$(cat "$RUN/client.pid")" 2>/dev/null || true; fi
	ip netns del "$NS" 2>/dev/null || true
	ip netns del "$NC" 2>/dev/null || true
	rm -rf "$RUN"
}

client() {
	for _ in $(seq 60); do [ -f "$RUN/phone.ovpn" ] && break; sleep 1; done
	ip netns exec "$NC" openvpn --config "$RUN/phone.ovpn" --daemon --writepid "$RUN/client.pid" --log "$RUN/client.log"
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -f "$OUT/svc.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
	command -v openvpn >/dev/null || { echo "openvpn not installed" >&2; exit 2; }
	trap cleanup EXIT
	local who=(-p User="$HUSER" -p Group="$HUSER")
	if id "$HUSER" >/dev/null 2>&1; then
		install -d -m 0755 -o "$HUSER" "$RUN"
	else
		who=(-p DynamicUser=yes -p User="$HUSER")
		install -d -m 1777 "$RUN" # the dynamic uid exists only while the unit runs
	fi
	install -m 0755 "$OUT/svc.test" "$RUN/svc.test"
	if command -v selinuxenabled >/dev/null && selinuxenabled; then chcon -t bin_t "$RUN/svc.test"; fi
	ip netns add "$NS"; ip netns add "$NC"
	ip link add nmbovh0 type veth peer name nmbovh1
	ip link set nmbovh0 netns "$NS"; ip link set nmbovh1 netns "$NC"
	ip -n "$NS" addr add 192.0.2.1/24 dev nmbovh0; ip -n "$NS" link set nmbovh0 up; ip -n "$NS" link set lo up
	ip -n "$NC" addr add 192.0.2.2/24 dev nmbovh1; ip -n "$NC" link set nmbovh1 up; ip -n "$NC" link set lo up
	client &
	mapfile -d '' p < <(props)
	local rc=0
	systemd-run --quiet --wait --pipe --collect --unit=nmb-ovpn-harness "${p[@]}" \
		"${who[@]}" -p NetworkNamespacePath=/run/netns/$NS -p ReadWritePaths=$RUN \
		--setenv=NMB_TESTBED_TIERS=harness --setenv=NMB_OVPN_HARNESS=$RUN --setenv=NMB_OVPN_USER=$HUSER --setenv=TMPDIR=/tmp \
		"$RUN/svc.test" -test.run '^TestHarnessTunnel$' -test.v -test.count=1 || rc=$?
	wait || true
	[ -f "$RUN/client.log" ] && tail -n 5 "$RUN/client.log"
	if [ "$rc" = 0 ]; then echo "PASS: tunnel, delete and refusal under the nmb-ovpn unit sandbox"; else echo FAIL; exit 1; fi
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
