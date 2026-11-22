# shellcheck shell=bash
# shellcheck disable=SC2154 # work: set by qemu-user.sh
# The run root cases of user:init, sourced by qemu-user.sh: the planted symlink (RT-1043a2), and the
# run root's own tmpfs (package RT-1043b4, brief docs/briefs/RT-1043b4.md B4-R1). run_shim is
# qemu-user.sh's.
set -euo pipefail
# mount_case NAME TABLE FAIL WANT_REFUSED [MESSAGE] (RT-1043b4, B4-R1): start_service on a fresh
# run root fixture with TABLE as the mount table (a line at the run root, written with its real
# path), the mount stub failing when FAIL is 1. A refusal must come before the daemon's folder
# is made and before the instance, with MESSAGE; an accepted case must not mount again.
mount_case() {
	local out rc=0 root="$work/mt-$1" shim_mounts="$work/mt-$1.table" shim_mount_fail=''
	rm -rf -- "$root" "$shim_mounts"
	mkdir -p -- "$root"
	printf '%s' "${2//@ROOT@/$root}" >"$shim_mounts"
	# shellcheck disable=SC2034 # read by run_shim (qemu-user.sh)
	# shellcheck disable=SC2034 # read by run_shim (qemu-user.sh)
	[ "$3" -ne 1 ] || shim_mount_fail=1
	out=$(run_shim "$root" '' "$me") || rc=$?
	if [ "$4" -eq 1 ]; then
		if [ "$rc" -eq 0 ] || grep -qE '^(mkdir -m 0700 /tmp/nmb/nmbd|procd_open_instance)' <<<"$out" || ! grep -qF -- "${5:-}" <<<"$out"; then
			echo "mount fixture '$1' was not refused${5:+ with \"$5\"} (rc $rc):"
			printf '%s\n' "$out"
			return 1
		fi
		echo "mount fixture '$1' refused, no folder, no instance"
		return 0
	fi
	if [ "$rc" -ne 0 ] || grep -q '^mount ' <<<"$out" || ! grep -qx 'procd_open_instance' <<<"$out"; then
		echo "mount fixture '$1' (the run folder's own tmpfs already there): rc $rc, record:"
		printf '%s\n' "$out"
		return 1
	fi
	echo "mount fixture '$1' accepted without a second mount"
}

# init_mounts (RT-1043b4, B4-R1): the run root's own tmpfs. A failed mount and a foreign mount
# at the run root (the half-RAM size of /tmp, another file system) are refused; our own mount
# from an earlier start is taken as it is.
init_mounts() {
	local me bad=0
	# shellcheck disable=SC2016 # awk's own $3
	me=$("$work/applets/ls" -ld "$work" | "$work/applets/awk" '{print $3}')
	mount_case failed '' 1 1 'cannot mount the run folder /tmp/nmb; refusing to start' || bad=1
	mount_case foreign $'tmpfs @ROOT@ tmpfs rw,nosuid,nodev,size=27344k,mode=755 0 0\n' 0 1 \
		"/tmp/nmb is a mount that is not the run folder's own (size=64k tmpfs); refusing to start" || bad=1
	mount_case otherfs $'/dev/sda1 @ROOT@ ext4 rw,size=64k 0 0\n' 0 1 "is a mount that is not the run folder's own" || bad=1
	mount_case ours $'tmpfs @ROOT@ tmpfs rw,nosuid,nodev,noexec,relatime,size=64k,nr_inodes=32,mode=755 0 0\n' 0 0 || bad=1
	# stacked mounts: the last line of the table is the one on top, and it decides
	mount_case under $'tmpfs @ROOT@ tmpfs rw,size=64k,nr_inodes=32,mode=755 0 0\ntmpfs @ROOT@ tmpfs rw,size=27344k 0 0\n' 0 1 \
		"is a mount that is not the run folder's own" || bad=1
	mount_case over $'tmpfs @ROOT@ tmpfs rw,size=27344k 0 0\ntmpfs @ROOT@ tmpfs rw,size=64k,nr_inodes=32,mode=755 0 0\n' 0 0 || bad=1
	return "$bad"
}

# init_symlink_refused: a symlink at the run root must stop start_service before any chown.
init_symlink_refused() {
	local link="$work/rundir-link" out rc=0
	mkdir -p -- "$work/victim"
	rm -f -- "$link"
	ln -s -- "$work/victim" "$link"
	out=$(run_shim "$link") || rc=$?
	printf '%s\n' "$out" >"$work/init.symlink"
	if grep -q '^mount ' <<<"$out"; then
		echo 'a mount was made at the planted symlink before it was refused (B4-R1: check first, then mount):'
		printf '%s\n' "$out"
		return 1
	fi
	if [ "$rc" -eq 0 ] || grep -q '^chown' <<<"$out" || grep -q '^procd_open_instance' <<<"$out"; then
		echo "planted symlink at the run folder was not refused (rc $rc):"
		printf '%s\n' "$out"
		return 1
	fi
	echo 'planted symlink at the run folder refused, nothing chowned, nothing mounted'
}
