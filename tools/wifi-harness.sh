#!/bin/bash
# The Wi-Fi station's root harness (brief N-07): two mac80211_hwsim radios in two network
# namespaces; an access point (wpa_supplicant in AP mode, WPA2/WPA3-Personal) in one, the
# station (TestHarnessStation, the real wpa_supplicant over its control socket) in the other.
#
#   tools/wifi-harness.sh build        as the user: builds the test binary
#   sudo tools/wifi-harness.sh run     as root
#
# It leaves nothing behind: the namespaces go, and the module is unloaded when it was not
# loaded before. No interface of the machine is touched (the radios are new ones).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=$ROOT/build/wifi-harness
RUN=/run/nmb-wifi-harness
NS_AP=nmbw-ap
NS_STA=nmbw-sta
LOADED=""
AP_PID=""

build() {
	mkdir -p "$OUT"
	(cd "$ROOT" && go test -c -o "$OUT/wifi.test" ./internal/netd/wifi)
	echo "built $OUT/wifi.test; now: sudo $0 run"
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
	[ "$(id -u)" = 0 ] || { echo "run needs root (sudo)" >&2; exit 2; }
	[ -x "$OUT/wifi.test" ] || { echo "run '$0 build' first" >&2; exit 2; }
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
	mkdir -m 0700 "$RUN"
	install -m 0755 "$OUT/wifi.test" "$RUN/wifi.test"
	cat >"$RUN/ap.conf" <<C
ctrl_interface=$RUN/apctl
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
	ip netns exec "$NS_AP" "$bin" -i "$ap" -D nl80211 -c "$RUN/ap.conf" >"$RUN/ap.log" 2>&1 &
	AP_PID=$!
	sleep 2
	local rc=0
	ip netns exec "$NS_STA" env NMB_WIFI_HARNESS="$sta" NMB_WIFI_BIN="$bin" HOME="$RUN" TMPDIR="$RUN" \
		"$RUN/wifi.test" -test.run '^TestHarnessStation$' -test.v -test.count=1 || rc=$?
	echo "--- access point log (tail)"
	tail -5 "$RUN/ap.log"
	if [ "$rc" = 0 ]; then echo "PASS: station joined the WPA2/WPA3 network over the control socket"; else echo FAIL; exit 1; fi
}

case "${1:-}" in
build) build ;;
run) run ;;
*) echo "usage: $0 build | run" >&2; exit 2 ;;
esac
