#!/usr/bin/env bash
# Router build of package RT-1043a (TP-Link TL-WR1043ND v1, OpenWrt 22.03.7, mips_24kc):
#   router:deps     the router build tag links none of the packages the brief keeps out (net/http, TLS),
#                   and beyond the full build exactly the packages of router-only-deps.txt; of the
#                   module's packages in it only the reviewed ones import unsafe or reflect, none has
#                   a go:linkname line
#   router:build    nmbd for linux/mips GOMIPS=softfloat, -tags router, CGO off, -trimpath, -s -w
#   router:size     stripped and xz -9e size against the budget (brief 3.2, 5.2); over it fails
#   router:test     every package's unit tests run under qemu-mips-static (big-endian, soft float)
#   router:seccomp-trace  nmbd --help, nmbd --version, jailprobe --once and daemonprobe --once (twice, the
#                   router daemon's body, RT-1043b1) under qemu-mips-static -strace; daemonprobe is
#                   built with the tag nmbprobe, which alone has a way into the daemon body without
#                   the proof of the filter (its tests in that build run here, on the PC);
#                   seccompgen scan: the system call sites of the linked nmbd, jailprobe and daemonprobe
#   router:seccomp-drift  seccompgen check: allow list = trace after the first seccomp call, generated
#                   file up to date; seccompgen runtime: runtime group = the toolchain's SYS_ names;
#                   seccompgen justify: every allowed call listed with its source, none without;
#                   seccompgen linked: no linked call the filter refuses but the reviewed ones
#   router:rootfs   nmbd --version under qemu-mips-static -L <22.03.7 rootfs>   (only with --rootfs)
#   router:ipk      the .ipk, its manifest and the Packages index, without the OpenWrt SDK
#   router:version  the image's own opkg orders two generated versions and a release (only with --rootfs)
#   router:probes   (tools/router/probes.sh) tools/router/files and the .ipk hold exactly the paths
#                   of tools/router/package-files.txt, each of its type and mode (the guard); and
#                   the test helpers (jailprobe, daemonprobe) are in no package file by name or by
#                   content (a second line of defence); every check is first shown what it must find
#   router:opkg     the image's own opkg installs the .ipk into an offline root, as the ImageBuilder
#                   does for the NMB image (only with --rootfs); nmbd is never installed on a device
#   router:user     the package's postinst creates nmb in a copy of the rootfs's passwd/group/shadow
#                   and refuses roots where uid/gid 372 belong to another name; prerm's guard (--rootfs)
#   router:init     qemu-user.sh's user:init against the rootfs's own busybox (only with --rootfs)
#   router:docs     no document tells to opkg install nmbd; brief RT-1043's text of RT-1043a3 6.5
#   router:sign     NMB signature over the manifest and usign signature over Packages (only with --key)
#   router:recipe   imagebuilder-selftest.sh: the image recipe against a fake ImageBuilder and make
#                   (verify step, key rules K1-K5, package table, identity files; RT-1043a3-3)
#   router:nokey    no tracked authorized_keys and no tracked line holding an OpenSSH public key (K2)
#   router:fw-netns fw-netns.sh (brief RT-1043u 6.2): the ruleset the image's fw4 prints for the
#                   first-boot firewall (fw-render.golden; router:hotplug proves the print equals
#                   it) loaded with the PC's nft into a private network namespace: what each of the
#                   four sides lets in must be the matrix of fw-netns.want
#   router:hotplug  hotplug-selftest.sh: the data stick hook and worker in the rootfs's busybox, the
#                   first-boot scripts under its uci, and the uplinks and their firewall as its fw4
#                   prints it and the PC's nft enforces it (uplink-selftest.sh; --rootfs)
#   router:login    key-login-selftest.sh: the login test of the recipe against the rootfs's dropbear (--rootfs)
# Usage: tools/router/build.sh [--rootfs DIR] [--key SECRETKEY --pub PUBLICKEY] [--no-test]
# The real NMB key never comes here unless the owner passes it; without --key the package is
# built unsigned and the summary says so.
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../lib.sh"

