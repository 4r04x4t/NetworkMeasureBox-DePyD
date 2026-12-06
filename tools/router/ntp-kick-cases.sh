#!/usr/bin/env bash
# ntp-kick (package RTGAPS): /etc/hotplug.d/iface/55-nmb-ntp as it ships, its paths moved into a
# scratch folder, run in the PC's sh: wan/lan ifup with an unsynced clock restarts sysntpd once,
# a second event inside the hold does not, a synced clock, another interface or ifdown never do,
# and the ntp hook 90-nmbd turns the marker synced on the step that follows.
# Usage: tools/router/ntp-kick-cases.sh   Exit: 0 all cases passed, 1 a case failed.
set -euo pipefail
HERE="$(dirname -- "${BASH_SOURCE[0]}")"
HOOK="$HERE/image-files/etc/hotplug.d/iface/55-nmb-ntp"
NTPHOOK="$HERE/files/etc/hotplug.d/ntp/90-nmbd"
t=$(mktemp -d); trap 'rm -rf -- "$t"' EXIT
cat >"$t/sysntpd" <<'S'
#!/bin/sh
echo "$1" >>"${0%/*}/calls"
S
chmod +x "$t/sysntpd"
mkdir "$t/bin"; printf '#!/bin/sh\n:\n' >"$t/bin/logger"; chmod +x "$t/bin/logger"
sed -e "s|^NMB_NTP_MARK=.*|NMB_NTP_MARK=$t/mark|; s|^NMB_NTP_LAST=.*|NMB_NTP_LAST=$t/last|; s|^NMB_NTP_INIT=.*|NMB_NTP_INIT=$t/sysntpd|" \
	-- "$HOOK" >"$t/hook"
sed -e "s|^marker=.*|marker=$t/mark|" -- "$NTPHOOK" >"$t/ntphook"
if ! grep -q "$t/sysntpd" "$t/hook" || ! grep -q "marker=$t/mark" "$t/ntphook"; then echo "FAIL paths not moved"; exit 1; fi
rc=0
ev() { INTERFACE=$1 ACTION=$2 PATH="$t/bin:$PATH" sh "$t/hook"; }
calls() { [ -f "$t/calls" ] && wc -l <"$t/calls" || echo 0; }
want() { # N WHAT
	if [ "$(calls)" -eq "$1" ]; then echo "ok   $2"; else echo "FAIL $2: want $1 restarts, got $(calls)"; rc=1; fi
}
ev wan ifdown; want 0 'wan ifdown'
ev wwan ifup; want 0 'other interface'
ev wan ifup; want 1 'wan ifup, unsynced'
ev lan ifup; want 1 'lan ifup inside the hold'
echo 0 >"$t/last"; ev lan ifupdate; want 2 'lan ifupdate after the hold'
echo x >"$t/last"; ev wan ifup; want 3 'bad hold file is ignored'
ACTION=step stratum=3 sh "$t/ntphook"
if [ "$(cat "$t/mark")" = 'stratum=3' ]; then echo 'ok   step marks synced'; else echo 'FAIL marker'; rc=1; fi
echo 0 >"$t/last"; ev wan ifup; want 3 'synced: no restart'
exit "$rc"
