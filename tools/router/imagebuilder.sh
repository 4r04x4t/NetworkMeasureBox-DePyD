#!/usr/bin/env bash
# The NMB image recipe for the TP-Link TL-WR1043ND v1 on OpenWrt 22.03.7 ath79 (brief RT-1043a3
# sections 6.2, 6.4, 9; package RT-1043a3-3). The only route by which nmbd reaches a router.
# Owner-run, outside the gate (the gate runs imagebuilder-selftest.sh against a fake make).
#
# Usage: tools/router/imagebuilder.sh IMAGEBUILDER_DIR IPK_DIR --pub PUBLICKEY
#            --ib-archive ARCHIVE --ib-sha256 HEX --out DIR [--ssh-key FILE] [--offline]
#   IMAGEBUILDER_DIR  a folder whose dl/ is the package cache of earlier runs (an unpacked
#                     ImageBuilder that was used before, or any folder with a dl/); read only,
#                     never built from: the build tree is unpacked from --ib-archive on every
#                     run (K1b). Nothing else of this folder is read.
#   IPK_DIR           exactly one nmbd_*.ipk with its .manifest and .manifest.sig (NMB signature)
#   --pub             the NMB usign public key the manifest signature is checked with
#   --ib-archive/--ib-sha256  the ImageBuilder archive and the SHA-256 recorded when it was fetched
#   --out             0700 folder outside the worktree for the images (they hold the ssh key, K1c)
#   --ssh-key         the owner's ssh PUBLIC key (default ~/.ssh/id_ed25519.pub, owner decision
#                     2026-11-19); read only by `ipktool pubkey`, never printed, never in argv.
#                     Only ssh-ed25519 and ssh-rsa: the image's dropbear verifies no other type
#   --offline         run make image without a network (user + network namespace): a package
#                     missing from the dl/ cache then fails the build
# Environment: NMB_IPKTOOL (ipktool binary; default: built from this tree into the staging folder).
# Output: the key's type and fingerprint, the images' names, SHA-256 and overlay room. Exit 0 ok,
# 1 a check failed, 2 usage. The images are unsigned; signing and flashing are owner steps.
#
# What is trusted, and how each input is tied to it:
#   the archive        its SHA-256 (--ib-sha256); the staged copy is hashed and then unpacked
#   the nmbd package   NMB's signature on its manifest; the staged copy is checked and built from
#   every other package the feed lists in dl/, each checked against its signature with the keys
#                      of the unpacked archive; after the build every installed package and its
#                      version must be in those lists (or be a package the archive itself holds,
#                      or the verified nmbd), and each cached .ipk must have the listed SHA-256
# The images are built into the staging folder and reach --out only when every check passed.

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
readonly STAGE_LOCK=lock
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
	[ -d "$ib" ] || die "$ib is not a folder" 2
	[ "${NMB_IB_PROFILE:-minimal}" = minimal ] || die 'the recipe builds the minimal NMB image only (NMB_IB_PROFILE)' 2
}

# out_folder (K1c): outside the worktree and the cache folder, created 0700 or already 0700 and ours.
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

# remove_if_free DIR: removes a staging folder unless a live process holds its lock (a run holds
# the lock on DIR/lock from its start to its end, and so does every process it started). A
# folder without the lock file is a run that was killed before it took the lock.
remove_if_free() (
	if [ -e "$1/$STAGE_LOCK" ]; then
		exec 7<"$1/$STAGE_LOCK" || exit 1
		flock -n 7 || exit 1
	fi
	chmod -R u+w -- "$1" 2>/dev/null || true
	rm -rf -- "$1"
)

# stale_staging (K1): staging folders of this recipe and this user that a SIGKILL left behind.
# Not by age: every folder no live process holds is removed, so a key body staged by a killed
# run never outlives the next run.
stale_staging() {
	local d
	while IFS= read -r -d '' d; do
		if remove_if_free "$d"; then
			printf 'removed a stale staging folder: %s\n' "$d"
		else
			printf 'left a staging folder that a running process holds: %s\n' "$d"
		fi
	done < <(find "${TMPDIR:-/tmp}" -maxdepth 1 -type d -name "$STAGE_PATTERN.*" -user "$(id -u)" -print0)
}