# Budget (bytes), an early warning per binary. nmbd lives in the squashfs of the NMB image
# (RT-1043a3 6.1), so this is not an overlay figure; the hard limit is the image size rule of
# RT-1043a3 6.4 (router:image-size, which comes with RT-1043a3-3 and is not on this branch).
# RT-1043b1 (brief RT-1043b 5.1, B-R16) re-set it from its own measurement: the daemon links
# internal/redact and internal/statefile, and either alone passes the old budget of 2,097,152 B
# stripped / 524,288 B xz (skeleton: 1,835,199 B / 493,220 B). Measured 2026-11-20, go1.27.4:
# 3,801,279 B stripped, about 967,100 B xz -9e (it moves by some tens of bytes with the stamped
# revision). Budget: that plus about 5 %, rounded up to 64 KiB; raise it only with a new measurement.
readonly BUDGET_STRIPPED=3997696
readonly BUDGET_XZ=1048576
readonly ARCH_OPKG=mips_24kc
# The lines the package's postinst must add (Require-User nmb=372:nmb=372, lib/functions.sh
# group_add, user_add; user_add also names nmb as a member of its group).
readonly USER_LINES=$'passwd\tnmb:x:372:372:nmb:/var/run/nmb:/bin/false\ngroup\tnmb:x:372:nmb\nshadow\tnmb:x:0:0:99999:7:::'
# An OpenSSH public key line (brief RT-1043a3 9.5.1 K2).
readonly SSH_KEY_RE='^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com) [A-Za-z0-9+/=]{40,}'
# The build tags of the trace helper daemonprobe, and the tests of that build (RT-1043b1): the
# tag nmbprobe is the only way into the daemon body without the proof of the seccomp filter
# (internal/routerd/probe.go). nmbd is built with -tags router and nothing else (router:build).
readonly PROBE_TAGS=router,nmbprobe
readonly PROBE_TESTS='Probe|TestOnce|TestUsage|TestMarkerIs|TestInstallIsFirst'

rootfs='' key='' pub='' tests=1
while [ "$#" -gt 0 ]; do
	case "$1" in
	--rootfs) rootfs=${2:?}; shift 2 ;;
	--key) key=${2:?}; shift 2 ;;
	--pub) pub=${2:?}; shift 2 ;;
	--no-test) tests=0; shift ;;
	*) nmb_die "usage: tools/router/build.sh [--rootfs DIR] [--key SECRETKEY --pub PUBLICKEY]" ;;
	esac
done
[ -z "$key" ] || [ -n "$pub" ] || nmb_die "--key needs --pub (the signature is checked right after signing)"
nmb_init
[ -z "$rootfs" ] || [ -x "$rootfs/lib/ld-musl-mips-sf.so.1" ] || nmb_die "--rootfs $rootfs is not a mips soft-float musl rootfs"
command -v qemu-mips-static >/dev/null || nmb_die "qemu-mips-static is needed"
if [ -n "$rootfs" ]; then
	# read by TestUsignInterop (tools/router/ipktool) inside router:test
	NMB_ROUTER_ROOTFS=$(cd -- "$rootfs" && pwd)
	export NMB_ROUTER_ROOTFS
else
	unset NMB_ROUTER_ROOTFS
fi

export GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0
# The binary goes to dist/ (scanned like every built binary); the package files to build/, since
# compressed archives give the personal data scanner random matches.
BIN="$NMB_ROOT/dist/router-$ARCH_OPKG/nmbd"
OUTDIR="$NMB_ROOT/build/router-$ARCH_OPKG"
mkdir -p -- "${BIN%/*}" "$OUTDIR"

# step_deps: tools/router/deps.sh (what the router build links).
step_deps() {
	bash "$NMB_ROOT/tools/router/deps.sh"
}

step_build() {
	local info want
	go build -p "$NMB_GATE_JOBS" -tags router -trimpath -ldflags='-s -w' -o "$BIN" ./cmd/nmbd
	info=$(go version -m "$BIN")
	printf '%s\n' "$info"
	# Whole lines: -tags=router and no other tag (the tag nmbprobe opens the daemon body
	# without the proof of the filter, routerd.RunUnfiltered; it is the trace helper's alone).
	for want in CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat -trimpath=true -tags=router; do
		grep -qxF -- "	build	$want" <<<"$info" || {
			printf 'binary lacks the build setting %s (as the whole line)\n' "$want"
			return 1
		}
	done
	# Go does not record -ldflags in a -trimpath build: check the result, no symbol table.
	local syms
	syms=$(go tool nm "$BIN" 2>&1 || true)
	grep -q 'no symbols' <<<"$syms" || {
		echo 'binary has a symbol table: -ldflags=-s -w was not applied'
		return 1
	}
}

