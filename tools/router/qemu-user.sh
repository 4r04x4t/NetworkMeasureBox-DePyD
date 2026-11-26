#!/usr/bin/env bash
# QEMU user mode test path of package RT-1043c (TP-Link TL-WR1043ND v1, OpenWrt 22.03.7 ath79):
#   user:rootfs   the 22.03.7 rootfs is unpacked from the sysupgrade image (squashfs at the 'hsqs'
#                 magic) or taken from --rootfs; its musl loader and busybox run under qemu-mips-static
#   user:version  nmbd --version under qemu-mips-static -L <rootfs>: arch mips, gomips softfloat
#   user:tests    every Go test binary in --tests DIR (built for linux/mips softfloat) runs under
#                 qemu-mips-static -L <rootfs>; tests listed in qemu-user.notrun are skipped and
#                 printed as not-run with their reason (netlink and namespaces do not work in user mode)
#   user:init     the procd init script's start_service runs in the rootfs's own busybox ash with
#                 recording procd_* stubs; the recorded instance is compared with qemu-user.init.want;
#                 a symlink planted at the run root or at the daemon's folder, a file there, or a
#                 folder of the wrong owner at either level must make start_service refuse
#                 without a chown and without opening the instance (the shim runs it without
#                 "set -e", as rc.common does, and with the rootfs's own busybox applets as its
#                 only tools); a symlink that only the symlink checks can refuse, and one that
#                 appears after mkdir, are refused too; the run root's own tmpfs (RT-1043b4): a
#                 failed mount and a foreign mount there are refused before the daemon's
#                 folder, the script's own mount from an earlier start is not mounted again;
#                 the script's text has no loop, sleep, wait or network call;
#                 the recorded nmbd arguments are run against --bin: an argument listed in
#                 qemu-user.refuse must be refused with exactly the listed exit code and line,
#                 and so must every other row of that list (nmbd --status, RT-1043b2)
#                 (nmbd --daemon never runs without its seccomp filter, which QEMU user mode
#                 cannot install; package RT-1043b1), any other refusal fails
#                 unless every argument is listed in qemu-user.xfail (then "not run/expected");
#                 the jail has no namespace option and keeps user, group, no_new_privs,
#                 capabilities and requirejail; start_service refuses passwd/group fixtures where
#                 another name holds uid or gid 372, nmb has another id, or nmb is missing
#                 (package RT-1043a3)
# Usage: tools/router/qemu-user.sh (--image SYSUPGRADE.bin | --rootfs DIR) --bin NMBD
#                                  [--tests DIR [--src REPO]] [--init INITSCRIPT] [--work DIR]
# --src: a test binary NAME (nmb_internal_clock) runs in REPO/internal/clock, as go test runs it,
# so its testdata and spec vectors are found; without it, tests run in --work.
# Environment: NMB_QEMU_USER (default qemu-mips-static; a fake in the self-test),
#              NMB_QEMU_NOTRUN (default tools/router/qemu-user.notrun),
#              NMB_QEMU_XFAIL (default tools/router/qemu-user.xfail),
#              NMB_QEMU_REFUSE (default tools/router/qemu-user.refuse),
#              NMB_QEMU_INIT_WANT (default tools/router/qemu-user.init.want; the self-test's planted
#              init scripts bring their own record so that only the explicit checks can catch them).
# Exit: 0 all steps passed, 1 a step failed, 2 usage error. Nothing is written outside --work.
set -euo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly HERE
# shellcheck source=tools/router/qemu-user-mounts.sh
. "$HERE/qemu-user-mounts.sh"
# shellcheck source=tools/router/qemu-user-ping.sh
. "$HERE/qemu-user-ping.sh"
# The not-run list; NMB_QEMU_NOTRUN replaces it (the self-test uses a temporary one).
NOTRUN=${NMB_QEMU_NOTRUN:-$HERE/qemu-user.notrun}
readonly NOTRUN
# Arguments nmbd is known to refuse until a named package lands; NMB_QEMU_XFAIL replaces it.
XFAIL=${NMB_QEMU_XFAIL:-$HERE/qemu-user.xfail}
readonly XFAIL
# Arguments the shipped nmbd must refuse under QEMU user mode, with exit code and line
# (package RT-1043b1); NMB_QEMU_REFUSE replaces it.
REFUSE=${NMB_QEMU_REFUSE:-$HERE/qemu-user.refuse}
readonly REFUSE
# nmbd's exit code for a usage error (cmd/nmbd exitUsage); seconds an accepted command may run.
readonly NMBD_EXIT_USAGE=2
readonly ARGS_TIMEOUT=5
readonly LOADER=lib/ld-musl-mips-sf.so.1
readonly SQUASHFS_MAGIC=hsqs
readonly STEP_TIMEOUT=600

