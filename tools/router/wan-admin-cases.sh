#!/usr/bin/env bash
# wan-admin (package RTIMG): the private-subnet check of /etc/hotplug.d/iface/60-nmb-wan-admin,
# the one part that decides whether ssh and the web UI open on the WAN. The function is taken from
# the hook as it ships and run in the PC's sh: RFC 1918 subnets of prefix 8..30 within their
# block pass; public, link-local, CGNAT, default routes, a block wider than its range, and words fail.
# Usage: tools/router/wan-admin-cases.sh   Exit: 0 all cases passed, 1 a case failed.
set -euo pipefail
HOOK="$(dirname -- "${BASH_SOURCE[0]}")/image-files/etc/hotplug.d/iface/60-nmb-wan-admin"
fn=$(sed -n '/^nmb_wan_private() {$/,/^}$/p' -- "$HOOK")
[ -n "$fn" ] || { echo 'wan-admin: nmb_wan_private not found'; exit 1; }
rc=0
check() { # WANT NET
	local got=fail
	sh -c "$fn"$'\n''nmb_wan_private "$1"' sh "$2" && got=pass
	if [ "$got" = "$1" ]; then echo "ok   $2 $1"; else echo "FAIL $2 want $1 got $got"; rc=1; fi
}
for n in 192.168.8.0/24 192.168.0.0/16 10.0.0.0/8 10.1.2.0/30 172.16.0.0/12 172.31.255.0/24; do check pass "$n"; done
for n in 0.0.0.0/0 192.168.0.0/15 172.16.0.0/11 10.0.0.0/7 10.0.0.0/31 8.8.8.0/24 100.64.0.0/10 \
	169.254.0.0/16 172.32.0.0/16 172.15.0.0/16 192.169.0.0/24 192.168.8.0 192.168.8.0/ 192.168.8.0/x '' ; do
	check fail "$n"
done
exit "$rc"
