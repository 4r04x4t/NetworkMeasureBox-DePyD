#!/bin/bash
# The Wi-Fi station's root harness (brief N-07): two mac80211_hwsim radios in two network
# namespaces; an access point (wpa_supplicant in AP mode, WPA2/WPA3-Personal) in one, the
# station (TestHarnessStation, the real wpa_supplicant over its control socket) in the other,
# run under nmb-netd's own unit sandbox (systemd-run with the [Service] settings of
# packaging/systemd/nmb-netd.service, user nmb-netd), so the exec of wpa_supplicant is proven
# under NoNewPrivileges, the system call filter and ProtectSystem.
#
#   tools/wifi-harness.sh build        as the user: builds the test binary
#   sudo tools/wifi-harness.sh run     as root: the station joins an access point
#   sudo tools/wifi-harness.sh run-ap  as root: netd's access point (mode=2) under the sandbox,
#                                      a plain wpa_supplicant client joins it
#
# It leaves nothing behind: the namespaces go, and the module is unloaded when it was not
# loaded before. No interface of the machine is touched (the radios are new ones).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/wifi-harness
RUN=/run/nmb-wifi-harness
UNIT=$ROOT/packaging/systemd/nmb-netd.service
NS_AP=nmbw-ap
NS_STA=nmbw-sta
LOADED=""
AP_PID=""

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/wifi.test" ./internal/netd/wifi)
	echo "built $OUT/wifi.test; now: sudo $0 run"
}

# props prints one -p argument per setting of the unit's [Service] section, except the ones that
# would touch the running nmb-netd (its folders) or are the service's own start.
props() {
	awk '/^\[Service\]/{s=1; next} /^\[/{s=0} s && /^[A-Za-z]+=/' "$UNIT" |
		grep -Ev '^(ExecStart|ExecStartPre|ExecReload|Type|Restart|RestartSec|RuntimeDirectory|RuntimeDirectoryMode|StateDirectory|StateDirectoryMode)=' |
		while IFS= read -r line; do printf -- '-p\0%s\0' "$line"; done
}

cleanup() {
	set +e
	[ -n "$AP_PID" ] && kill "$AP_PID" 2>/dev/null && wait "$AP_PID" 2>/dev/null
	ip netns del "$NS_STA" 2>/dev/null
	ip netns del "$NS_AP" 2>/dev/null
	rm -rf "$RUN"
	[ -z "$LOADED" ] && sleep 1 && modprobe -r mac80211_hwsim 2>/dev/null
}

run() {
	local role=${1:-sta}
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -x "$OUT/wifi.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
	id nmb-netd >/dev/null || { echo "no nmb-netd user: install packaging/sysusers.d/nmb-netd.conf" >&2; exit 2; }
	local bin
	bin=$(command -v wpa_supplicant || ls /usr/sbin/wpa_supplicant)
	if grep -q '^mac80211_hwsim ' /proc/modules; then LOADED=1; echo "mac80211_hwsim already loaded: refused" >&2; exit 2; fi
	trap cleanup EXIT
	modprobe mac80211_hwsim radios=2
	sleep 1
	local -a phys
	mapfile -t phys < <(for p in /sys/class/ieee80211/*; do [ -d "$p/device/driver" ] && readlink "$p/device/driver" | grep -q hwsim && basename "$p"; done)
	[ "${#phys[@]}" = 2 ] || { echo "want 2 hwsim radios, got ${phys[*]}" >&2; exit 1; }
	ip netns add "$NS_AP"
	ip netns add "$NS_STA"
	iw phy "${phys[0]}" set netns name "$NS_AP"
	iw phy "${phys[1]}" set netns name "$NS_STA"
	local ap sta
	ap=$(ip netns exec "$NS_AP" ls /sys/class/net | grep -v '^lo$' | head -1)
	sta=$(ip netns exec "$NS_STA" ls /sys/class/net | grep -v '^lo$' | head -1)
	ip -n "$NS_AP" link set "$ap" up
	ip -n "$NS_STA" link set "$sta" up
	mkdir -m 0755 "$RUN"
	install -m 0755 "$OUT/wifi.test" "$RUN/wifi.test"
	if command -v selinuxenabled >/dev/null && selinuxenabled; then
		chcon -t bin_t "$RUN/wifi.test"
	fi
	cat >"$RUN/ap.conf" <<C
ctrl_interface=$RUN/ap/ctl
country=HU
sae_pwe=2
network={
	ssid="nmb harness"
	mode=2
	frequency=2412
	key_mgmt=WPA-PSK SAE
	ieee80211w=1
	psk="harness pass 1"
	sae_password="harness pass 1"
	proto=RSN
	pairwise=CCMP
	group=CCMP
}
C
	mkdir -m 0700 "$RUN/ap"
	if [ "$role" = ap ]; then # the other side is the client of netd's access point
		cat >"$RUN/ap.conf" <<C
ctrl_interface=$RUN/ap/ctl
country=HU
sae_pwe=2
network={
	ssid="nmb ap"
	key_mgmt=SAE
	sae_password="harness pass 1"
	ieee80211w=2
	scan_ssid=1
}
C
	fi
	ip netns exec "$NS_AP" "$bin" -i "$ap" -D nl80211 -c "$RUN/ap.conf" >"$RUN/ap.log" 2>&1 &
	AP_PID=$!
	sleep 2
	local rc=0
	local -a p
	mapfile -d '' p < <(props)
	local test='^TestHarnessStation$' apside=""
	if [ "$role" = ap ]; then test='^TestHarnessAP$' apside=$sta sta=""; fi
	systemd-run --quiet --wait --pipe --collect --unit=nmb-wifi-harness-sta \
		-p NetworkNamespacePath="/run/netns/$NS_STA" "${p[@]}" \
		--setenv=NMB_TESTBED_TIERS=harness --setenv=NMB_WIFI_HARNESS="$sta" --setenv=NMB_WIFI_HARNESS_AP="$apside" --setenv=NMB_WIFI_BIN="$bin" --setenv=HOME=/tmp --setenv=TMPDIR=/tmp \
		"$RUN/wifi.test" -test.run "$test" -test.v -test.count=1 || rc=$?
	echo "--- other side's log (tail)"
	tail -5 "$RUN/ap.log"
	if [ "$rc" = 0 ]; then echo "PASS ($role): WPA2/WPA3 over the control socket, under the nmb-netd unit sandbox"; else echo FAIL; exit 1; fi
}

case "${1:-}" in
build) build ;;
run) run sta ;;
run-ap) run ap ;;
*) echo "usage: $0 build | run | run-ap" >&2; exit 2 ;;
esac