step_size() {
	local stripped xzsize
	stripped=$(stat -c %s -- "$BIN")
	xzsize=$(xz -9e -T1 -c -- "$BIN" | wc -c)
	{
		printf 'router-%s\tstripped\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$stripped" "$BUDGET_STRIPPED"
		printf 'router-%s\txz-9e\t%s\tbudget\t%s\n' "$ARCH_OPKG" "$xzsize" "$BUDGET_XZ"
	} >>"$NMB_OUT/router-sizes.tsv"
	tail -n 2 -- "$NMB_OUT/router-sizes.tsv"
	[ "$stripped" -le "$BUDGET_STRIPPED" ] || { echo "over the stripped budget"; return 1; }
	[ "$xzsize" -le "$BUDGET_XZ" ] || { echo "over the xz budget"; return 1; }
}

step_test() {
	go test -p "$NMB_GATE_JOBS" -count=1 -tags router -exec qemu-mips-static ./...
	# The helper's build (tag nmbprobe): its own tests, big-endian.
	go test -p "$NMB_GATE_JOBS" -count=1 -tags "$PROBE_TAGS" -exec qemu-mips-static -run "$PROBE_TESTS" ./tools/router/daemonprobe ./internal/routerd
}

# step_seccomp_trace (RT-1043a3 5.3): the traces the drift step compares the allow list with.
# qemu-user answers seccomp with ENOSYS, so the program runs on unfiltered; the trace after the
# first seccomp line is its own path. -D keeps the trace apart from the program's output.
step_seccomp_trace() {
	local probe="$NMB_OUT/router-jailprobe" dprobe="$NMB_OUT/router-daemonprobe" run
	go build -p "$NMB_GATE_JOBS" -tags router -trimpath -ldflags='-s -w' -o "$probe" ./tools/router/jailprobe
	# The helper's build: vet and its own tests on the PC (the gate's other steps do not set
	# the tag), then the mips build that is traced.
	env -u GOOS -u GOARCH -u GOMIPS go vet -tags "$PROBE_TAGS" ./tools/router/daemonprobe ./internal/routerd
	env -u GOOS -u GOARCH -u GOMIPS go test -p "$NMB_GATE_JOBS" -count=1 -tags "$PROBE_TAGS" -run "$PROBE_TESTS" ./tools/router/daemonprobe ./internal/routerd
	go build -p "$NMB_GATE_JOBS" -tags "$PROBE_TAGS" -trimpath -ldflags='-s -w' -o "$dprobe" ./tools/router/daemonprobe
	for run in help:--help version:--version; do
		qemu-mips-static -strace -D "$NMB_OUT/seccomp-trace-${run%%:*}.log" "$BIN" "${run#*:}" >/dev/null
	done
	qemu-mips-static -strace -D "$NMB_OUT/seccomp-trace-probe.log" "$probe" --once
	trace_daemon "$dprobe"
	wc -l -- "$NMB_OUT"/seccomp-trace-*.log
	step_seccomp_scan "$probe" "$dprobe"
}

# trace_daemon DAEMONPROBE (RT-1043b1, brief RT-1043b 6.2): the router daemon's body, which nmbd
# refuses to run under qemu-user. Two runs on one run root (folder nmbd, mode 0750): a first
# start, then one that reads the first's markers and sweeps a planted temporary file. A run
# without a component_stop line and a clean run marker is not the daemon's path and fails.
trace_daemon() {
	local root n out
	root=$(mktemp -d)
	# shellcheck disable=SC2064 # the folder of this call
	trap "rm -rf -- '$root'" RETURN
	mkdir -m 0750 -- "$root/nmbd"
	chmod 0750 -- "$root/nmbd"
	for n in 1 2; do
		[ "$n" -eq 1 ] || : >"$root/nmbd/.run.json.1.0123456789abcdef.tmp"
		out=$(qemu-mips-static -strace -D "$NMB_OUT/seccomp-trace-daemon$n.log" "$1" --run-root "$root" --uid "$(id -u)" --once)
		grep -q '"event":"component_stop"' <<<"$out" || { printf 'daemonprobe run %s did not stop cleanly:\n%s\n' "$n" "$out"; return 1; }
		grep -q '"stop":"clean"' -- "$root/nmbd/run.json" || { echo "daemonprobe run $n left no clean run marker"; return 1; }
		[ ! -e "$root/nmbd/.run.json.1.0123456789abcdef.tmp" ] || { echo 'the planted temporary file was not swept'; return 1; }
	done
	printf 'daemonprobe: two runs, markers: %s\n' "$(cd -- "$root/nmbd" && echo *)"
}

# seccompgen FILE-ARGS...: the tool runs on the PC, whatever the build target is.
seccompgen() {
	env -u GOOS -u GOARCH -u GOMIPS go run ./tools/router/seccompgen "$@"
}

