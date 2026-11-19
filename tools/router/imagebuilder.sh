#!/usr/bin/env bash
# The NMB image recipe for the TP-Link TL-WR1043ND v1 on OpenWrt 22.03.7 ath79 (brief RT-1043a3
# sections 6.2, 6.4, 9; package RT-1043a3-3). The only route by which nmbd reaches a router.
# Owner-run, outside the gate (the gate runs imagebuilder-selftest.sh against a fake make).
#
# Usage: tools/router/imagebuilder.sh IMAGEBUILDER_DIR IPK_DIR --pub PUBLICKEY
#            --ib-archive ARCHIVE --ib-sha256 HEX --out DIR [--ssh-key FILE] [--offline]
#   IMAGEBUILDER_DIR  the unpacked 22.03.7 ath79/generic ImageBuilder; never written to: every run
#                     works on a throw-away copy (K1b)
#   IPK_DIR           exactly one nmbd_*.ipk with its .manifest and .manifest.sig (NMB signature)
#   --pub             the NMB usign public key the manifest signature is checked with
#   --ib-archive/--ib-sha256  the ImageBuilder archive and the SHA-256 recorded when it was fetched
#   --out             0700 folder outside the worktree for the images (they hold the ssh key, K1c)
#   --ssh-key         the owner's ssh PUBLIC key (default ~/.ssh/id_ed25519.pub, owner decision
#                     2026-11-19); read only by `ipktool pubkey`, never printed, never in argv
#   --offline         run make image without a network (user + network namespace): a package
#                     missing from the ImageBuilder's dl/ cache then fails the build
# Environment: NMB_IPKTOOL (ipktool binary; default: built from this tree into the staging folder).
# Output: the key's type and fingerprint, the images' names, SHA-256 and overlay room. Exit 0 ok,
# 1 a check failed, 2 usage. The images are unsigned; signing and flashing are owner steps.

# K3: refuse any trace before anything else; the key must never reach a trace.
case "$-" in
*x*) echo 'imagebuilder: refuses to run with xtrace (bash -x)' >&2; exit 2 ;;
esac
case ":${SHELLOPTS:-}:" in
*:xtrace:*) echo 'imagebuilder: refuses to run with xtrace (SHELLOPTS)' >&2; exit 2 ;;
esac
set +x
if [ -n "${BASH_ENV:-}" ] || [ -n "${ENV:-}" ]; then
	echo 'imagebuilder: refuses to run with BASH_ENV or ENV set' >&2
	exit 2
fi
set -euo pipefail
umask 077

HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly HERE
TREE=$(git -C "$HERE" rev-parse --show-toplevel 2>/dev/null || (cd -- "$HERE/../.." && pwd))
readonly TREE
readonly PROFILE=tplink_tl-wr1043nd-v1
readonly IMAGE_FILES="$HERE/image-files"
readonly STAGE_PATTERN=nmb-ib-stage
readonly STALE_MINUTES=720
readonly OVERLAY_MIN=1048576
readonly NMB_BASE='OpenWrt 22.03.7 r20341-591b7e93d3'
readonly NMB_BOARD='tplink,tl-wr1043nd-v1'
readonly VERSION_RE='^[0-9A-Za-z.~+-]{1,64}$'

