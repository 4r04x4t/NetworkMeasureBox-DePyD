#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# The way back of install.sh: remove the optional parts NMB placed (through the root helper, as
# the web page does), stop and disable nmbd.service and nmb-components.path, remove the units,
# the kit, the user and
# group nmbd, its folders and files, put every backed-up file back, set net.ipv4.ping_group_range
# back, and prove that every path install.sh touched is as the pre-install record says.
# The data of /var/lib/nmbd is kept as a copy in the backup folder first.
#
# Usage:  sudo ./uninstall.sh [--dry-run]       Test harness only: --root DIR
# Never touched: the remote login service, the packet filter or any network setting, other
# units. Distro packages a part pulled in (iperf3, openvpn, tailscale) stay.
# Exit: 0 the system equals the pre-install record; 1 a difference remains (listed).
set -euo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
# shellcheck source=choose.sh
. "$HERE/choose.sh"

ROOT='' DRY=0 FAKE=0
while [ "$#" -gt 0 ]; do
	case "$1" in
	--dry-run) DRY=1; shift ;;
	--root) ROOT=${2:?}; FAKE=1; shift 2 ;;
	*) die "unknown option $1 (usage: uninstall.sh [--dry-run])" ;;
	esac
done
paths_init
need_root

if [ -e "$ROOT$POINTER" ] && [ ! -r "$ROOT$POINTER" ]; then die "the install record $POINTER is root only: run with sudo (--dry-run changes nothing)"; fi
[ -s "$ROOT$POINTER" ] || die "no install record ($POINTER): nothing installed by install.sh"
BK=$(cat "$ROOT$POINTER")
MAN=$ROOT$BK/manifest.tsv
[ -s "$MAN" ] || die "the pre-install record $BK/manifest.tsv is missing"
TS=$(date -u +%Y%m%dT%H%M%SZ)
say "way back from the record $BK"

# 1. the parts NMB placed (binaries, units, sysusers files), each with the helper's own backup.
remove_parts() {
	local id rc
	[ -x "$ROOT$LIBDIR/$COMP_HELPER" ] || return 0
	for id in $(cat_installable); do
		[ -n "$(cat_get "$id" 3)$(cat_get "$id" 4)" ] || continue
		if [ "$FAKE" = 1 ]; then
			say "[fake root] would run: $LIBDIR/$COMP_HELPER remove $id"
			continue
		fi
		rc=0
		act "$LIBDIR/$COMP_HELPER" remove "$id" || rc=$?
		case "$rc" in
		0) say "part $id removed" ;;
		3) ;; # not installed
		*) warn "part $id: remove failed (exit $rc; see $COMP_STATE/audit.log)" ;;
		esac
	done
}
remove_parts

# 2. stop and disable (only these units: nmbd's, the kit's and the base services').
for u in $(base_enabled) $(base_units) "$COMP_PATH_UNIT" "$UNIT"; do
	if systemctl is-active --quiet "$u" 2>/dev/null; then act systemctl stop "$u"; fi
	if systemctl is-enabled --quiet "$u" 2>/dev/null; then act systemctl disable "$u"; fi
done

# 3. keep the measured data.
if [ -d "$ROOT/var/lib/nmbd" ]; then
	act cp -a -- "$ROOT/var/lib/nmbd" "$ROOT$BK/data-var-lib-nmbd-$TS"
fi
if [ -e "$ROOT/etc/nmb/web-login" ] && [ ! -e "$ROOT$BK/files/etc/nmb/web-login" ]; then
	say 'the web password hash /etc/nmb/web-login is removed with /etc/nmb (it was set after the install)'
fi

# 4. user and group (made by systemd-sysusers).
if [ -n "$(user_line nmbd)" ] && ! grep -q '^user:nmbd:' "$ROOT$BK/users.txt"; then
	if [ "$FAKE" = 1 ]; then act userdel --root "$ROOT" nmbd; else act userdel nmbd; fi
fi
if [ -n "$(group_line nmbd)" ] && ! grep -q '^group:nmbd:' "$ROOT$BK/users.txt"; then
	if [ "$FAKE" = 1 ]; then act groupdel --root "$ROOT" nmbd; else act groupdel nmbd; fi