# step_seccomp_scan JAILPROBE DAEMONPROBE: the system call sites of the linked code (seccompgen
# scan), which justify and linked read in router:seccomp-drift.
#   shipped   the three programs exactly as built above (-s -w; the scan takes the functions
#             from Go's own table, which a stripped program keeps)
#   noinline  the same three programs built without inlining and with their symbol table, so
#             that every function has its own body (justify names functions). The scan runs
#             twice on each, with the functions from Go's table and from the ELF symbol
#             table; the two listings must be the same.
step_seccomp_scan() {
	local probe=$1 dprobe=$2 pkg name bin tags
	seccompgen scan -bin "$BIN" >"$NMB_OUT/seccomp-sites-nmbd-shipped.txt"
	seccompgen scan -bin "$probe" >"$NMB_OUT/seccomp-sites-jailprobe-shipped.txt"
	seccompgen scan -bin "$dprobe" >"$NMB_OUT/seccomp-sites-daemonprobe-shipped.txt"
	for pkg in nmbd:./cmd/nmbd jailprobe:./tools/router/jailprobe daemonprobe:./tools/router/daemonprobe; do
		name=${pkg%%:*}
		bin="$NMB_OUT/seccomp-scan-$name.bin"
		tags=router
		[ "$name" != daemonprobe ] || tags=$PROBE_TAGS
		go build -p "$NMB_GATE_JOBS" -tags "$tags" -trimpath -gcflags=all=-l -o "$bin" "${pkg#*:}"
		seccompgen scan -funcs pclntab -bin "$bin" >"$NMB_OUT/seccomp-sites-$name-noinline.txt"
		seccompgen scan -funcs symtab -bin "$bin" >"$NMB_OUT/seccomp-sites-$name-noinline-symtab.txt"
		rm -f -- "$bin"
		cmp -- "$NMB_OUT/seccomp-sites-$name-noinline.txt" "$NMB_OUT/seccomp-sites-$name-noinline-symtab.txt" || {
			echo "the scan of $name differs between Go's function table and the ELF symbol table"
			return 1
		}
	done
	wc -l -- "$NMB_OUT"/seccomp-sites-*.txt
}

step_seccomp_drift() {
	local goroot n
	local -a traces=() shipped=() noinline=()
	goroot=$(env -u GOOS -u GOARCH -u GOMIPS go env GOROOT)
	for n in help version probe daemon1 daemon2; do traces+=(-trace "$NMB_OUT/seccomp-trace-$n.log"); done
	for n in nmbd jailprobe daemonprobe; do
		shipped+=(-sites "$NMB_OUT/seccomp-sites-$n-shipped.txt")
		noinline+=(-sites "$NMB_OUT/seccomp-sites-$n-noinline.txt")
	done
	seccompgen check -dir internal/sandbox "${traces[@]}"
	seccompgen runtime -dir internal/sandbox \
		-asm "$goroot/src/runtime/sys_linux_mipsx.s" \
		-asm "$goroot/src/internal/runtime/syscall/linux/defs_linux_mipsx.go"
	seccompgen justify -dir internal/sandbox -src "$goroot/src" "${traces[@]}" "${noinline[@]}"
	# The reverse: every call the linked programs can issue against the filter, in the code
	# as shipped and in the build without inlining (the functions of the reviewed file).
	seccompgen linked -dir internal/sandbox "${shipped[@]}" "${noinline[@]}"
}

step_rootfs() {
	local out
	out=$(qemu-mips-static -L "$rootfs" "$BIN" --version)
	printf '%s\n' "$out"
	grep -qx 'arch: mips' <<<"$out" && grep -qx 'gomips: softfloat' <<<"$out"
}

