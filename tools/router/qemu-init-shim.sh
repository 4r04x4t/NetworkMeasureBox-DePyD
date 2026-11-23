# shellcheck shell=sh disable=SC3040 # busybox ash has pipefail
# Runs inside the OpenWrt rootfs's busybox ash under qemu-mips-static (package RT-1043c). It sources
# a procd init script with recording stubs in place of /lib/functions/procd.sh and of the commands
# that would change the host (mkdir, chown, chmod run as the PC user, outside any rootfs), calls
# start_service and prints one line per recorded call. procd itself (ubus) does not run in user mode.
# Usage: busybox sh qemu-init-shim.sh INITSCRIPT
# Environment: NMB_SHIM_RUNDIR replaces the script's RUNROOT (a path in the runner's work folder, so
# the real checks on it, [ -L ] and ls -ld, never look at the PC's own /tmp); NMB_SHIM_ROOTUSER
# replaces ROOTUSER (the name that must own an existing run root: the runner's own user, so that a
# fixture folder can stand for root's; package RT-1043b1); NMB_SHIM_ETC replaces ETCDIR (a folder
# with passwd and group fixtures; package RT-1043a3); NMB_SHIM_PATH (needed) becomes PATH: the
# runner's folder of launchers for the applets of the rootfs's own busybox, so that ls, awk and
# every other tool the script calls is the router's and none is the PC's; NMB_SHIM_PLANT_LINK,
# when set, makes the first mkdir leave a symlink to that folder at its path (what the script's
# second symlink check is for: something that is at the path after the folder was "made").
# NMB_SHIM_MOUNTS (RT-1043b4) replaces the script's MOUNTS: a mount table fixture, which the
# recording mount stub appends its mount to (as the kernel would); without it the table is a
# fresh empty file beside NMB_SHIM_RUNDIR. NMB_SHIM_MOUNT_FAIL, when set, makes the mount fail.
# NMB_SHIM_PINGRANGE (M-01) is what the recording sysctl stub answers for -n
# net.ipv4.ping_group_range (default the kernel's "1<TAB>0"); NMB_SHIM_SYSCTL_FAIL, when set, makes
# a sysctl -w fail. The PC's own /proc/sys is never read or written.
#
#
# The shim's own lines run in strict mode; the init script does not: /etc/rc.common runs
# start_service without "set -e", and so does this file from the line that reads the script on.
# A step of start_service that fails without "|| return 1" does not stop the real script, and
# procd then starts the instance all the same; under "set -e" the shim would stop there and hide
# it (verifier finding 11 of RT-1043b1). The exit code is start_service's own; what counts on a
# router is whether the instance was opened, and the runner checks the record for that.
# busybox ash of OpenWrt 22.03.7 has pipefail (the self-test runs this file in bash).
set -euo pipefail
[ "$#" -eq 1 ] || { echo 'usage: qemu-init-shim.sh INITSCRIPT' >&2; exit 2; }
[ -n "${NMB_SHIM_PATH:-}" ] || { echo 'qemu-init-shim.sh: NMB_SHIM_PATH is not set' >&2; exit 2; }
PATH=$NMB_SHIM_PATH
rec() { printf '%s\n' "$*"; }
shim_planted=''
shim_mounts=${NMB_SHIM_MOUNTS:-}
if [ -z "$shim_mounts" ] && [ -n "${NMB_SHIM_RUNDIR:-}" ]; then
	shim_mounts=$NMB_SHIM_RUNDIR.mounts
	: >"$shim_mounts"
fi
mkdir() {
	rec "mkdir $*"
	if [ -z "${NMB_SHIM_PLANT_LINK:-}" ] || [ -n "$shim_planted" ]; then
		return 0
	fi
	shim_planted=1
	# the last argument is the path
	for shim_path in "$@"; do :; done
	ln -s "$NMB_SHIM_PLANT_LINK" "$shim_path"
}
chown() { rec "chown $*"; }
# mount -t TYPE -o OPTIONS SOURCE PATH: recorded, and the line the kernel would add appended to
# the mount table fixture
mount() {
	rec "mount $*"
	[ -z "${NMB_SHIM_MOUNT_FAIL:-}" ] || return 32
	[ -n "$shim_mounts" ] || return 0
	shim_opts=''
	while [ "$#" -gt 1 ]; do
		if [ "$1" = -o ]; then shim_opts=$2; fi
		shift
	done
	printf 'tmpfs %s tmpfs rw,%s 0 0\n' "$1" "$shim_opts" >>"$shim_mounts"
}
chmod() { rec "chmod $*"; }
# the record goes to stderr: the script reads the answer of -n with $(... 2>/dev/null), so a -n call
# leaves no record and only the answer; every other call leaves its record line
sysctl() {
	rec "sysctl $*" >&2
	case "$1" in
	-n) printf '%s\n' "${NMB_SHIM_PINGRANGE-$(printf '1\t0')}" ;;
	*) [ -z "${NMB_SHIM_SYSCTL_FAIL:-}" ] || return 1 ;;
	esac
}
procd_open_instance() { rec "procd_open_instance${1:+ $*}"; }
procd_close_instance() { rec "procd_close_instance${1:+ $*}"; }
procd_set_param() { rec "procd_set_param $*"; }
procd_append_param() { rec "procd_append_param $*"; }
procd_add_jail() { rec "procd_add_jail $*"; }
procd_add_jail_mount() { rec "procd_add_jail_mount $*"; }
procd_add_jail_mount_rw() { rec "procd_add_jail_mount_rw $*"; }
# From here on as rc.common runs it: no strict mode.
set +euo pipefail
# shellcheck disable=SC1090 # the init script under test is given at run time
. "$1" || exit 2
# shellcheck disable=SC2034 # read by the sourced init script
[ -z "${NMB_SHIM_RUNDIR:-}" ] || RUNROOT=$NMB_SHIM_RUNDIR
# shellcheck disable=SC2034 # read by the sourced init script
[ -z "${NMB_SHIM_ROOTUSER:-}" ] || ROOTUSER=$NMB_SHIM_ROOTUSER
# shellcheck disable=SC2034 # read by the sourced init script
[ -z "${NMB_SHIM_ETC:-}" ] || ETCDIR=$NMB_SHIM_ETC
# shellcheck disable=SC2034 # read by the sourced init script
MOUNTS=${shim_mounts:-/dev/null}
rec "USE_PROCD=${USE_PROCD:-} START=${START:-} STOP=${STOP:-} PROG=${PROG:-}"
start_service