fi

# 4a. the base services' users (nmb-netd, nmb-ookla), when the pre-install passwd lacked them.
for n in nmb-netd nmb-ookla; do
	if [ -z "$(user_line "$n")" ] || grep -q "^$n:" "$ROOT$BK/files/etc/passwd" 2>/dev/null; then continue; fi
	if [ "$FAKE" = 1 ]; then act userdel --root "$ROOT" "$n"; else act userdel "$n"; fi
	if [ -n "$(group_line "$n")" ]; then
		if [ "$FAKE" = 1 ]; then act groupdel --root "$ROOT" "$n"; else act groupdel "$n"; fi
	fi
done

# 4b. the local SELinux rule of install.sh (selinux_step).
if [ "$FAKE" = 0 ] && command -v semanage >/dev/null 2>&1 && semanage fcontext -l -C 2>/dev/null | grep -q "^${BINDIR}/nmbd[[:space:]]"; then
	act semanage fcontext -d -- "$BINDIR/nmbd"
fi

# 5. every touched path back to its record: absent before -> removed; there before -> the copy.
# shellcheck disable=SC2094
#    The account files are not overwritten when they differ after userdel (they may hold later
#    changes); the check below lists them instead.
while IFS=$'\t' read -r p kind _; do
	case "$p" in /etc/passwd | /etc/group | /etc/shadow | /etc/gshadow) continue ;; esac
	if [ "$kind" = absent ]; then
		if [ -e "$ROOT$p" ] || [ -L "$ROOT$p" ]; then act rm -rf -- "$ROOT$p"; fi
	elif [ "$(state "$p")" != "$(grep -F -- "$p"$'\t' "$MAN" | head -n1)" ]; then
		act rm -rf -- "$ROOT$p"
		act cp -a -- "$ROOT$BK/files$p" "$ROOT$p"
	fi
done <"$MAN"
act systemctl daemon-reload

# 6. the sysctl value.
OLD=$(cat "$ROOT$BK/ping_group_range")
NOW=$(ping_range || echo '?')
if [ "$NOW" != "$OLD" ]; then
	if [ "$FAKE" = 1 ]; then
		# shellcheck disable=SC2016
		act sh -c 'printf "%s\n" "$1" >"$2"' _ "$OLD" "$ROOT/proc/sys/net/ipv4/ping_group_range"
	else
		act sysctl -q -w "net.ipv4.ping_group_range=$OLD"
	fi
fi

if [ "$DRY" = 1 ]; then say 'dry run done: nothing was changed'; exit 0; fi

# 7. proof.
DIFF=0
while IFS= read -r line; do
	p=${line%%$'\t'*}
	now=$(state "$p")
	if [ "$now" != "$line" ]; then
		printf 'nmb-install: DIFFERS: %s\n   before: %s\n   now:    %s\n' "$p" "$line" "$now" >&2
		DIFF=1
	fi
done <"$MAN"
NOW=$(ping_range || echo '?')
if [ "$NOW" != "$OLD" ]; then printf 'nmb-install: DIFFERS: ping_group_range was %s, is %s\n' "$OLD" "$NOW" >&2; DIFF=1; fi
U=$(printf 'user:%s\ngroup:%s\nuid%s:%s\ngid%s:%s\n' "$(user_line nmbd)" "$(group_line nmbd)" "$NMB_UID" "$(uid_line "$NMB_UID")" "$NMB_UID" "$(gid_line "$NMB_UID")")
if [ "$U" != "$(cat "$ROOT$BK/users.txt")" ]; then printf 'nmb-install: DIFFERS: users/groups nmbd, %s\n' "$NMB_UID" >&2; DIFF=1; fi
if [ "$FAKE" = 0 ] && ! remote_login_ok; then warn 'the remote login service is not active or port 22 does not listen'; fi

if [ "$DIFF" = 0 ]; then
	rm -f -- "$ROOT$POINTER"
	say "the system equals the pre-install record (files, hashes, modes, owners, sysctl, users)."
	say "kept: $BK (record, backups, data copy); the journal lines of nmbd stay in the journal."
	exit 0
fi
die "differences remain (above); the record stays in $BK"