make_stage() {
	stage=$(mktemp -d "${TMPDIR:-/tmp}/$STAGE_PATTERN.XXXXXXXX")
	trap cleanup EXIT
	trap 'on_signal 130' INT
	trap 'on_signal 143' TERM
	trap 'on_signal 129' HUP
	! inside "$stage" "$TREE" || die "the staging folder $stage lies inside the worktree"
	chmod 0700 -- "$stage"
	exec 8>"$stage/$STAGE_LOCK"
	flock -n 8 || die "cannot lock the staging folder $stage"
	[ -f "$stage/$STAGE_LOCK" ] || die "the staging folder $stage was removed by another run"
}

sha256_of() {
	local sum
	sum=$(sha256sum -- "$1") || return 1
	printf '%s\n' "${sum%% *}"
}

# verify_inputs (6.2 points 1-4): one signed nmbd .ipk whose manifest matches; the ImageBuilder
# archive has the recorded SHA-256. Each input is first copied into the 0700 staging folder; the
# copy is what is checked and what is built from, so a file changed after its check changes nothing.
verify_inputs() {
	local -a ipks
	local src
	mapfile -t ipks < <(find "$ipkdir" -maxdepth 1 -type f -name 'nmbd_*.ipk' | sort)
	[ "${#ipks[@]}" -eq 1 ] || die "need exactly one nmbd_*.ipk in $ipkdir, found ${#ipks[@]}"
	src=${ipks[0]}
	if [ ! -f "$src.manifest" ] || [ ! -f "$src.manifest.sig" ]; then
		die "$src has no .manifest or .manifest.sig: unsigned packages are refused"
	fi
	mkdir -- "$stage/in"
	ipk="$stage/in/${src##*/}"
	cp -- "$src" "$ipk"
	cp -- "$src.manifest" "$ipk.manifest"
	cp -- "$src.manifest.sig" "$ipk.manifest.sig"
	"$IPKTOOL" verify -pub "$pub" -in "$ipk.manifest" -sig "$ipk.manifest.sig" >/dev/null || die 'manifest signature check failed'
	"$IPKTOOL" check -manifest "$ipk.manifest" -ipk "$ipk" >/dev/null || die 'manifest does not match the .ipk'
	ipksum=$(sed -n 's/^sha256 //p' -- "$ipk.manifest")
	[[ "$ipksum" =~ ^[0-9a-f]{64}$ ]] || die 'the manifest has no sha256 line'
	cp -- "$archive" "$stage/ib.archive" || die "cannot read $archive"
	[ "$(sha256_of "$stage/ib.archive")" = "$ibsum" ] || die 'ImageBuilder archive SHA-256 differs from the recorded value'
	version=${ipk##*/nmbd_}
	version=${version%_mips_24kc.ipk}
	[[ "$version" =~ $VERSION_RE ]] || die "unexpected package version in $ipk"
	printf 'input: %s (signature and manifest checked), ImageBuilder archive checked\n' "${ipk##*/}"
}

# unpack_ib (K1b): the build tree is the checked archive, unpacked for this run only. Its keys
# and the names of the packages it holds itself (libc, kernel) are recorded before make runs;
# packages/ is emptied of everything (any type, any depth) and gets the verified nmbd alone; the
# cache files (feed lists with signatures, .ipk) come from IMAGEBUILDER_DIR/dl as plain files.
unpack_ib() {
	local -a tops
	mkdir -- "$stage/unpack" "$stage/keys"
	# umask 022 as the ImageBuilder expects its tree; the 0700 staging folder keeps others out
	(umask 022 && tar -xf "$stage/ib.archive" -C "$stage/unpack" --no-same-owner) || die 'the ImageBuilder archive does not unpack'
	rm -f -- "$stage/ib.archive"
	mapfile -t tops < <(find "$stage/unpack" -mindepth 1 -maxdepth 1)
	if [ "${#tops[@]}" -ne 1 ] || [ -L "${tops[0]}" ] || [ ! -f "${tops[0]}/Makefile" ] || [ ! -d "${tops[0]}/target/linux/ath79" ]; then
		die 'the archive is not one folder with an ath79 ImageBuilder'
	fi
	copy=${tops[0]}
	[ ! -d "$copy/keys" ] || find "$copy/keys" -maxdepth 1 -type f -exec cp -t "$stage/keys" -- {} +
	find "$copy" -type f \( -name 'libc_*.ipk' -o -name 'kernel_*.ipk' \) -printf '%f\n' |
		sed -n 's/^\([^_]*\)_\([^_]*\)_.*\.ipk$/\1 - \2/p' >"$stage/allowed.local"
	printf 'nmbd - %s\n' "$version" >>"$stage/allowed.local"
	mkdir -p -- "$copy/packages" "$copy/dl"
	find "$copy/packages" "$copy/dl" -mindepth 1 -delete
	cp -- "$ipk" "$copy/packages/"
	[ "$(sha256_of "$copy/packages/${ipk##*/}")" = "$ipksum" ] || die 'the copied nmbd package differs from the verified one'
	[ ! -d "$ib/dl" ] || find "$ib/dl" -maxdepth 1 -type f \( -name '*.ipk' -o -name 'openwrt_*' \) -exec cp -t "$copy/dl" -- {} +
}

# stage_files (K1, K4, K5, 9.4): image-files plus the key, the release file and the mount point.
stage_files() {
	local f="$stage/files" fp
	cp -a -- "$IMAGE_FILES/." "$f"
	mkdir -m 0700 -- "$f/etc/dropbear"
	fp=$("$IPKTOOL" pubkey -in "$sshkey" -out "$f/etc/dropbear/authorized_keys" -body "$stage/body") ||
		die 'the ssh key file was refused (one public key line, ssh-ed25519 or ssh-rsa of 3072 bits or more, is needed)'
	keytype=${fp%% *}
	case "$keytype" in
	ssh-ed25519 | ssh-rsa) ;;
	*) die 'unexpected key type from ipktool pubkey' ;;
	esac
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
	chmod 0644 -- "$f/etc/nmb_release" "$f/etc/banner" "$f/etc/banner.failsafe" "$f/etc/banner.ssh"
	sed -i "s/@NMB_VERSION@/$version/" -- "$f/etc/banner" "$f/etc/banner.failsafe"
}

# run_make: builds in the unpacked tree, images into the staging folder (BIN_DIR); the log is not
# shown while the key is staged, and is scanned with grep -F -f so the body is never an argument.
# make runs with umask 022: the ImageBuilder's own check refuses any other ("other values produce
# broken packages"), and the modes inside the image must not depend on this script's 077.
run_make() {
	local log="$stage/build.log" path pkgs rc=0
	mkdir -m 0700 -- "$stage/out"
	path=$(printf '%s' "$PATH" | tr ':' '\n' | { grep -v '^/mnt/' || true; } | paste -sd: -)
	pkgs="${ADD[*]} ${REMOVE[*]/#/-}"
	local -a cmd=(make -C "$copy" image PROFILE="$PROFILE" PACKAGES="$pkgs" FILES="$stage/files" BIN_DIR="$stage/out")
	[ "$offline" -eq 0 ] || cmd=(unshare -rn "${cmd[@]}")
	printf 'building (the log is shown only after it is scanned)...\n'
	(umask 022 && PATH=$path exec "${cmd[@]}") >"$log" 2>&1 </dev/null || rc=$?
	if grep -F -q -f "$stage/body" -- "$log"; then
		rm -f -- "$log"
		die 'key found in the build log'
	fi
	if [ "$rc" -ne 0 ]; then
		cp -- "$log" "$out/build-failed.log"
		die "make image failed with exit $rc; log: $out/build-failed.log"
	fi
}

# feed_lists: every feed list the build could have used (dl/openwrt_*, as opkg left them) must
# carry a signature made with a key of the unpacked archive; the checked, unpacked lists give
# the set of package versions the image may hold.
feed_lists() {
	local l n key ok count=0
	mkdir -- "$stage/lists"
	while IFS= read -r -d '' l; do
		n=${l##*/}
		[ -f "$l.sig" ] || die "the feed list $n has no signature"
		if gzip -t -- "$l" 2>/dev/null; then gzip -dc -- "$l" >"$stage/lists/$n"; else cp -- "$l" "$stage/lists/$n"; fi
		ok=0
		for key in "$stage/keys"/*; do
			[ -f "$key" ] || continue
			if "$IPKTOOL" verify -pub "$key" -in "$stage/lists/$n" -sig "$l.sig" >/dev/null 2>&1; then
				ok=1
				break
			fi
		done
		[ "$ok" -eq 1 ] || die "the feed list $n is not signed with a key of the ImageBuilder archive"
		count=$((count + 1))
	done < <(find "$copy/dl" -maxdepth 1 -type f -name 'openwrt_*' ! -name '*.sig' -print0 | sort -z)
	[ "$count" -gt 0 ] || die 'no feed list in the package cache'
	awk '/^Package: / { p = $2 } /^Version: / { if (p != "" && !(p in seen)) { seen[p] = 1; print p " - " $2 } p = "" }' \
		"$stage/lists"/* >"$stage/allowed.feed"
	printf 'feed lists: %s, each signed with a key of the ImageBuilder archive\n' "$count"
}

# check_images (6.2 point 5, 6.4): the size rule on each image, then names and SHA-256 only.
check_images() {
	local img n=0
	for img in "$stage/out"/*"$PROFILE"*-squashfs-sysupgrade.bin "$stage/out"/*"$PROFILE"*-squashfs-factory.bin; do
		[ -f "$img" ] || continue
		n=$((n + 1))
		printf '%s\n' "${img##*/}"
		"$IPKTOOL" imagesize -in "$img" -overlay-min "$OVERLAY_MIN" || die "${img##*/} breaks the size rule"
		sha256sum -- "$img" | sed 's|  .*/|  |'
	done
	[ "$n" -eq 2 ] || die "expected a sysupgrade and a factory image, found $n"
}

# check_manifest: the image holds the verified nmbd, every added and no removed package, and
# nothing else than the signed feed lists and the archive's own packages name, version by version
# (a higher-version package from anywhere else fails here); each cached .ipk of an installed
# feed package has the SHA-256 its signed list states.
check_manifest() {
	local p extra need
	man=$(find "$stage/out" -maxdepth 1 -type f -name "*$PROFILE*.manifest" -print -quit)
	[ -n "$man" ] || die 'the build left no package manifest'
	grep -qxF -- "nmbd - $version" "$man" || die "the image does not hold nmbd $version"
	for p in "${REMOVE[@]}"; do
		! grep -q -- "^$p - " "$man" || die "the image still holds the removed package $p"
	done
	for p in "${ADD[@]}"; do
		grep -q -- "^$p - " "$man" || die "the image lacks the package $p"
	done
	extra=$(grep -vxF -f "$stage/allowed.feed" -- "$man" | { grep -vxF -f "$stage/allowed.local" || true; } | cut -d' ' -f1 | head -n 5 | paste -sd' ' -)
	[ -z "$extra" ] || die "the image holds a package or version that no signed list names: $extra"
	need=$(grep -cvxF -f "$stage/allowed.local" -- "$man" || true)
	awk -v dl="$copy/dl" '
		function flush() { if (f != "" && s != "" && ((p " - " v) in want) && f !~ /\//) print s "  " dl "/" f; p = v = f = s = "" }
		NR == FNR { want[$0] = 1; next }
		/^Package: / { flush(); p = $2 }
		/^Version: / { v = $2 }
		/^Filename: / { f = $2 }
		/^SHA256sum: / { s = $2 }
		END { flush() }' "$man" "$stage/lists"/* | sort -u >"$stage/dl.sums"
	[ "$(wc -l <"$stage/dl.sums")" -eq "$need" ] || die 'an installed package has no entry with a file and SHA-256 in the signed lists'
	sha256sum --check --quiet --strict -- "$stage/dl.sums" >/dev/null 2>&1 || die 'a cached package differs from the SHA-256 in its signed list'
	printf 'manifest: nmbd %s, %s packages, each in a signed list or of the archive, none of the removed ones\n' "$version" "$(wc -l <"$man")"
}

# check_dropbear (K4): the staged key type must be one the built image's own dropbear verifies,
# read from the binary of the root file system the build made, so the rule of ipktool pubkey
# cannot drift away from the image (an ECDSA key on a dropbear without ECC is a lock-out).
check_dropbear() {
	local -a bins
	mapfile -t bins < <(find "$copy/build_dir" -type f -path '*/root-*/usr/sbin/dropbear')
	[ "${#bins[@]}" -eq 1 ] || die "expected one dropbear in the built root file system, found ${#bins[@]}"
	[ "$(tr '\0' '\n' <"${bins[0]}" | grep -a -cxF -e "$keytype" || true)" -ge 1 ] ||
		die "the image's dropbear does not verify $keytype keys: this image would lock its owner out"
	printf 'dropbear of the image verifies %s keys\n' "$keytype"
}

# publish: only now, after every check, the images, the manifest and the scanned log reach --out.
publish() {
	local f
	for f in "$stage/out"/*"$PROFILE"*-squashfs-sysupgrade.bin "$stage/out"/*"$PROFILE"*-squashfs-factory.bin "$man"; do
		mv -f -- "$f" "$out/"
	done
	cp -- "$stage/build.log" "$out/build.log"
	rm -f -- "$out/build-failed.log"
	printf 'images in %s (they hold the ssh key: delete them after flashing)\n' "$out"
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
	unpack_ib
	stage_files
	run_make
	feed_lists
	check_images
	check_manifest
	check_dropbear
	publish
}

main "$@"