die() {
	printf 'qemu-user: %s\n' "$*" >&2
	exit 2
}

image='' rootfs='' bin='' tests='' init='' work='' src=''
while [ "$#" -gt 0 ]; do
	case "$1" in
	--image) image=${2:?}; shift 2 ;;
	--rootfs) rootfs=${2:?}; shift 2 ;;
	--bin) bin=${2:?}; shift 2 ;;
	--tests) tests=${2:?}; shift 2 ;;
	--init) init=${2:?}; shift 2 ;;
	--work) work=${2:?}; shift 2 ;;
	--src) src=${2:?}; shift 2 ;;
	*) die "usage: qemu-user.sh (--image FILE | --rootfs DIR) --bin NMBD [--tests DIR] [--init FILE] [--work DIR]" ;;
	esac
done
[ -n "$image" ] || [ -n "$rootfs" ] || die "--image or --rootfs is needed"
[ -z "$image" ] || [ -z "$rootfs" ] || die "--image and --rootfs exclude each other"
{ [ -n "$bin" ] && [ -f "$bin" ]; } || die "--bin must name the mips nmbd binary"
[ -z "$init" ] || [ -f "$init" ] || die "--init $init is not a file"
[ -z "$init" ] || init=$(realpath -- "$init") # ash's '.' searches PATH for a bare name
[ -z "$tests" ] || [ -d "$tests" ] || die "--tests $tests is not a folder"
[ -z "$src" ] || [ -d "$src" ] || die "--src $src is not a folder"
QEMU=${NMB_QEMU_USER:-qemu-mips-static}
command -v -- "$QEMU" >/dev/null || die "$QEMU is needed"
if [ -z "$work" ]; then
	work=$(mktemp -d)
	trap 'rm -rf -- "$work"' EXIT
fi
mkdir -p -- "$work"

failed=0 ran=0
step() {
	local name=$1 rc=0
	shift
	printf '== %s\n' "$name"
	"$@" || rc=$?
	ran=$((ran + 1))
	if [ "$rc" -eq 0 ]; then
		printf '%s\tok\n' "$name"
	else
		failed=$((failed + 1))
		printf '%s\tFAILED rc %s\n' "$name" "$rc"
	fi
}

# squashfs_offset FILE: byte offset of the first squashfs 4.0 superblock (magic 'hsqs', little
# endian as the OpenWrt ath79 build writes it).
squashfs_offset() {
	local off
	off=$(LC_ALL=C grep -obUaF -m1 -- "$SQUASHFS_MAGIC" "$1" | head -n1 | cut -d: -f1)
	[ -n "$off" ] || return 1
	printf '%s\n' "$off"
}

step_rootfs() {
	if [ -n "$image" ]; then
		local off rc=0
		off=$(squashfs_offset "$image") || { echo "no squashfs in $image"; return 1; }
		rootfs="$work/root"
		rm -rf -- "$rootfs"
		# rc 2: device nodes cannot be made without root; they are not needed in user mode.
		unsquashfs -no-xattrs -o "$off" -d "$rootfs" "$image" >"$work/unsquashfs.log" 2>&1 || rc=$?
		[ "$rc" -eq 0 ] || [ "$rc" -eq 2 ] || { tail -n 5 -- "$work/unsquashfs.log"; return 1; }
		printf 'squashfs at byte %s unpacked\n' "$off"
	fi
	[ -f "$rootfs/$LOADER" ] || { echo "$rootfs has no $LOADER (not a mips soft-float musl root)"; return 1; }
	local out
	out=$(timeout "$STEP_TIMEOUT" "$QEMU" -L "$rootfs" "$rootfs/bin/busybox" echo rootfs-alive) || return 1
	[ "$out" = rootfs-alive ] || { echo "busybox said: $out"; return 1; }
	echo "busybox of the rootfs runs (musl $(basename -- "$(readlink -- "$rootfs/lib/libc.so" || echo libc.so)"))"
}

