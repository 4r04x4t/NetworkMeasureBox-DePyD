#!/usr/bin/env bash
# QEMU user mode test path of package RT-1043c (TP-Link TL-WR1043ND v1, OpenWrt 22.03.7 ath79):
#   user:rootfs   the 22.03.7 rootfs is unpacked from the sysupgrade image (squashfs at the 'hsqs'
#                 magic) or taken from --rootfs; its musl loader and busybox run under qemu-mips-static
#   user:version  nmbd --version under qemu-mips-static -L <rootfs>: arch mips, gomips softfloat
#   user:tests    every Go test binary in --tests DIR (built for linux/mips softfloat) runs under
#                 qemu-mips-static -L <rootfs>; tests listed in qemu-user.notrun are skipped and
#                 printed as not-run with their reason (netlink and namespaces do not work in user mode)
#   user:init     the procd init script's start_service runs in the rootfs's own busybox ash with
#                 recording procd_* stubs; the recorded instance is compared with qemu-user.init.want
# Usage: tools/router/qemu-user.sh (--image SYSUPGRADE.bin | --rootfs DIR) --bin NMBD
#                                  [--tests DIR [--src REPO]] [--init INITSCRIPT] [--work DIR]
# --src: a test binary NAME (nmb_internal_clock) runs in REPO/internal/clock, as go test runs it,
# so its testdata and spec vectors are found; without it, tests run in --work.
# Environment: NMB_QEMU_USER (default qemu-mips-static; a fake in the self-test),
#              NMB_QEMU_NOTRUN (default tools/router/qemu-user.notrun).
# Exit: 0 all steps passed, 1 a step failed, 2 usage error. Nothing is written outside --work.
set -euo pipefail

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly HERE
# The not-run list; NMB_QEMU_NOTRUN replaces it (the self-test uses a temporary one).
NOTRUN=${NMB_QEMU_NOTRUN:-$HERE/qemu-user.notrun}
readonly NOTRUN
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

step_init() {
	local got
	got=$(timeout "$STEP_TIMEOUT" "$QEMU" -L "$rootfs" "$rootfs/bin/busybox" sh "$HERE/qemu-init-shim.sh" "$init") || return 1
	printf '%s\n' "$got" >"$work/init.got"
	diff -u -- "$HERE/qemu-user.init.want" "$work/init.got"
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
