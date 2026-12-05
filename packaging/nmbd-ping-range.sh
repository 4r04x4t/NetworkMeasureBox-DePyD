#!/bin/sh
# Install step of the native measuring daemon (package P-10a, brief 2.4; verifier finding F1):
# the probe of nmbd uses the datagram ICMP ("ping") socket, which the kernel gives only to
# groups inside net.ipv4.ping_group_range (kernel Documentation/networking/ip-sysctl.rst).
#
# This script never widens the range to everyone and never narrows or replaces a range an
# administrator or the distribution has set:
#   - the present range already holds the group of user nmbd: nothing is changed (exit 0);
#   - the present range is the kernel's default "1 0" (no group at all): a drop-in is written
#     that gives the socket to that one group, "GID GID", and it is loaded (exit 0);
#   - any other range: nothing is changed; the administrator must decide (exit 3). Until then
#     the daemon runs and its status says probe: icmp_not_permitted.
#
# Usage (as root, after systemd-sysusers made the user):
#   nmbd-ping-range.sh
# For the tests (tools/general/ping-range-cases.sh), with made-up files and no sysctl call:
#   nmbd-ping-range.sh --gid N --range-file FILE --dropin-dir DIR --no-load
# Exit: 0 the group has the socket (already, or by the new drop-in), 3 the administrator must
# decide, 2 wrong use or a value that cannot be read.
set -eu

GID=
RANGE_FILE=/proc/sys/net/ipv4/ping_group_range
DROPIN_DIR=/etc/sysctl.d
DROPIN_NAME=90-nmbd-ping.conf
LOAD=yes

die() {
	printf 'nmbd-ping-range: %s\n' "$1" >&2
	exit 2
}

# is_number TEXT: decimal digits only, at most ten of them.
is_number() {
	case "$1" in
	'' | *[!0-9]* | ???????????*) return 1 ;;
	esac
	return 0
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	--gid) [ "$#" -ge 2 ] || die 'no value after --gid'; GID=$2; shift 2 ;;
	--range-file) [ "$#" -ge 2 ] || die 'no value after --range-file'; RANGE_FILE=$2; shift 2 ;;
	--dropin-dir) [ "$#" -ge 2 ] || die 'no value after --dropin-dir'; DROPIN_DIR=$2; shift 2 ;;
	--no-load) LOAD=no; shift ;;
	*) die 'usage: nmbd-ping-range.sh [--gid N --range-file FILE --dropin-dir DIR --no-load]' ;;
	esac
done

if [ -z "$GID" ]; then
	GID=$(id -g nmbd 2>/dev/null) || die 'there is no user nmbd (run systemd-sysusers first)'
fi
is_number "$GID" || die 'the group id is not a number'
[ "$GID" -ne 0 ] || die 'the group of user nmbd is root: nothing is done'

[ -r "$RANGE_FILE" ] || die 'the present range cannot be read'
read -r LOW HIGH REST <"$RANGE_FILE" || true
if ! is_number "${LOW:-}" || ! is_number "${HIGH:-}" || [ -n "${REST:-}" ]; then
	die 'the present range is not two numbers'
fi

if [ "$LOW" -le "$GID" ] && [ "$GID" -le "$HIGH" ]; then
	printf 'nmbd-ping-range: unchanged: the range %s %s holds group %s\n' "$LOW" "$HIGH" "$GID"
	exit 0
fi

if [ "$LOW" -ne 1 ] || [ "$HIGH" -ne 0 ]; then
	printf 'nmbd-ping-range: unchanged: the range is %s %s and does not hold group %s.\n' "$LOW" "$HIGH" "$GID" >&2
	printf 'nmbd-ping-range: it was set by the distribution or an administrator; decide yourself whether to\n' >&2
	printf 'nmbd-ping-range: extend net.ipv4.ping_group_range to that group. Until then nmbd cannot ping\n' >&2
	printf 'nmbd-ping-range: (its status says probe: icmp_not_permitted).\n' >&2
	exit 3
fi

[ -d "$DROPIN_DIR" ] || die 'the drop-in folder is missing'
TMP=$DROPIN_DIR/.$DROPIN_NAME.$$
trap 'rm -f -- "$TMP"' EXIT
umask 022
{
	printf '# Written by nmbd-ping-range.sh: the datagram ICMP socket for the group of user nmbd only.\n'
	printf '# The kernel default "1 0" gives it to nobody. Remove this file with the package.\n'
	printf 'net.ipv4.ping_group_range = %s %s\n' "$GID" "$GID"
} >"$TMP"
mv -f -- "$TMP" "$DROPIN_DIR/$DROPIN_NAME"
trap - EXIT
if [ "$LOAD" = yes ]; then
	sysctl -q -p "$DROPIN_DIR/$DROPIN_NAME"
fi
printf 'nmbd-ping-range: written: %s gives the socket to group %s only\n' "$DROPIN_NAME" "$GID"
