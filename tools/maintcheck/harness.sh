#!/usr/bin/env bash
# Runs nmb-maint-apply under the real nmb-maint.service sandbox (package G6) without touching the
# host: the unit copy lives in /run/systemd/system, gets PrivateNetwork=yes (the net.ipv4.tcp_*
# keys it changes are those of a throw-away network namespace), a tmpfs over /var/lib/nmbd with the
# request bound in, and its state folder bound from /run. Needs root (sudo). Usage:
#   sudo tools/maintcheck/harness.sh path/to/nmb-maint-apply path/to/repo
set -euo pipefail
bin=$1 repo=$2
u=nmb-maint-harness
run=/run/$u
cleanup() { systemctl stop $u.service 2>/dev/null || true; rm -f /run/systemd/system/$u.service; systemctl daemon-reload; rm -rf "$run"; }
trap cleanup EXIT
mkdir -p "$run/state" && chmod 0755 "$run/state"
install -m 0755 "$bin" "$run/nmb-maint-apply"
sed -e "s#^ExecStart=.*#ExecStart=$run/nmb-maint-apply#" -e '/^StateDirectory/d' "$repo/packaging/systemd/nmb-maint.service" > /run/systemd/system/$u.service
cat >> /run/systemd/system/$u.service <<EOT
PrivateNetwork=yes
TemporaryFileSystem=/var/lib/nmbd /var/lib/nmb-maint
BindReadOnlyPaths=$run/want:/var/lib/nmbd/maint/want
BindPaths=$run/state:/var/lib/nmb-maint
EOT
systemctl daemon-reload
step() { # $1 request json; prints the status's result fields
  printf '%s' "$1" > "$run/want"
  systemctl start $u.service || true
  python3 -c 'import json,sys; s=json.load(open(sys.argv[1])); t=s["sysctl"]; print(s.get("last_action",""), s.get("last_result",""), s.get("reason",""), "|", t["current"].get("net.ipv4.tcp_rmem"), t["current"].get("net.ipv4.tcp_mtu_probing"), "| backup", sorted(t.get("backup") or {}), "| svc", len(s["services"]), "dns", s["dns"], "sync", s["time_sync"], "fw", len(s["drivers"]["missing_firmware"]), "unbound", len(s["drivers"]["unbound"]))' "$run/state/status.json"
}
step '{"id":"0000000000000001","action":"audit"}'
step '{"id":"0000000000000002","action":"sysctl_apply","sysctl":{"net.ipv4.tcp_rmem":"4096 131072 33554432","net.ipv4.tcp_mtu_probing":"1"}}'
step '{"id":"0000000000000003","action":"sysctl_apply","sysctl":{"kernel.core_pattern":"|/tmp/x"}}'
step '{"id":"0000000000000004","action":"sysctl_revert"}'
step '{"id":"0000000000000005","action":"sysctl_revert"}'
ls -l "$run/state"
echo "host tcp_rmem unchanged: $(cat /proc/sys/net/ipv4/tcp_rmem)"
journalctl -u $u.service -o cat --no-pager -n 12 | grep 'nmb-maint-apply' || true