step_ipk() {
	local tool="$NMB_BIN/ipktool" version mtime
	env -u GOOS -u GOARCH -u GOMIPS go build -o "$tool" ./tools/router/ipktool
	mtime=$(git log -1 --format=%ct)
	version=$("$tool" version -time "$mtime" -hash "$(git rev-parse --short=12 HEAD)")
	rm -f -- "$OUTDIR"/*.ipk "$OUTDIR"/*.manifest "$OUTDIR"/*.sig "$OUTDIR/Packages"
	"$tool" build -bin "$BIN" -files tools/router/files -control tools/router/control \
		-version "$version" -arch "$ARCH_OPKG" -mtime "$mtime" -out "$OUTDIR" >>"$NMB_OUT/router-sizes.tsv"
	tail -n 1 -- "$NMB_OUT/router-sizes.tsv"
}

# step_probes (RT-1043b1, B-R03): tools/router/probes.sh, on the helpers router:seccomp-trace built.
step_probes() {
	bash tools/router/probes.sh "$BIN" "$(ls -- "$OUTDIR"/*.ipk)" "$NMB_OUT/router-jailprobe" "$NMB_OUT/router-daemonprobe"
}

# opkg_root DIR: an offline root for the image's opkg; the dependencies are marked installed so
# opkg checks the package itself (format, architecture, files, control scripts), not the image.
opkg_root() {
	local p
	mkdir -p -- "$1/usr/lib/opkg/info" "$1/tmp" "$1/var/lock"
	printf 'dest root /\narch all 1\narch noarch 1\narch %s 10\nlists_dir ext /tmp/lists\n' "$ARCH_OPKG" >"$1/opkg.conf"
	for p in libc procd-ujail; do
		printf 'Package: %s\nVersion: 1\nStatus: install ok installed\nArchitecture: %s\n\n' "$p" "$ARCH_OPKG"
		: >"$1/usr/lib/opkg/info/$p.list"
	done >"$1/usr/lib/opkg/status"
}

# postinst_in ROOT: the installed postinst run as the ImageBuilder runs it after its offline opkg
# install (opkg itself does not run scripts with --offline-root), with the image's busybox ash.
postinst_in() {
	IPKG_INSTROOT=$1 qemu-mips-static -L "$rootfs" "$rootfs/bin/busybox" sh "$1/usr/lib/opkg/info/nmbd.postinst" configure
}

# opkg_in ROOT ARGS...: the image's own opkg on the offline root ROOT.
opkg_in() {
	local root=$1
	shift
	qemu-mips-static -L "$rootfs" "$rootfs/bin/opkg" -f "$root/opkg.conf" --offline-root "$root" "$@"
}

# step_version: the image's opkg orders the versions ipktool makes (brief RT-1043a3 6.3).
step_version() {
	local tool="$NMB_BIN/ipktool" root early late other
	root=$(mktemp -d)
	trap 'rm -rf -- "$root"' RETURN
	opkg_root "$root"
	early=$("$tool" version -time 1795000000 -hash 6c21c6fc4bc7)
	late=$("$tool" version -time 1795000001 -hash 000000000000)
	other=$("$tool" version -time 1795000000 -hash fffffffffff0)
	printf '%s\n%s\n%s\n' "$early" "$late" "$other"
	opkg_in "$root" compare-versions "$early" '<<' "$late" || { echo "$early is not older than $late"; return 1; }
	! opkg_in "$root" compare-versions "$late" '<<' "$early" || { echo "$late is older than $early"; return 1; }
	! opkg_in "$root" compare-versions "$early" = "$other" || { echo "$early equals $other"; return 1; }
	opkg_in "$root" compare-versions "$late" '<<' 0.1.0 || { echo "$late is not older than 0.1.0"; return 1; }
}

# keep_listed ROOT: the lines of sbin/sysupgrade's list_static_conffiles (sed of keep.d, then
# find of files and links), run with the image's busybox inside ROOT, list a file in /etc/nmb/.
keep_listed() {
	local bb="qemu-mips-static -L $rootfs $rootfs/bin/busybox" paths got
	mkdir -p -- "$1/etc/nmb"
	: >"$1/etc/nmb/probe.conf"
	paths=$(cd -- "$1" && $bb sed -ne '/^[[:space:]]*$/d; /^#/d; s|^/||; p' lib/upgrade/keep.d/nmbd)
	# shellcheck disable=SC2086 # the path list is split as sysupgrade splits it
	got=$(cd -- "$1" && $bb find $paths \( -type f -o -type l \))
	[ "$got" = etc/nmb/probe.conf ] || { echo "keep.d/nmbd lists '$got', want etc/nmb/probe.conf"; return 1; }
	echo 'sysupgrade keeps etc/nmb/ (list_static_conffiles lines)'
}

step_opkg() {
	local root ipk p
	root=$(mktemp -d)
	trap 'rm -rf -- "$root"' RETURN
	ipk=$(ls -- "$OUTDIR"/*.ipk)
	opkg_root "$root"
	opkg_in "$root" install "$ipk"
	for p in usr/sbin/nmbd etc/init.d/nmbd etc/capabilities/nmbd.json lib/upgrade/keep.d/nmbd; do
		[ -f "$root/$p" ] || { echo "opkg did not install $p"; return 1; }
	done
	[ ! -e "$root/etc/seccomp" ] || { echo 'the package still installs etc/seccomp'; return 1; }
	if grep -E '^Depends:.*seccomp' "$root/usr/lib/opkg/info/nmbd.control"; then
		echo 'the package depends on procd-seccomp'
		return 1
	fi
	grep -qx 'Maintainer: NetworkMeasureBox contributors' "$root/usr/lib/opkg/info/nmbd.control"
	grep -qx 'License: MIT' "$root/usr/lib/opkg/info/nmbd.control"
	keep_listed "$root"
	if [ ! -x "$root/usr/sbin/nmbd" ] || [ ! -x "$root/etc/init.d/nmbd" ]; then
		echo "binary or init script installed without the executable bit"
		return 1
	fi
	cmp -- "$BIN" "$root/usr/sbin/nmbd"
	grep -q '^Require-User: nmb=372:nmb=372$' "$root/usr/lib/opkg/info/nmbd.control"
	awk -v RS= '/(^|\n)Package: nmbd\n/ && /\nStatus: install [a-z]+ installed(\n|$)/ {found=1} END {exit !found}' "$root/usr/lib/opkg/status"
}

# user_root DIR: an offline root with the rootfs's lib/functions.sh and a copy of its
# etc/passwd, group and shadow (contents only: the rootfs files are read-only).
user_root() {
	local f
	opkg_root "$1"
	mkdir -p -- "$1/lib/functions" "$1/etc/rc.d"
	cat -- "$rootfs/lib/functions.sh" >"$1/lib/functions.sh"
	for f in service.sh procd.sh; do cat -- "$rootfs/lib/functions/$f" >"$1/lib/functions/$f"; done
	mkdir -p -- "$1/usr/share/libubox"
	cat -- "$rootfs/usr/share/libubox/jshn.sh" >"$1/usr/share/libubox/jshn.sh"
	for f in passwd group shadow rc.common; do cat -- "$rootfs/etc/$f" >"$1/etc/$f"; done
}

# user_planted NAME PASSWD_LINE GROUP_LINE: postinst must refuse the root and append nothing.
user_planted() {
	local root=$1/$2 f
	user_root "$root"
	[ -z "$3" ] || printf '%s\n' "$3" >>"$root/etc/passwd"
	[ -z "$4" ] || printf '%s\n' "$4" >>"$root/etc/group"
	for f in passwd group shadow; do cp -- "$root/etc/$f" "$root/etc/$f.before"; done
	{ opkg_in "$root" install "$5" && postinst_in "$root"; } >"$1/$2.log" 2>&1 || true
	for f in passwd group shadow; do
		cmp -s -- "$root/etc/$f.before" "$root/etc/$f" || { echo "$2: postinst changed etc/$f"; return 1; }
	done
	grep -q 'uid or gid 372 is held by another name' "$1/$2.log" || { echo "$2: postinst did not refuse:"; cat -- "$1/$2.log"; return 1; }
	echo "$2: refused, nothing appended"
}

# prerm_guard DIR: with IPKG_NO_SCRIPT=1 prerm calls nothing; without it the recorder runs.
prerm_guard() {
	local root=$1/prerm
	mkdir -p -- "$root/lib"
	# shellcheck disable=SC2016 # expanded by the prerm's shell
	printf 'default_prerm() { : >"$IPKG_INSTROOT/called"; }\n' >"$root/lib/functions.sh"
	IPKG_NO_SCRIPT=1 IPKG_INSTROOT=$root qemu-mips-static -L "$rootfs" "$rootfs/bin/busybox" sh tools/router/control/prerm
	[ ! -e "$root/called" ] || { echo 'prerm ran with IPKG_NO_SCRIPT=1'; return 1; }
	IPKG_INSTROOT=$root qemu-mips-static -L "$rootfs" "$rootfs/bin/busybox" sh tools/router/control/prerm
	[ -e "$root/called" ] || { echo 'prerm recorder never ran (the guard test proves nothing)'; return 1; }
	echo 'prerm: guard stops it with IPKG_NO_SCRIPT=1'
}

# step_user: brief RT-1043a3 8.3 (S6) and 8.4 (prerm).
step_user() {
	local d ipk f want line bad=0
	d=$(mktemp -d)
	trap 'rm -rf -- "$d"' RETURN
	ipk=$(ls -- "$OUTDIR"/*.ipk)
	user_root "$d/good"
	opkg_in "$d/good" install "$ipk"
	postinst_in "$d/good"
	while IFS=$'\t' read -r f want; do
		line=$(grep '^nmb:' "$d/good/etc/$f" || true)
		[ "$line" = "$want" ] || { printf 'etc/%s: %s, want %s\n' "$f" "${line:-nothing}" "$want"; bad=1; }
	done <<<"$USER_LINES"
	[ "$bad" -eq 0 ] && echo 'good root: the three lines are exact'
	# rc.common enable of the image (run by default_postinst): START=99, STOP=10 (A3-R30)
	for f in S99nmbd K10nmbd; do
		[ -L "$d/good/etc/rc.d/$f" ] || { echo "no etc/rc.d/$f after enable: $(ls "$d/good/etc/rc.d")"; bad=1; }
	done
	user_planted "$d" uid "other:x:372:100::/:/bin/false" '' "$ipk" || bad=1
	user_planted "$d" gid '' "other:x:372:" "$ipk" || bad=1
	user_planted "$d" nmbid "nmb:x:373:373:nmb:/var/run/nmb:/bin/false" "nmb:x:373:" "$ipk" || bad=1
	prerm_guard "$d" || bad=1
	return "$bad"
}

step_init() {
	"$NMB_ROOT/tools/router/qemu-user.sh" --rootfs "$rootfs" --bin "$BIN" --init tools/router/files/etc/init.d/nmbd
}

# step_docs: brief RT-1043a3 A3-R16. Notes of earlier packages, the requirement extracts and the
# a3 brief itself record history or quote it; every other document must not tell to opkg install nmbd.
step_docs() {
	local hits p
	hits=$(grep -rnIiE 'opkg install' docs README.md |
		grep -vE '^docs/(briefs/[^:]*-notes\.md|briefs/RT-1043a3\.md|requirements/)' |
		grep -iE 'nmb|\.ipk' || true)
	if [ -n "$hits" ]; then
		printf 'documents still tell to opkg install nmbd:\n%s\n' "$hits"
		return 1
	fi
	# shellcheck disable=SC2016 # the backquotes are Markdown text
	for p in 'used only as the ImageBuilder input of the NMB image' '`sysupgrade` of a signed NMB image only' \
		'the seccomp filter is installed by nmbd itself (RT-1043a3)' '| **RT-1043a3** |'; do
		grep -qF -- "$p" docs/briefs/RT-1043.md || { echo "brief RT-1043 lacks: $p"; return 1; }
	done
	echo 'no document tells to opkg install nmbd; RT-1043 has the RT-1043a3 6.5 text'
}

step_sign() {
	local tool="$NMB_BIN/ipktool" man
	man=$(ls -- "$OUTDIR"/*.ipk.manifest)
	"$tool" sign -key "$key" -in "$man" -out "$man.sig"
	"$tool" sign -key "$key" -in "$OUTDIR/Packages" -out "$OUTDIR/Packages.sig"
	"$tool" verify -pub "$pub" -in "$man" -sig "$man.sig"
	"$tool" verify -pub "$pub" -in "$OUTDIR/Packages" -sig "$OUTDIR/Packages.sig"
}

step_recipe() {
	"$NMB_ROOT/tools/router/imagebuilder-selftest.sh" "$NMB_BIN/ipktool"
}

# nokey_scan: reads NUL-separated paths on stdin; fails on a file named authorized_keys or a file
# with an OpenSSH public key line.
nokey_scan() {
	local f bad=0
	while IFS= read -r -d '' f; do
		case "$f" in
		authorized_keys | */authorized_keys) printf '%s: an authorized_keys file\n' "$f"; bad=1 ;;
		esac
		if [ -f "$f" ] && grep -qE -- "$SSH_KEY_RE" "$f"; then
			printf '%s: holds an OpenSSH public key line\n' "$f"
			bad=1
		fi
	done
	return "$bad"
}