step_version() {
	local out
	out=$(timeout "$STEP_TIMEOUT" "$QEMU" -L "$rootfs" "$bin" --version) || return 1
	printf '%s\n' "$out"
	grep -qx 'arch: mips' <<<"$out" || { echo 'not arch: mips'; return 1; }
	grep -qx 'gomips: softfloat' <<<"$out" || { echo 'not gomips: softfloat'; return 1; }
}

# notrun_reason NAME: the reason from qemu-user.notrun for a test binary (empty: it runs).
notrun_reason() {
	awk -F'\t' -v n="$1" '!/^#/ && $1 == n {print $2; exit}' "$NOTRUN"
}

# test_dir NAME: the folder a test binary runs in (package folder under --src, else --work).
test_dir() {
	local d
	if [ -z "$src" ]; then
		printf '%s\n' "$work"
		return
	fi
	[[ "$1" =~ ^nmb_[a-z0-9_]+$ ]] || { printf '%s\n' "$1"; return 1; }
	d="$src/$(tr _ / <<<"${1#nmb_}")"
	printf '%s\n' "$d"
	[ -d "$d" ]
}

step_tests() {
	local t name reason rc dir bad=0 n=0
	for t in "$tests"/*.test; do
		[ -f "$t" ] || continue
		name=$(basename -- "$t" .test)
		reason=$(notrun_reason "$name")
		if [ -n "$reason" ]; then
			printf 'not-run\t%s\t%s\n' "$name" "$reason"
			continue
		fi
		n=$((n + 1))
		rc=0
		dir=$(test_dir "$name") || { printf 'FAIL\t%s\tno folder %s\n' "$name" "$dir"; bad=1; continue; }
		(cd -- "$dir" && timeout "$STEP_TIMEOUT" "$QEMU" -L "$rootfs" "$t" -test.count=1 >"$work/$name.log" 2>&1) || rc=$?
		printf '%s\t%s\trc %s\n' "$([ "$rc" -eq 0 ] && echo pass || echo FAIL)" "$name" "$rc"
		[ "$rc" -eq 0 ] || { tail -n 20 -- "$work/$name.log"; bad=1; }
	done
	[ "$n" -gt 0 ] || { echo 'no test binary ran'; return 1; }
	return "$bad"
}

# Words that would give the jail a namespace (and so make ujail refuse a static binary, brief
# RT-1043a3 B1), and parameters the package dropped; any of them in the record fails user:init.
readonly JAIL_FORBIDDEN='log procfs sysfs ubus ronly netns userns cgroupsns'
readonly PARAM_FORBIDDEN='^procd_add_jail_mount|^procd_set_param (seccomp|env) '
# Lines the record must hold (brief RT-1043a3 4.2, A3-R02).
readonly INIT_REQUIRED=$'procd_set_param user nmb\nprocd_set_param group nmb\nprocd_set_param no_new_privs 1
procd_set_param capabilities /etc/capabilities/nmbd.json\nprocd_add_jail nmbd-jail requirejail'
readonly NMB_ID=372

# make_applets: $work/applets gets one launcher for every applet the rootfs links to its own
# busybox (bin, sbin, usr/bin, usr/sbin). The shim's PATH is that folder and nothing else, so
# the ls, awk and ln the init script meets are the router's busybox applets under QEMU, not the
# PC's tools (verifier finding 11 of RT-1043b1: GNU ls and awk answered for busybox). A launcher
# is a two-line sh file, because the kernel of the PC cannot start a mips program by itself.
make_applets() {
	local dir="$work/applets" link name qemu n=0
	qemu=$(command -v -- "$QEMU")
	case "$qemu$rootfs$PATH" in *"'"*) echo "a path with a quote cannot be written into a launcher"; return 1 ;; esac
	rm -rf -- "$dir"
	mkdir -p -- "$dir"
	for link in "$rootfs"/bin/* "$rootfs"/sbin/* "$rootfs"/usr/bin/* "$rootfs"/usr/sbin/*; do
		[ -L "$link" ] || continue
		[ "$(basename -- "$(readlink -- "$link")")" = busybox ] || continue
		name=$(basename -- "$link")
		# PATH is given back to the emulator only (the self-test's fake emulator is a script).
		printf "#!/bin/sh\nPATH='%s' exec '%s' -L '%s' '%s/bin/busybox' '%s' \"\$@\"\n" \
			"$PATH" "$qemu" "$rootfs" "$rootfs" "$name" >"$dir/$name"
		chmod +x -- "$dir/$name"
		n=$((n + 1))
	done
	for name in ls awk ln; do
		[ -x "$dir/$name" ] || { echo "the rootfs links no busybox applet '$name', which the init step needs"; return 1; }
	done
	printf "init step tools: %s applets of the rootfs's busybox, nothing of the PC\n" "$n"
}

# run_shim RUNROOT [ETCDIR [ROOTUSER [PLANT]]]: start_service of --init in the rootfs's busybox with
# RUNROOT as the run root, ETCDIR (default: the good fixtures) as the folder of passwd and group
# and ROOTUSER (default: the script's own, root) as the owner an existing run root must have; with
# PLANT the first mkdir of the script leaves a symlink to that folder at its path. The work
# folder path is printed as /tmp/nmb, so the record does not depend on --work.
run_shim() {
	local out rc=0 shown=/tmp/nmb
	local -a ping=()
	# M-01: the sysctl stub's answer, only when a case sets one (unset: the kernel's default)
	[ -z "${shim_ping_set:-}" ] || ping=("NMB_SHIM_PINGRANGE=$shim_ping")
	out=$(env "${ping[@]}" NMB_SHIM_RUNDIR="$1" NMB_SHIM_ETC="${2:-$work/etc-good}" NMB_SHIM_ROOTUSER="${3:-}" NMB_SHIM_PLANT_LINK="${4:-}" NMB_SHIM_PATH="$work/applets" \
		NMB_SHIM_MOUNTS="${shim_mounts:-}" NMB_SHIM_MOUNT_FAIL="${shim_mount_fail:-}" NMB_SHIM_SYSCTL_FAIL="${shim_sysctl_fail:-}" \
		timeout "$STEP_TIMEOUT" "$QEMU" -L "$rootfs" "$rootfs/bin/busybox" sh "$HERE/qemu-init-shim.sh" "$init" 2>&1) || rc=$?
	printf '%s\n' "${out//"$1"/"$shown"}"
	return "$rc"
}

# level_case NAME ROOTUSER WANT_REFUSED [MESSAGE]: start_service on the fixture root $work/lv-NAME
# (made by the caller). A refusal must come before any chown and before the instance is opened
# (the shim has no "set -e", as rc.common has none: a refusal that start_service does not act
# on opens the instance), and with MESSAGE it must say that text.
level_case() {
	local out rc=0
	out=$(run_shim "$work/lv-$1" '' "$2") || rc=$?
	if [ "$3" -eq 1 ]; then
		if [ "$rc" -eq 0 ] || grep -qE '^(chown|procd_open_instance)' <<<"$out" || ! grep -qF -- "${4:-}" <<<"$out"; then
			echo "run folder fixture '$1' was not refused${4:+ with \"$4\"} (rc $rc):"
			printf '%s\n' "$out"
			return 1
		fi
		# a refused run root is never mounted on (B4-R1: mount follows a symlink)
		if [[ "$1" == root* ]] && grep -q '^mount ' <<<"$out"; then
			echo "run folder fixture '$1' was mounted on before it was refused:"
			printf '%s\n' "$out"
			return 1
		fi
		echo "run folder fixture '$1' refused, nothing chowned"
		return 0
	fi
	if [ "$rc" -ne 0 ] || ! grep -qx 'mkdir -m 0700 /tmp/nmb/nmbd' <<<"$out" || grep -qx 'mkdir -m 0700 /tmp/nmb' <<<"$out"; then
		echo "run folder fixture '$1' (a root of the right owner, no folder yet): rc $rc, record:"
		printf '%s\n' "$out"
		return 1
	fi
	echo "run folder fixture '$1' accepted: only the daemon's folder is made"
}

# init_levels (RT-1043b1, B-R18): the refusals of RT-1043a2 hold at both levels of the run
# folder. The runner's own user stands for root as the owner of an existing run root (the
# shim's ROOTUSER), so the fixtures need no root; nmb never owns anything here, so a folder of
# the runner's user at the daemon's level is "a folder of another user".
# rootlink is the fixture only a symlink check refuses: a link of the expected owner to a real
# folder of that owner passes "exists", "is a directory" and "owner" (ls -ld names the link's
# owner); the first check must refuse it, with its message.
init_levels() {
	local me bad=0 c
	# The owner as the rootfs's own ls names it: the runner's user is not in the rootfs's passwd,
	# so busybox prints its number where the PC's ls printed its name.
	# shellcheck disable=SC2016 # awk's own $3
	me=$("$work/applets/ls" -ld "$work" | "$work/applets/awk" '{print $3}')
	[ -n "$me" ] || { echo "the rootfs's ls names no owner of $work"; return 1; }
	for c in ok sublink subfile subowner rootowner rootfile rootlink; do rm -rf -- "$work/lv-$c"; done
	mkdir -p -- "$work/lv-ok" "$work/lv-sublink" "$work/lv-subfile" "$work/lv-subowner/nmbd" "$work/lv-rootowner" "$work/lv-victim"
	ln -s -- "$work/lv-victim" "$work/lv-sublink/nmbd"
	ln -s -- "$work/lv-victim" "$work/lv-rootlink"
	: >"$work/lv-subfile/nmbd"
	: >"$work/lv-rootfile"
	# Each refusal must be the one the fixture is for: its message is part of the case.
	level_case ok "$me" 0 || bad=1
	level_case sublink "$me" 1 '/tmp/nmb/nmbd is a symlink; refusing to start' || bad=1
	level_case subfile "$me" 1 '/tmp/nmb/nmbd is not a directory; refusing to start' || bad=1
	level_case subowner "$me" 1 '/tmp/nmb/nmbd is not owned by nmb; refusing to start' || bad=1
	level_case rootowner '' 1 '/tmp/nmb is not owned by root; refusing to start' || bad=1
	level_case rootfile "$me" 1 '/tmp/nmb is not a directory; refusing to start' || bad=1
	level_case rootlink "$me" 1 '/tmp/nmb is a symlink; refusing to start' || bad=1
	return "$bad"
}

# init_recheck (RT-1043b1, finding 11): the check after the folder is made. The run root is not
# there when start_service looks; the shim's mkdir leaves a symlink at the path (as if something
# got there between the two steps). The script must stop before chmod and before the instance:
# chown -h was already called and touches the link itself, never its target.
init_recheck() {
	local out rc=0
	rm -rf -- "$work/lv-race"
	mkdir -p -- "$work/lv-victim"
	out=$(run_shim "$work/lv-race" '' '' "$work/lv-victim") || rc=$?
	if [ ! -L "$work/lv-race" ] || ! grep -qx 'mkdir -m 0700 /tmp/nmb' <<<"$out"; then
		echo "the symlink was not planted behind mkdir (the case proves nothing):"
		printf '%s\n' "$out"
		return 1
	fi
	if [ "$rc" -eq 0 ] || grep -qE '^(chmod|mount|procd_open_instance)' <<<"$out"; then
		echo "a symlink that appeared after mkdir was not refused (rc $rc):"
		printf '%s\n' "$out"
		return 1
	fi
	echo 'symlink that appeared after mkdir refused: no chmod, no instance'
}

# Words an init script that cannot hold up the boot does not have (brief RT-1043b section 9,
# B-R18): a loop, a sleep, a wait, a network or bus call.
readonly INIT_TEXT_FORBIDDEN='(^|[^A-Za-z0-9_-])(while|until|for|sleep|usleep|wait|wget|uclient-fetch|curl|nc|ping|ubus|nslookup)([^A-Za-z0-9_-]|$)'

# init_text_plain: no forbidden word outside comments.
init_text_plain() {
	local hits
	hits=$(sed -e 's/^[[:space:]]*#.*$//' -e 's/[[:space:]]#[[:space:]].*$//' -- "$init" | grep -nE -- "$INIT_TEXT_FORBIDDEN" || true)
	if [ -n "$hits" ]; then
		printf 'the init script loops, waits or calls the network:\n%s\n' "$hits"
		return 1
	fi
	echo 'init script text: no loop, sleep, wait or network call'
}

# xfail_reason ARG: the reason from qemu-user.xfail for an argument nmbd may refuse (empty: none).
xfail_reason() {
	awk -F'\t' -v a="$1" '!/^#/ && $1 == a {print $2; exit}' "$XFAIL"
}

# refuse_entry ARG: "EXIT<TAB>LINE" from qemu-user.refuse for an argument (empty: none).
refuse_entry() {
	awk -F'\t' -v a="$1" '!/^#/ && $1 == a {print $2 "\t" $3; exit}' "$REFUSE"
}

# init_args_refused ENTRY ARGS...: the recorded command line must be refused exactly as listed:
# the exit code and the whole output (one line). A daemon that starts here runs into the
# timeout or exits 0, and fails.
init_args_refused() {
	local want_rc=${1%%$'\t'*} want_line=${1#*$'\t'} rc=0 out
	shift
	timeout "$ARGS_TIMEOUT" "$QEMU" -L "$rootfs" "$bin" "$@" >"$work/args.log" 2>&1 </dev/null || rc=$?
	out=$(cat -- "$work/args.log")
	if [ "$rc" -ne "$want_rc" ] || [ "$out" != "$want_line" ]; then
		echo "nmbd $* must refuse under QEMU user mode with exit code $want_rc and the line"
		printf '  %s\nbut gave exit code %s and:\n' "$want_line" "$rc"
		head -n 5 -- "$work/args.log"
		return 1
	fi
	printf 'nmbd %s refused as listed (exit code %s): %s\n' "$*" "$rc" "$out"
}

# init_args_accepted GOT: the arguments of the recorded 'command' run against --bin.
init_args_accepted() {
	local line a reason rc=0 listed=1 why='' entry
	local -a args
	line=$(grep -m1 '^procd_set_param command ' <<<"$1") || { echo 'no command recorded'; return 1; }
	read -r -a args <<<"${line#procd_set_param command }"
	args=("${args[@]:1}")
	if [ "${#args[@]}" -eq 1 ]; then
		entry=$(refuse_entry "${args[0]}")
		if [ -n "$entry" ]; then
			init_args_refused "$entry" "${args[@]}"
			return
		fi
	fi
	for a in "${args[@]}"; do
		reason=$(xfail_reason "$a")
		if [ -z "$reason" ]; then listed=0; else why="${why:+$why; }$a $reason"; fi
	done
	timeout "$ARGS_TIMEOUT" "$QEMU" -L "$rootfs" "$bin" "${args[@]}" >"$work/args.log" 2>&1 </dev/null || rc=$?
	if [ "$rc" -eq "$NMBD_EXIT_USAGE" ]; then
		if [ "$listed" -eq 1 ] && [ "${#args[@]}" -gt 0 ]; then
			printf 'not run/expected: %s\n' "$why"
			return 0
		fi
		echo "nmbd refuses the recorded arguments: ${args[*]}"
		head -n 3 -- "$work/args.log"
		return 1
	fi
	if [ "$listed" -eq 1 ] && [ "${#args[@]}" -gt 0 ]; then
		echo "nmbd accepts ${args[*]} (rc $rc) but qemu-user.xfail still lists it: remove the entry"
		return 1
	fi
	echo "nmbd accepts the recorded arguments: ${args[*]} (rc $rc)"
}

# init_other_refusals GOT: every row of qemu-user.refuse that is not the recorded command line
# (RT-1043b2, B-R25: nmbd --status, with and without --json) is run as its own command line;
# the shipped nmbd must refuse each exactly as listed.
init_other_refusals() {
	local recorded arg rc line bad=0
	local -a words
	recorded=$(grep -m1 '^procd_set_param command ' <<<"$1" | cut -d' ' -f4-)
	while IFS=$'\t' read -r arg rc line; do
		case "$arg" in '' | '#'* | "$recorded") continue ;; esac
		read -r -a words <<<"$arg"
		init_args_refused "$rc"$'\t'"$line" "${words[@]}" || bad=1
	done <"$REFUSE"
	return "$bad"
}

# make_etc NAME PASSWD_EXTRA GROUP_EXTRA: a fixture folder: the rootfs's passwd and group (or a
# root line when the rootfs has none) plus the given lines.
make_etc() {
	local d="$work/etc-$1" f
	mkdir -p -- "$d"
	for f in passwd group; do
		if [ -f "$rootfs/etc/$f" ]; then cat -- "$rootfs/etc/$f" >"$d/$f"; else echo 'root:x:0:0:root:/root:/bin/ash' >"$d/$f"; fi
	done
	[ -z "$2" ] || printf '%s\n' "$2" >>"$d/passwd"
	[ -z "$3" ] || printf '%s\n' "$3" >>"$d/group"
}

# init_jail_words GOT: no namespace word in the jail, no dropped parameter, every required line.
init_jail_words() {
	local w line bad=0
	line=$(grep -m1 '^procd_add_jail ' <<<"$1") || { echo 'no procd_add_jail recorded'; return 1; }
	for w in $JAIL_FORBIDDEN; do
		if [[ " $line " == *" $w "* ]]; then echo "jail has the namespace option '$w': $line"; bad=1; fi
	done
	if grep -E -- "$PARAM_FORBIDDEN" <<<"$1"; then echo 'dropped parameter recorded (above)'; bad=1; fi
	while IFS= read -r w; do
		grep -qxF -- "$w" <<<"$1" || { echo "required line missing: $w"; bad=1; }
	done <<<"$INIT_REQUIRED"
	return "$bad"
}

# init_ids_refused: start_service refuses every bad id fixture before it makes or starts anything.
init_ids_refused() {
	local c out rc bad=0 pw="nmb:x:$NMB_ID:$NMB_ID:nmb:/var/run/nmb:/bin/false" gr="nmb:x:$NMB_ID:nmb"
	make_etc uid "$pw"$'\n'"other:x:$NMB_ID:100::/:/bin/false" "$gr"
	make_etc gid "$pw" "$gr"$'\n'"other:x:$NMB_ID:"
	make_etc nmbid "nmb:x:373:373:nmb:/var/run/nmb:/bin/false" "nmb:x:373:"
	make_etc missing '' ''
	for c in uid gid nmbid missing; do
		rc=0
		out=$(run_shim "$work/rundir-$c" "$work/etc-$c") || rc=$?
		if [ "$rc" -eq 0 ] || grep -qE '^(mkdir|chown|procd_open_instance)' <<<"$out"; then
			echo "id fixture '$c' not refused (rc $rc):"
			printf '%s\n' "$out"
			bad=1
		else
			echo "id fixture '$c' refused"
		fi
	done
	return "$bad"
}

step_init() {
	local got bad=0
	make_applets || return 1
	make_etc good "nmb:x:$NMB_ID:$NMB_ID:nmb:/var/run/nmb:/bin/false" "nmb:x:$NMB_ID:nmb"
	got=$(run_shim "$work/rundir") || { printf 'start_service failed with the good fixtures\n'; return 1; }
	printf '%s\n' "$got" >"$work/init.got"
	diff -u -- "${NMB_QEMU_INIT_WANT:-$HERE/qemu-user.init.want}" "$work/init.got" || bad=1
	init_jail_words "$got" || bad=1
	init_ids_refused || bad=1
	init_symlink_refused || bad=1
	init_levels || bad=1
	init_recheck || bad=1
	init_mounts || bad=1
	init_text_plain || bad=1
	init_args_accepted "$got" || bad=1
	init_other_refusals "$got" || bad=1
	init_ping_range || bad=1
	return "$bad"
}

step user:rootfs step_rootfs
if [ -f "$rootfs/$LOADER" ]; then
	step user:version step_version
	[ -z "$tests" ] || step user:tests step_tests
	[ -z "$init" ] || step user:init step_init
fi
[ "$ran" -gt 0 ] || die "no step ran"
[ "$failed" -eq 0 ] || { printf 'qemu-user: %s of %s steps failed\n' "$failed" "$ran"; exit 1; }
printf 'qemu-user: %s steps passed\n' "$ran"
