#!/usr/bin/env bash
# Router build of package RT-1043a (TP-Link TL-WR1043ND v1, OpenWrt 22.03.7, mips_24kc):
#   router:deps     the router build tag links none of the packages the brief keeps out (net/http, TLS)
#   router:build    nmbd for linux/mips GOMIPS=softfloat, -tags router, CGO off, -trimpath, -s -w
#   router:size     stripped and xz -9e size against the budget (brief 3.2, 5.2); over it fails
#   router:test     every package's unit tests run under qemu-mips-static (big-endian, soft float)
#   router:rootfs   nmbd --version under qemu-mips-static -L <22.03.7 rootfs>   (only with --rootfs)
#   router:ipk      the .ipk, its manifest and the Packages index, without the OpenWrt SDK
#   router:opkg     the image's own opkg installs the .ipk into an empty offline root (only with --rootfs)
#   router:sign     NMB signature over the manifest and usign signature over Packages (only with --key)
# Usage: tools/router/build.sh [--rootfs DIR] [--key SECRETKEY --pub PUBLICKEY] [--no-test]
# The real NMB key never comes here unless the owner passes it; without --key the package is
# built unsigned and the summary says so.
set -euo pipefail
# shellcheck source=tools/lib.sh
. "$(dirname -- "${BASH_SOURCE[0]}")/../lib.sh"

# Budget (bytes). Brief RT-1043 3.2: about 2.0 MB of JFFS2 overlay in all; 5.2: the headless Go
# probe must stay near the skeleton's 1,835,199 B stripped / 493,220 B xz. 2 MiB stripped and
# 512 KiB in xz leave the rest of the overlay to config, logs and the C tier.
readonly BUDGET_STRIPPED=2097152
readonly BUDGET_XZ=524288
readonly ARCH_OPKG=mips_24kc
readonly FORBIDDEN_DEPS='^(net/http|crypto/tls|crypto/x509|net/http/.*)$'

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

# step_deps: the router tag must select its own files (profile_router.go and any later
# router-only file), the router build may link nothing the full build does not, and none of
# FORBIDDEN_DEPS. The skeleton links no HTTP yet, so today the two dependency sets are equal;
# the check is that the tag still changes the file set and never adds or brings back a package.
step_deps() {
	local full router files_full files_router bad extra
	full=$(go list -deps ./cmd/nmbd | sort)
	router=$(go list -deps -tags router ./cmd/nmbd | sort)
	files_full=$(go list -f '{{join .GoFiles " "}}' ./cmd/nmbd)
	files_router=$(go list -f '{{join .GoFiles " "}}' -tags router ./cmd/nmbd)
	if [ "$files_full" = "$files_router" ]; then
		echo "the router tag selects no file of cmd/nmbd: $files_router"
		return 1
	fi
	case " $files_router " in
	*" profile_router.go "*) ;;
	*) echo "profile_router.go is not in the router build"; return 1 ;;
	esac
	extra=$(comm -13 <(printf '%s\n' "$full") <(printf '%s\n' "$router"))
	if [ -n "$extra" ]; then
		printf 'the router build links packages the full build does not:\n%s\n' "$extra"
		return 1
	fi
	bad=$(grep -E "$FORBIDDEN_DEPS" <<<"$router" || true)
	if [ -n "$bad" ]; then
		printf 'the router build links packages the brief keeps out:\n%s\n' "$bad"
		return 1
	fi
	printf 'files full: %s\nfiles router: %s\n' "$files_full" "$files_router"
	printf 'packages: full %s, router %s; left out by the tag: %s\n' "$(wc -l <<<"$full")" "$(wc -l <<<"$router")" \
		"$(comm -23 <(printf '%s\n' "$full") <(printf '%s\n' "$router") | tr '\n' ' ')"
}