# step_nokey (K2, A3-R40): the tracked files, then a plant (a generated key line and a file named
# authorized_keys in a temporary folder) that the scan must catch.
step_nokey() {
	local d rc=0
	git ls-files -z | nokey_scan || return 1
	echo 'no tracked authorized_keys, no tracked public key line'
	d=$(mktemp -d)
	trap 'rm -rf -- "$d"' RETURN
	ssh-keygen -q -t ed25519 -N '' -C '' -f "$d/k"
	cp -- "$d/k.pub" "$d/notes.txt"
	printf 'x\n' >"$d/authorized_keys"
	printf '%s\0' "$d/notes.txt" | nokey_scan >/dev/null || rc=$((rc + 1))
	printf '%s\0' "$d/authorized_keys" | nokey_scan >/dev/null || rc=$((rc + 2))
	[ "$rc" -eq 3 ] || { echo "the scan missed a plant ($rc)"; return 1; }
	echo 'plants caught: a generated key line, a file named authorized_keys'
}

# step_fw_netns (U-R04, U-R08 to U-R11): the golden ruleset as enforced; then the same file
# without the jump into zone mob must be seen to differ (a test that cannot see an open port
# proves nothing).
step_fw_netns() {
	local d rc=0
	"$NMB_ROOT/tools/router/fw-netns.sh" --want "$NMB_ROOT/tools/router/fw-netns.want" "$NMB_ROOT/tools/router/fw-render.golden"
	d=$(mktemp -d)
	# shellcheck disable=SC2064 # the folder of this call
	trap "rm -rf -- '$d'" RETURN
	grep -v 'iifname "mob0" jump input_mob' -- "$NMB_ROOT/tools/router/fw-render.golden" >"$d/no-mob-jump.nft"
	"$NMB_ROOT/tools/router/fw-netns.sh" --want "$NMB_ROOT/tools/router/fw-netns.want" "$d/no-mob-jump.nft" >"$d/out" 2>&1 || rc=$?
	if [ "$rc" -ne 1 ] || ! grep -q '^> in mob0 tcp/22 from public-v4: open$' -- "$d/out"; then
		echo "the plant (no jump into zone mob) was not seen: exit $rc"
		cat -- "$d/out"
		return 1
	fi
	echo 'plant caught: without the jump into zone mob TCP 22 is open on mob0'
}

