#!/usr/bin/env bash
# The cases of packaging/nmbd-ping-range.sh (package P-10a, verifier finding F1) with made-up
# range files in a throw-away folder: no sysctl is read or set, nothing outside the folder is
# touched. Each case: the present range, the group, the wanted exit code, and whether a drop-in
# must exist afterwards and with what line.
# Usage: tools/general/ping-range-cases.sh (from the repository root).   Exit: 0 all cases, 1 not.
set -euo pipefail

readonly SCRIPT=packaging/nmbd-ping-range.sh
readonly DROPIN=90-nmbd-ping.conf
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
failed=0

fail() {
	printf 'FAIL %s\n' "$1"
	failed=1
}

# run_case NAME RANGE-TEXT GID WANT-EXIT WANT-LINE ("" = no drop-in)
run_case() {
	local name=$1 range=$2 gid=$3 want=$4 line=$5 dir="$work/$1" rc=0 out
	mkdir -p -- "$dir/sysctl.d"
	printf '%b' "$range" >"$dir/range"
	out=$(sh "$SCRIPT" --gid "$gid" --range-file "$dir/range" --dropin-dir "$dir/sysctl.d" --no-load 2>&1) || rc=$?
	[ "$rc" -eq "$want" ] || fail "$name: exit $rc, want $want ($out)"
	if [ -z "$line" ]; then
		[ -z "$(ls -A -- "$dir/sysctl.d")" ] || fail "$name: a file was written: $(ls -A -- "$dir/sysctl.d")"
	else
		[ "$(grep -v '^#' -- "$dir/sysctl.d/$DROPIN" 2>/dev/null)" = "$line" ] || fail "$name: drop-in is not exactly \"$line\""
		[ "$(ls -A -- "$dir/sysctl.d")" = "$DROPIN" ] || fail "$name: more than the drop-in: $(ls -A -- "$dir/sysctl.d")"
		[ "$(stat -c %a -- "$dir/sysctl.d/$DROPIN")" = 644 ] || fail "$name: drop-in mode"
	fi
	[ "$(printf '%b' "$range")" = "$(cat -- "$dir/range")" ] || fail "$name: the range file was changed"
	printf 'case %-28s exit %s\n' "$name" "$rc"
}

# the range already holds the group: nothing changes
run_case holds-all '0\t2147483647\n' 372 0 ''
run_case holds-exact '372\t372\n' 372 0 ''
run_case holds-low-edge '372 999\n' 372 0 ''
run_case holds-high-edge '100 372\n' 372 0 ''
# the kernel default: the one group, never everyone
run_case kernel-default '1\t0\n' 372 0 'net.ipv4.ping_group_range = 372 372'
run_case kernel-default-other-gid '1 0\n' 990 0 'net.ipv4.ping_group_range = 990 990'
# a range of the distribution or an administrator that leaves the group out: hands off
run_case admin-below '0\t100\n' 372 3 ''
run_case admin-above '1000 2000\n' 372 3 ''
run_case admin-one-group '5 5\n' 372 3 ''
run_case admin-empty-other '2 1\n' 372 3 ''
# values that cannot be trusted: nothing is done
run_case not-numbers 'a b\n' 372 2 ''
run_case three-numbers '1 0 7\n' 372 2 ''
run_case one-number '1\n' 372 2 ''
run_case empty '' 372 2 ''
run_case negative '-1 0\n' 372 2 ''
run_case gid-root '1 0\n' 0 2 ''
run_case gid-text '1 0\n' nmbd 2 ''
run_case gid-injection '1 0\n' '372 0' 2 ''
run_case gid-negative '1 0\n' -5 2 ''

# a missing range file, a missing drop-in folder, an unknown option
rc=0
sh "$SCRIPT" --gid 372 --range-file "$work/none" --dropin-dir "$work" --no-load >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "missing range file: exit $rc"
rc=0
printf '1 0\n' >"$work/r"
sh "$SCRIPT" --gid 372 --range-file "$work/r" --dropin-dir "$work/nodir" --no-load >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "missing drop-in folder: exit $rc"
[ ! -e "$work/nodir" ] || fail "the missing drop-in folder was made"
rc=0
sh "$SCRIPT" --widen >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "unknown option: exit $rc"

# the script itself never names a range for everyone
if grep -nE 'ping_group_range *= *0|2147483647' -- "$SCRIPT"; then fail 'the script names a range for everyone'; fi
# no temporary file is left in a drop-in folder
[ -z "$(find "$work" -name '.*' -type f)" ] || fail "a temporary file was left: $(find "$work" -name '.*' -type f)"

[ "$failed" -eq 0 ] || exit 1
printf 'ping-range: all cases ok\n'
