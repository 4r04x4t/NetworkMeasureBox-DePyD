# shellcheck shell=bash
# shellcheck disable=SC2154,SC2034 # work: set by qemu-user.sh; shim_sysctl_fail: read by its run_shim
# The group range case of user:init (package M-01, decision D1 of docs/briefs/M-01-notes.md),
# sourced by qemu-user.sh. run_shim is qemu-user.sh's; it hands shim_ping (when shim_ping_set) and
# shim_sysctl_fail to the shim's sysctl stub.
set -euo pipefail
# init_ping_range (M-01): the ICMP probe's group range. The kernel's default is set to nmb's gid
# alone (the good fixture's record, qemu-user.init.want); a range that holds the gid already is
# left; any other range, one that cannot be read, and a write that fails are each one line and no
# write of another value; the instance is opened in every case (the daemon reports
# icmp_not_permitted).
init_ping_range() {
	local c out rc bad=0 range want
	for c in held:"0	2147483647":- other:"100	200":"is left as it is" empty:"":"cannot be read" \
		word:"a	b":"cannot be read" setfail:"1	0":"could not be set"; do
		range=${c#*:} want=${range#*:} range=${range%%:*}
		rc=0
		if [ "${c%%:*}" = setfail ]; then shim_sysctl_fail=1; fi
		out=$(shim_ping_set=1 shim_ping=$range run_shim "$work/rundir-ping-${c%%:*}") || rc=$?
		shim_sysctl_fail=''
		if [ "$rc" -ne 0 ] || ! grep -qx procd_open_instance <<<"$out" || { [ "$want" != - ] && ! grep -qF -- "$want" <<<"$out"; } ||
			{ [ "${c%%:*}" != setfail ] && grep -q '^sysctl -q -w' <<<"$out"; }; then
			echo "ping range fixture '${c%%:*}' (rc $rc):"
			printf '%s\n' "$out"
			bad=1
		else
			echo "ping range fixture '${c%%:*}': as wanted"
		fi
	done
	return "$bad"
}