step_hotplug() {
	"$NMB_ROOT/tools/router/hotplug-selftest.sh" --rootfs "$rootfs"
}

step_login() {
	"$NMB_ROOT/tools/router/key-login-selftest.sh" --rootfs "$rootfs" "$NMB_BIN/ipktool"
}

: >"$NMB_OUT/router-sizes.tsv"
nmb_run_step router:deps "PC" step_deps
nmb_run_step router:build "PC (cross build linux/mips softfloat, CGO_ENABLED=0)" step_build
nmb_run_step router:size "PC" step_size
nmb_run_step router:seccomp-trace "PC, qemu-mips-static user mode -strace" step_seccomp_trace
nmb_run_step router:seccomp-drift "PC" step_seccomp_drift
if [ "$tests" -eq 1 ]; then
	nmb_run_step router:test "PC, qemu-mips-static user mode" step_test
	if [ -z "$rootfs" ]; then
		printf 'router:test TestUsignInterop not run: no --rootfs (the OpenWrt usign comes from the rootfs)\n'
	fi
else
	printf 'router:test not run (--no-test, local use only)\n'
fi
if [ -n "$rootfs" ]; then
	nmb_run_step router:rootfs "PC, qemu-mips-static -L OpenWrt 22.03.7 rootfs" step_rootfs