# The package list (brief RT-1043a3 9.1, 9.6; owner decisions 2026-11-19). One comment per group
# names the NMB need or its absence; image-packages.tsv holds the same rows with their reasons
# and imagebuilder-selftest.sh checks that the two agree.
ADD=(
	# the product, and ujail for user, capabilities and no_new_privs (B1)
	nmbd procd-ujail
	# Wi-Fi only as a WPA2 station uplink: no AP, no wolfSSL
	wpa-supplicant-mini
	# USB host (default set of the profile) for storage and tethering
	kmod-usb2 kmod-usb-ledtrig-usbport
	# USB storage, FAT only (the stick stays readable on Windows) and fsck.fat for the dirty stick
	kmod-usb-storage kmod-fs-vfat kmod-nls-cp437 kmod-nls-iso8859-1 kmod-nls-utf8 dosfstools
	# USB tethering uplink: RNDIS, CDC-Ether, CDC-NCM only
	kmod-usb-net-rndis kmod-usb-net-cdc-ether kmod-usb-net-cdc-ncm
)
REMOVE=(
	# nmbd installs its own seccomp filter (RT-1043a3 B2)
	procd-seccomp
	# NMB's own CLI only; no web server of another project (not in the 22.03.7 default set)
	luci uhttpd
	# nothing is installed on the device; updates are whole images; nmbd links no TLS
	opkg uclient-fetch libustream-wolfssl ca-bundle
	# a probe behind the main router dials nothing
	ppp ppp-mod-pppoe
	# the probe is a DHCP client: no DHCP/DNS server, no RA/DHCPv6 server
	dnsmasq odhcpd-ipv6only
	# replaced by wpa-supplicant-mini (station only)
	wpad-basic-wolfssl
	# NMB never touches the bootloader
	uboot-envtools
)

die() {
	printf 'imagebuilder: %s\n' "$1" >&2
	exit "${2:-1}"
}
usage() { die "usage: imagebuilder.sh IB_DIR IPK_DIR --pub KEY --ib-archive FILE --ib-sha256 HEX --out DIR [--ssh-key FILE] [--offline]" 2; }

