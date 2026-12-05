#!/bin/bash
# The PPPoE kernel session's root harness (package N-pppoe). The namespace tier cannot open
# /dev/ppp (ppp_open wants CAP_NET_ADMIN in the first user namespace) and refuses root, so this
# runs the kernel path for real, once, by hand:
#
#   tools/pppoe-harness.sh build        as the user: builds the test binary into build/pppoe-harness
#   sudo tools/pppoe-harness.sh run     as root: two network namespaces joined by a veth pair; the
#                                       fake concentrator (TestHarnessAC) as root in one, the box's
#                                       side (TestHarnessBox) in the other under nmb-netd's own
#                                       unit sandbox (systemd-run with the [Service] settings of
#                                       packaging/systemd/nmb-netd.service, user nmb-netd)
#
# The run leaves nothing behind: the namespaces, the run folder and /dev/ppp's owner and mode are
# put back, and the ppp modules are unloaded when they were not loaded before. Exit 0: the
# session came up and a datagram went out and back over nmbppp0.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/pppoe-harness
UNIT=$ROOT/packaging/systemd/nmb-netd.service
RUN=/run/nmb-pppoe-harness
NS_BOX=nmbh-box
NS_AC=nmbh-ac

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/pppoe.test" ./internal/netd/pppoe)
	echo "built $OUT/pppoe.test; now: sudo $0 run"
}

# props prints one -p argument per setting of the unit's [Service] section, except the ones that
# would touch the running nmb-netd (its folders) or are the service's own start.
props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$UNIT" |
		grep -Ev '^(ExecStart|ExecStartPre|ExecReload|Type|Restart|RestartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

MODS_BEFORE=""
DEV_STAT=""
AC_PID=""

cleanup() {
	set +e
	[ -n "$AC_PID" ] && kill "$AC_PID" 2>/dev/null && wait "$AC_PID" 2>/dev/null
	ip netns del "$NS_BOX" 2>/dev/null
	ip netns del "$NS_AC" 2>/dev/null
	rm -rf "$RUN"
	if [ -n "$DEV_STAT" ]; then
		chown "${DEV_STAT%:*}" /dev/ppp
		chmod "${DEV_STAT##*:}" /dev/ppp
	fi
	for m in pppoe pppox ppp_generic slhc; do
		if ! grep -qw "$m" <<<"$MODS_BEFORE" && grep -q "^$m " /proc/modules; then
			modprobe -r "$m" 2>/dev/null
		fi
	done
}

run() {
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -x "$OUT/pppoe.test" ] || { echo "no $OUT/pppoe.test: run '$0 build' first" >&2; exit 2; }
	id nmb-netd >/dev/null || { echo "no nmb-netd user: install packaging/sysusers.d/nmb-netd.conf" >&2; exit 2; }
	[ -e /dev/ppp ] || { echo "no /dev/ppp on this kernel" >&2; exit 2; }
	MODS_BEFORE=$(cut -d' ' -f1 /proc/modules | tr '\n' ' ')
	DEV_STAT="$(stat -c '%u:%g' /dev/ppp):$(stat -c '%a' /dev/ppp)"
	trap cleanup EXIT
	# packaging/udev/60-nmb-netd-ppp.rules, for this run only
	chgrp nmb-netd /dev/ppp
	chmod 0660 /dev/ppp

	mkdir -p "$RUN"
	chmod 0755 "$RUN"
	install -m 0755 "$OUT/pppoe.test" "$RUN/pppoe.test"
	# SELinux: a program in /run runs in init_t, which may not make a pppox socket; the installed
	# nmb-netd is bin_t (unconfined_service_t), so the harness's binary gets that type too.
	if command -v selinuxenabled >/dev/null && selinuxenabled; then
		chcon -t bin_t "$RUN/pppoe.test"
	fi
	ip netns add "$NS_BOX"
	ip netns add "$NS_AC"
	ip link add box0 netns "$NS_BOX" type veth peer name ac0 netns "$NS_AC"
	for ns in "$NS_BOX" "$NS_AC"; do ip -n "$ns" link set lo up; done
	ip -n "$NS_BOX" link set box0 up
	ip -n "$NS_AC" link set ac0 up

	mkdir -m 0700 "$RUN/ac"
	ip netns exec "$NS_AC" env NMB_TESTBED_TIERS=harness NMB_PPPOE_HARNESS=ac HOME="$RUN/ac" TMPDIR="$RUN/ac" \
		"$RUN/pppoe.test" -test.run '^TestHarnessAC$' -test.v -test.count=1 >"$RUN/ac.log" 2>&1 &
	AC_PID=$!

	local -a p
	mapfile -d '' p < <(props)
	local rc=0
	systemd-run --quiet --wait --pipe --collect --unit=nmb-pppoe-harness-box \
		-p NetworkNamespacePath="/run/netns/$NS_BOX" "${p[@]}" \
		--setenv=NMB_TESTBED_TIERS=harness --setenv=NMB_PPPOE_HARNESS=box --setenv=HOME=/tmp --setenv=TMPDIR=/tmp \
		"$RUN/pppoe.test" -test.run '^TestHarnessBox$' -test.v -test.count=1 || rc=$?
	local acrc=0
	wait "$AC_PID" || acrc=$?
	AC_PID=""
	echo "--- concentrator (exit $acrc)"
	cat "$RUN/ac.log"
	echo "--- box under nmb-netd's sandbox (exit $rc)"
	if [ "$rc" = 0 ] && [ "$acrc" = 0 ]; then
		echo "PASS: kernel PPPoE session up, datagram out and back over nmbppp0"
	else
		echo "FAIL"
		exit 1
	fi
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