fi
nmb_run_step router:ipk "PC" step_ipk
nmb_run_step router:probes "PC" step_probes
nmb_run_step router:docs "PC" step_docs
nmb_run_step router:recipe "PC, fake ImageBuilder and make, throw-away keys" step_recipe
nmb_run_step router:nokey "PC" step_nokey
nmb_run_step router:fw-netns "PC, user + network namespaces, the PC's nft and kernel" step_fw_netns
if [ -n "$rootfs" ]; then
	nmb_run_step router:version "PC, qemu-mips-static, OpenWrt 22.03.7 opkg" step_version
	nmb_run_step router:opkg "PC, qemu-mips-static, OpenWrt 22.03.7 opkg, offline root" step_opkg
	nmb_run_step router:user "PC, qemu-mips-static, OpenWrt 22.03.7 opkg and busybox, copy of its passwd/group/shadow" step_user
	nmb_run_step router:init "PC, qemu-mips-static, OpenWrt 22.03.7 busybox ash" step_init
	nmb_run_step router:hotplug "PC, user namespace + chroot into a rootfs copy, OpenWrt 22.03.7 busybox via binfmt qemu-mips" step_hotplug
	nmb_run_step router:login "PC, user + network namespace, chroot into a rootfs copy, OpenWrt 22.03.7 dropbear via binfmt qemu-mips" step_login
fi
if [ -n "$key" ]; then
	nmb_run_step router:sign "PC" step_sign
else
	printf 'router:sign not run: no --key; the package is unsigned (signing is the owner step)\n'
fi
cat -- "$NMB_OUT/router-sizes.tsv"
nmb_finish