# inside DIR PARENT: true when DIR is PARENT or lies below it (both resolved).
inside() {
	case "$(realpath -m -- "$1")/" in
	"$(realpath -m -- "$2")"/*) return 0 ;;
	esac
	return 1
}

stage=''
cleanup() {
	if [ -n "$stage" ] && [ -d "$stage" ]; then
		chmod -R u+w -- "$stage" 2>/dev/null || true
		rm -rf -- "$stage"
	fi
}
on_signal() {
	cleanup
	exit "$1"
}

parse_args() {
	[ "$#" -ge 2 ] || usage
	ib=$1 ipkdir=$2
	shift 2
	pub='' archive='' ibsum='' out='' sshkey="$HOME/.ssh/id_ed25519.pub" offline=0
	while [ "$#" -gt 0 ]; do
		case "$1" in
		--pub | --ib-archive | --ib-sha256 | --out | --ssh-key)
			[ "$#" -ge 2 ] || usage
			case "$1" in
			--pub) pub=$2 ;;
			--ib-archive) archive=$2 ;;
			--ib-sha256) ibsum=$2 ;;
			--out) out=$2 ;;
			--ssh-key) sshkey=$2 ;;
			esac
			shift 2
			;;
		--offline) offline=1; shift ;;
		*) usage ;;
		esac
	done
	if [ -z "$pub" ] || [ -z "$archive" ] || [ -z "$out" ] || [ -z "$sshkey" ]; then usage; fi
	[[ "$ibsum" =~ ^[0-9a-f]{64}$ ]] || die '--ib-sha256 must be 64 lower-case hex digits' 2
	if [ ! -f "$ib/Makefile" ] || [ ! -d "$ib/target/linux/ath79" ]; then die "$ib is not an ath79 ImageBuilder" 2; fi
	[ "${NMB_IB_PROFILE:-minimal}" = minimal ] || die 'the recipe builds the minimal NMB image only (NMB_IB_PROFILE)' 2
}

# out_folder (K1c): outside the worktree and the ImageBuilder, created 0700 or already 0700 and ours.
out_folder() {
	if inside "$out" "$TREE" || inside "$out" "$ib"; then
		die "--out must lie outside the worktree and the ImageBuilder" 2
	fi
	[ -e "$out" ] || mkdir -m 0700 -- "$out" || die "cannot create --out $out" 2
	if [ ! -d "$out" ] || [ -L "$out" ] || [ "$(stat -c '%a %u' -- "$out")" != "700 $(id -u)" ]; then
		die "--out $out must be a folder of this user with mode 0700" 2
	fi
	out=$(realpath -- "$out")
}

# stale_staging (K1): staging folders a SIGKILL left behind, of this user, older than any run.
stale_staging() {
	local d
	while IFS= read -r -d '' d; do
		chmod -R u+w -- "$d" 2>/dev/null || true
		rm -rf -- "$d"
		printf 'removed a stale staging folder: %s\n' "$d"
	done < <(find "${TMPDIR:-/tmp}" -maxdepth 1 -type d -name "$STAGE_PATTERN.*" -user "$(id -u)" -mmin +"$STALE_MINUTES" -print0)
}

make_stage() {
	stage=$(mktemp -d "${TMPDIR:-/tmp}/$STAGE_PATTERN.XXXXXXXX")
	trap cleanup EXIT
	trap 'on_signal 130' INT
	trap 'on_signal 143' TERM
	trap 'on_signal 129' HUP
	! inside "$stage" "$TREE" || die "the staging folder $stage lies inside the worktree"
	chmod 0700 -- "$stage"
}

# verify_inputs (6.2 points 1-4): one signed nmbd .ipk whose manifest matches; the ImageBuilder
# archive has the recorded SHA-256.
verify_inputs() {
	local -a ipks
	mapfile -t ipks < <(find "$ipkdir" -maxdepth 1 -type f -name 'nmbd_*.ipk' | sort)
	[ "${#ipks[@]}" -eq 1 ] || die "need exactly one nmbd_*.ipk in $ipkdir, found ${#ipks[@]}"
	ipk=${ipks[0]}
	if [ ! -f "$ipk.manifest" ] || [ ! -f "$ipk.manifest.sig" ]; then
		die "$ipk has no .manifest or .manifest.sig: unsigned packages are refused"
	fi
	"$IPKTOOL" verify -pub "$pub" -in "$ipk.manifest" -sig "$ipk.manifest.sig" >/dev/null || die 'manifest signature check failed'
	"$IPKTOOL" check -manifest "$ipk.manifest" -ipk "$ipk" >/dev/null || die 'manifest does not match the .ipk'
	local sum
	sum=$(sha256sum -- "$archive") || die "cannot read $archive"
	[ "${sum%% *}" = "$ibsum" ] || die 'ImageBuilder archive SHA-256 differs from the recorded value'
	version=${ipk##*/nmbd_}
	version=${version%_mips_24kc.ipk}
	[[ "$version" =~ $VERSION_RE ]] || die "unexpected package version in $ipk"
	printf 'input: %s (signature and manifest checked), ImageBuilder archive checked\n' "${ipk##*/}"
}