step_build() {
	local info want
	go build -p "$NMB_GATE_JOBS" -tags router -trimpath -ldflags='-s -w' -o "$BIN" ./cmd/nmbd
	info=$(go version -m "$BIN")
	printf '%s\n' "$info"
	for want in CGO_ENABLED=0 GOOS=linux GOARCH=mips GOMIPS=softfloat -trimpath=true -tags=router; do
		grep -qF -- "	build	$want" <<<"$info" || {
			printf 'binary lacks the build setting %s\n' "$want"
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
	version="0.0.0~git$(git rev-parse --short=12 HEAD)"
	mtime=$(git log -1 --format=%ct)
	rm -f -- "$OUTDIR"/*.ipk "$OUTDIR"/*.manifest "$OUTDIR"/*.sig "$OUTDIR/Packages"
	"$tool" build -bin "$BIN" -files tools/router/files -control tools/router/control \
		-version "$version" -arch "$ARCH_OPKG" -mtime "$mtime" -out "$OUTDIR" >>"$NMB_OUT/router-sizes.tsv"
	tail -n 1 -- "$NMB_OUT/router-sizes.tsv"
}

step_opkg() {
	local root ipk p
	root=$(mktemp -d)
	trap 'rm -rf -- "$root"' RETURN
	ipk=$(ls -- "$OUTDIR"/*.ipk)
	mkdir -p -- "$root/usr/lib/opkg/info" "$root/tmp" "$root/var/lock"
	printf 'dest root /\narch all 1\narch noarch 1\narch %s 10\nlists_dir ext /tmp/lists\n' "$ARCH_OPKG" >"$root/opkg.conf"
	# The offline root is empty: the dependencies are marked installed so opkg checks the
	# package itself (format, architecture, files, control scripts), not the image.
	for p in libc procd-ujail procd-seccomp; do
		printf 'Package: %s\nVersion: 1\nStatus: install ok installed\nArchitecture: %s\n\n' "$p" "$ARCH_OPKG"
		: >"$root/usr/lib/opkg/info/$p.list"
	done >"$root/usr/lib/opkg/status"
	qemu-mips-static -L "$rootfs" "$rootfs/bin/opkg" -f "$root/opkg.conf" --offline-root "$root" install "$ipk"
	for p in usr/sbin/nmbd etc/init.d/nmbd etc/seccomp/nmbd.json etc/capabilities/nmbd.json; do
		[ -f "$root/$p" ] || { echo "opkg did not install $p"; return 1; }
	done
	if [ ! -x "$root/usr/sbin/nmbd" ] || [ ! -x "$root/etc/init.d/nmbd" ]; then
		echo "binary or init script installed without the executable bit"
		return 1
	fi
	cmp -- "$BIN" "$root/usr/sbin/nmbd"
	grep -q '^Require-User: nmb=372:nmb=372$' "$root/usr/lib/opkg/info/nmbd.control"
	awk -v RS= '/(^|\n)Package: nmbd\n/ && /\nStatus: install [a-z]+ installed(\n|$)/ {found=1} END {exit !found}' "$root/usr/lib/opkg/status"
}

step_sign() {
	local tool="$NMB_BIN/ipktool" man
	man=$(ls -- "$OUTDIR"/*.ipk.manifest)
	"$tool" sign -key "$key" -in "$man" -out "$man.sig"
	"$tool" sign -key "$key" -in "$OUTDIR/Packages" -out "$OUTDIR/Packages.sig"
	"$tool" verify -pub "$pub" -in "$man" -sig "$man.sig"
	"$tool" verify -pub "$pub" -in "$OUTDIR/Packages" -sig "$OUTDIR/Packages.sig"
}

: >"$NMB_OUT/router-sizes.tsv"
nmb_run_step router:deps "PC" step_deps
nmb_run_step router:build "PC (cross build linux/mips softfloat, CGO_ENABLED=0)" step_build
nmb_run_step router:size "PC" step_size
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
if [ -n "$rootfs" ]; then
	nmb_run_step router:opkg "PC, qemu-mips-static, OpenWrt 22.03.7 opkg, offline root" step_opkg
fi
if [ -n "$key" ]; then
	nmb_run_step router:sign "PC" step_sign
else
	printf 'router:sign not run: no --key; the package is unsigned (signing is the owner step)\n'
fi
cat -- "$NMB_OUT/router-sizes.tsv"
nmb_finish