# stage_files (K1, K4, K5, 9.4): image-files plus the key, the release file and the mount point.
stage_files() {
	local f="$stage/files" fp
	cp -a -- "$IMAGE_FILES/." "$f"
	mkdir -m 0700 -- "$f/etc/dropbear"
	fp=$("$IPKTOOL" pubkey -in "$sshkey" -out "$f/etc/dropbear/authorized_keys" -body "$stage/body") ||
		die 'the ssh key file was refused (one public key line of an accepted type is needed)'
	printf 'ssh key: %s\n' "$fp"
	chmod 0600 -- "$f/etc/dropbear/authorized_keys" "$f/etc/shadow"
	chmod 0755 -- "$f/usr/libexec/nmb-data-worker"
	mkdir -m 0755 -- "$f/mnt" "$f/mnt/nmb-data"
	local commit=${version##*.g}
	[[ "$commit" =~ ^[0-9a-f]{12}$ ]] || commit=''
	{
		printf "NMB_VERSION='%s'\n" "$version"
		[ -z "$commit" ] || printf "NMB_COMMIT='%s'\n" "$commit"
		printf "NMB_BUILD_TIME='%s'\n" "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf "NMB_BASE='%s'\nNMB_BOARD='%s'\n" "$NMB_BASE" "$NMB_BOARD"
	} >"$f/etc/nmb_release"
	chmod 0644 -- "$f/etc/nmb_release" "$f/etc/banner" "$f/etc/banner.failsafe"
	sed -i "s/@NMB_VERSION@/$version/" -- "$f/etc/banner" "$f/etc/banner.failsafe"
}

# run_make: the throw-away ImageBuilder copy (K1b), output straight to --out (BIN_DIR); the log is
# not shown while the key is staged, and is scanned with grep -F -f so the body is never an argument.
run_make() {
	local copy="$stage/ib" log="$stage/build.log" path pkgs rc=0
	cp -a -- "$ib" "$copy"
	# only the verified package is local input: an earlier .ipk left in packages/ (an older nmbd
	# with other Depends) would otherwise win the ImageBuilder's choice
	find "$copy/packages" -maxdepth 1 -type f \( -name '*.ipk' -o -name 'Packages*' \) -delete
	cp -- "$ipk" "$copy/packages/"
	path=$(printf '%s' "$PATH" | tr ':' '\n' | { grep -v '^/mnt/' || true; } | paste -sd: -)
	pkgs="${ADD[*]} ${REMOVE[*]/#/-}"
	local -a cmd=(make -C "$copy" image PROFILE="$PROFILE" PACKAGES="$pkgs" FILES="$stage/files" BIN_DIR="$out")
	[ "$offline" -eq 0 ] || cmd=(unshare -rn "${cmd[@]}")
	printf 'building (the log is shown only after it is scanned)...\n'
	PATH=$path "${cmd[@]}" >"$log" 2>&1 </dev/null || rc=$?
	if grep -F -q -f "$stage/body" -- "$log"; then
		rm -f -- "$log"
		die 'key found in the build log'
	fi
	cp -- "$log" "$out/build.log"
	[ "$rc" -eq 0 ] || die "make image failed with exit $rc; log: $out/build.log"
}

# check_images (6.2 point 5, 6.4): the size rule on each image, then names and SHA-256 only.
check_images() {
	local img n=0
	for img in "$out"/*"$PROFILE"*-squashfs-sysupgrade.bin "$out"/*"$PROFILE"*-squashfs-factory.bin; do
		[ -f "$img" ] || continue
		n=$((n + 1))
		printf '%s\n' "${img##*/}"
		"$IPKTOOL" imagesize -in "$img" -overlay-min "$OVERLAY_MIN" || die "${img##*/} breaks the size rule"
		sha256sum -- "$img" | sed 's|  .*/|  |'
	done
	[ "$n" -eq 2 ] || die "expected a sysupgrade and a factory image in $out, found $n"
	check_manifest
}

# check_manifest: the image holds the verified nmbd and none of the removed packages.
check_manifest() {
	local man p
	man=$(find "$out" -maxdepth 1 -name "*$PROFILE*.manifest" -print -quit)
	[ -n "$man" ] || die "no ImageBuilder manifest in $out"
	grep -qxF -- "nmbd - $version" "$man" || die "the image does not hold nmbd $version"
	for p in "${REMOVE[@]}"; do
		! grep -q -- "^$p - " "$man" || die "the image still holds the removed package $p"
	done
	printf 'manifest: nmbd %s, %s packages, none of the removed ones\n' "$version" "$(wc -l <"$man")"
}

main() {
	parse_args "$@"
	out_folder
	stale_staging
	make_stage
	IPKTOOL=${NMB_IPKTOOL:-}
	if [ -z "$IPKTOOL" ]; then
		IPKTOOL="$stage/ipktool"
		(cd -- "$TREE" && CGO_ENABLED=0 go build -o "$IPKTOOL" ./tools/router/ipktool) || die 'ipktool did not build'
	fi
	verify_inputs
	stage_files
	run_make
	check_images
	printf 'images in %s (they hold the ssh key: delete them after flashing)\n' "$out"
}

main "$@"
