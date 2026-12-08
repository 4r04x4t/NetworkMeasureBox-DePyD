#!/usr/bin/env bash
# The NMB image recipe for the TP-Link TL-WR1043ND v1 on OpenWrt 22.03.7 ath79 (brief RT-1043a3
# sections 6.2, 6.4, 9; package RT-1043a3-3). The only route by which nmbd reaches a router.
# Owner-run, outside the gate (the gate runs imagebuilder-selftest.sh against a fake make).
#
# Usage: tools/router/imagebuilder.sh IMAGEBUILDER_DIR IPK_DIR --pub PUBLICKEY
#            --ib-archive ARCHIVE --ib-sha256 HEX --out DIR [--ssh-key FILE] [--offline]
#            [--login-identity FILE] [--no-login-test] [--public-login] [--update-lock]
#   IMAGEBUILDER_DIR  a folder whose dl/ is the package cache of earlier runs (an unpacked
#                     ImageBuilder that was used before, or any folder with a dl/); read only,
#                     never built from: the build tree is unpacked from --ib-archive on every
#                     run (K1b). Nothing else of this folder is read.
#   IPK_DIR           exactly one nmbd_*.ipk with its .manifest and .manifest.sig (NMB signature)
#   --pub             the NMB usign public key the manifest signature is checked with
#   --ib-archive/--ib-sha256  the ImageBuilder archive and the SHA-256 recorded when it was fetched
#   --out             0700 folder outside the worktree for the images (they hold the ssh key, K1c);
#                     empty, or holding one complete set of an earlier run, which is replaced as
#                     a whole; locked for the run: a second run into it ends with exit 2
#                     (imagebuilder-out.sh). The set: two images, the manifest, build.log,
#                     LOGIN-TEST ("LOGIN-TEST: passed (steps 1-4)", "passed (real login)" or
#                     "skipped"), SHA256SUMS over these five, and COMPLETE
#   --ssh-key         the owner's ssh PUBLIC key (default ~/.ssh/id_ed25519.pub, owner decision
#                     2026-11-19); read only by `ipktool pubkey`, never printed, never in argv.
#                     Only ssh-ed25519 and ssh-rsa of 3072 to 8192 bits: the image's dropbear
#                     verifies no other type and loads no longer RSA key
#   --offline         run make image without a network (user + network namespace): a package
#                     missing from the dl/ cache then fails the build
#   --login-identity  the owner's PRIVATE key file, given to the login test (key-login-test.sh),
#                     where ssh alone reads it: a real login into the built image's dropbear
#   --no-login-test   skip the login test, which is on by default (key-login-test.sh says what it
#                     proves): the images then carry no proof that their dropbear takes the key;
#                     the set's file LOGIN-TEST says "skipped", and a WARNING is the run's last line
#   --public-login    the public image (owner decision 2026-12-08): it logs in like stock OpenWrt
#                     22.03.7, root without a password until the owner sets one, password login
#                     on, no key built in (image-public over image-files, /etc/nmb/login-mode
#                     "public", which the boot guard reads). Excludes --ssh-key and
#                     --login-identity; the login test is not run, LOGIN-TEST says "skipped (public)"
#   --mirror URL      fetch the feed lists and packages from URL (https://, host and path only)
#                     instead of https://downloads.openwrt.org, e.g. https://archive.openwrt.org
#                     when the main server answers 503; the lists' signatures (keys of the
#                     archive) and the lock are checked as always, so a mirror cannot change them
#   --update-lock     write a new image-packages.lock into --out (which must be empty) instead of
#                     an image set, for review (imagebuilder-lock.sh); never done by a normal run
# Environment: NMB_IPKTOOL (ipktool binary; default: built from this tree into the staging folder).
# Output: the key's type and fingerprint, the images' names, SHA-256 and overlay room. Exit 0 ok,
# 1 a check failed, 2 usage. The images are unsigned; signing and flashing are owner steps.
#
# What is trusted, and how each input is tied to it:
#   the archive        its SHA-256 (--ib-sha256); the staged copy is hashed and then unpacked
#   the nmbd package   NMB's signature on its manifest; the staged copy is checked and built from;
#                      its usr/sbin/nmbd must pass the memory budget of the router (ipktool memsize)
#   every other package image-packages.lock: its exact version and the SHA-256 of its .ipk. Also,
#                      as before: the feed lists in dl/ are checked against their signatures with
#                      the keys of the unpacked archive, every installed package and version must
#                      be in those lists (or be a package the archive itself holds, or the
#                      verified nmbd), and each cached .ipk must have the listed SHA-256
#   the ssh key        the built image's own dropbear is asked (key-login-test.sh); none with
#                      --public-login, whose built root must then hold no authorized_keys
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
readonly IMAGE_PUBLIC="$HERE/image-public"
readonly PUBLIC_ROOT='root:::0:99999:7:::'
readonly LOGIN_TEST="$HERE/key-login-test.sh"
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
	# Wi-Fi: WPA2 station uplink and (RTUI3) the web page's access point and guest network;
	# wpad-mini: WPA2-PSK only, its own crypto, no wolfSSL (22.03.7 has no mbedTLS wpad)
	wpad-mini
	# RTUI3, the web page's router settings: dnsmasq for the LAN and guest DHCP server (off until
	# the page switches it on, 92-nmb-rcfg). ppp (PPPoE) does not fit: with it the overlay room is
	# 983,040 B, below OVERLAY_MIN (measured 2026-12-08)
	dnsmasq
	# USB host (default set of the profile) for storage and tethering
	kmod-usb2 kmod-usb-ledtrig-usbport
	# USB storage, FAT only (the stick stays readable on Windows) and fsck.fat for the dirty stick
	kmod-usb-storage kmod-fs-vfat kmod-nls-cp437 kmod-nls-iso8859-1 kmod-nls-utf8 dosfstools
	# USB tethering uplink: RNDIS, CDC-Ether, CDC-NCM only
	kmod-usb-net-rndis kmod-usb-net-cdc-ether kmod-usb-net-cdc-ncm
	# HTTPS for nmb-geo's country lookup (RTGAPS; the fetch broker is gone, RTFIX3): uclient-fetch
	# with mbedTLS (188 KB squashfs against wolfSSL's 405 KB); nmbd itself links no TLS
	uclient-fetch libustream-mbedtls20201210
	# WireGuard (RTHTTPS step 4): the kernel module and wg, about 100 KB of ipk with its deps
	kmod-wireguard wireguard-tools
)
REMOVE=(
	# nmbd installs its own seccomp filter (RT-1043a3 B2)
	procd-seccomp
	# NMB's own CLI only; no web server of another project (not in the 22.03.7 default set)
	luci uhttpd
	# nothing is installed on the device; updates are whole images; TLS is mbedTLS only
	opkg libustream-wolfssl
	# the CA store is /etc/nmb/ca.pem, the roots of the allowed hosts only (ca-trim.sh)
	ca-bundle
	# no RA/DHCPv6 server role
	odhcpd-ipv6only
	# PPPoE: does not fit the overlay rule (RTUI3); the page's PPPoE answers not_installed
	ppp ppp-mod-pppoe
	# replaced by wpad-mini (no wolfSSL)
	wpad-basic-wolfssl
	# NMB never touches the bootloader
	uboot-envtools
)

die() {
	printf 'imagebuilder: %s\n' "$1" >&2
	exit "${2:-1}"
}
usage() { die "usage: imagebuilder.sh IB_DIR IPK_DIR --pub KEY --ib-archive FILE --ib-sha256 HEX --out DIR [--ssh-key FILE] [--offline] [--login-identity FILE] [--no-login-test] [--public-login] [--update-lock] [--mirror URL]" 2; }

# inside DIR PARENT: true when DIR is PARENT or lies below it (both resolved).
inside() {
	case "$(realpath -m -- "$1")/" in
	"$(realpath -m -- "$2")"/*) return 0 ;;
	esac
	return 1
}

sha256_of() {
	local sum
	sum=$(sha256sum -- "$1") || return 1
	printf '%s\n' "${sum%% *}"
}

# shellcheck source=tools/router/imagebuilder-out.sh
. "$HERE/imagebuilder-out.sh"
# shellcheck source=tools/router/imagebuilder-lock.sh
. "$HERE/imagebuilder-lock.sh"

parse_args() {
	[ "$#" -ge 2 ] || usage
	ib=$1 ipkdir=$2
	shift 2
	pub='' archive='' ibsum='' out='' sshkey="$HOME/.ssh/id_ed25519.pub" offline=0
	login_test=1 login_identity='' update_lock=0 mirror='' public=0 sshkey_given=0
	while [ "$#" -gt 0 ]; do
		case "$1" in
		--pub | --ib-archive | --ib-sha256 | --out | --ssh-key | --login-identity | --mirror)
			if [ "$#" -lt 2 ] || [ -z "$2" ]; then usage; fi
			case "$1" in
			--pub) pub=$2 ;;
			--ib-archive) archive=$2 ;;
			--ib-sha256) ibsum=$2 ;;
			--out) out=$2 ;;
			--ssh-key) sshkey=$2 sshkey_given=1 ;;
			--login-identity) login_identity=$2 ;;
			--mirror) mirror=$2 ;;
			esac
			shift 2
			;;
		--offline) offline=1; shift ;;
		--no-login-test) login_test=0; shift ;;
		--public-login) public=1; shift ;;
		--update-lock) update_lock=1; shift ;;
		*) usage ;;
		esac
	done
	if [ -z "$pub" ] || [ -z "$archive" ] || [ -z "$out" ]; then usage; fi
	[ -z "$login_identity" ] || [ "$login_test" -eq 1 ] || die '--login-identity and --no-login-test exclude each other' 2
	if [ "$public" -eq 1 ] && { [ "$sshkey_given" -eq 1 ] || [ -n "$login_identity" ]; }; then
		die '--public-login excludes --ssh-key and --login-identity' 2
	fi
	[ -z "$login_identity" ] || [ -f "$login_identity" ] || die '--login-identity is not a file' 2
	[ -z "$mirror" ] || [[ "$mirror" =~ ^https://[a-z0-9.-]+(/[A-Za-z0-9._/-]*)?$ ]] || die '--mirror must be https://HOST[/PATH]' 2
	[[ "$ibsum" =~ ^[0-9a-f]{64}$ ]] || die '--ib-sha256 must be 64 lower-case hex digits' 2
	[ -d "$ib" ] || die "$ib is not a folder" 2
	[ "${NMB_IB_PROFILE:-minimal}" = minimal ] || die 'the recipe builds the minimal NMB image only (NMB_IB_PROFILE)' 2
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
	# RT-1043b2a: the nmbd of this very package, not the one a build step once measured. A
	# package made before router:mem existed (a 33 MB writable segment) must not reach an image.
	"$IPKTOOL" memsize -ipk "$ipk" >/dev/null || die 'the nmbd of the package needs more memory at start than the router has (ipktool memsize)'
	ipksum=$(sed -n 's/^sha256 //p' -- "$ipk.manifest")
	[[ "$ipksum" =~ ^[0-9a-f]{64}$ ]] || die 'the manifest has no sha256 line'
	cp -- "$archive" "$stage/ib.archive" || die "cannot read $archive"
	[ "$(sha256_of "$stage/ib.archive")" = "$ibsum" ] || die 'ImageBuilder archive SHA-256 differs from the recorded value'
	version=${ipk##*/nmbd_}
	version=${version%_mips_24kc.ipk}
	[[ "$version" =~ $VERSION_RE ]] || die "unexpected package version in $ipk"
	printf 'input: %s (signature, manifest and memory budget of its nmbd checked), ImageBuilder archive checked\n' "${ipk##*/}"
}

# unpack_ib (K1b): the build tree is the checked archive, unpacked for this run only. Its keys
# and the packages it holds itself (libc, kernel: lock_local) are recorded before make runs;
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
	lock_local
	if [ -n "$mirror" ]; then
		sed -i "s#https://downloads.openwrt.org#${mirror%/}#" "$copy/repositories.conf" || die 'repositories.conf not rewritten'
	fi
	mkdir -p -- "$copy/packages" "$copy/dl"
	find "$copy/packages" "$copy/dl" -mindepth 1 -delete
	cp -- "$ipk" "$copy/packages/"
	[ "$(sha256_of "$copy/packages/${ipk##*/}")" = "$ipksum" ] || die 'the copied nmbd package differs from the verified one'
	[ ! -d "$ib/dl" ] || find "$ib/dl" -maxdepth 1 -type f \( -name '*.ipk' -o -name 'openwrt_*' \) -exec cp -t "$copy/dl" -- {} +
}

# stage_key (K1, K4, K5): the owner's key into etc/dropbear/authorized_keys, its body into
# $stage/body for the log scan.
stage_key() {
	local f=$1 fp
	fp=$("$IPKTOOL" pubkey -in "$sshkey" -out "$f/etc/dropbear/authorized_keys" -body "$stage/body") ||
		die 'the ssh key file was refused (one public key line, ssh-ed25519 or ssh-rsa of 3072 to 8192 bits, is needed)'
	keytype=${fp%% *}
	case "$keytype" in
	ssh-ed25519 | ssh-rsa) ;;
	*) die 'unexpected key type from ipktool pubkey' ;;
	esac
	printf 'ssh key: %s\n' "$fp"
	chmod 0600 -- "$f/etc/dropbear/authorized_keys"
}

# stage_public FILES (--public-login): no key, root's password empty as in stock 22.03.7, the
# public dropbear settings, failsafe text and login-mode marker over image-files. The body file
# stays empty: the log scan then matches nothing.
stage_public() {
	local f=$1
	cp -a -- "$IMAGE_PUBLIC/." "$f"
	sed -i "1s/^root:.*/$PUBLIC_ROOT/" -- "$f/etc/shadow"
	[ "$(head -n 1 -- "$f/etc/shadow")" = "$PUBLIC_ROOT" ] || die 'etc/shadow has no root line first'
	: >"$stage/body"
	chmod 0644 -- "$f/etc/nmb/login-mode"
	keytype=''
	printf 'login: public (root without a password, password login on, no key)\n'
}

# stage_files (K1, K4, K5, 9.4): image-files plus the key (or the public login), the release
# file and the mount point.
stage_files() {
	local f="$stage/files"
	cp -a -- "$IMAGE_FILES/." "$f"
	mkdir -m 0700 -- "$f/etc/dropbear"
	if [ "$public" -eq 1 ]; then stage_public "$f"; else stage_key "$f"; fi
	chmod 0600 -- "$f/etc/shadow"
	chmod 0755 -- "$f/usr/libexec/nmb-data-worker" "$f/usr/libexec/nmb-ssh-guard" "$f/etc/init.d/nmb-guard" \
		"$f/usr/libexec/nmb-ramdata" "$f/etc/init.d/nmb-ramdata" "$f/usr/libexec/nmb-geo" "$f/etc/init.d/nmb-geo" \
		"$f/usr/libexec/nmb-rcfg" "$f/etc/init.d/nmb-rcfg"
	chmod 0644 -- "$f/etc/nmb/ca.pem" "$f/etc/nmb/rtimg.pub"
	chmod 0755 -- "$f/usr/sbin/nmb-wifi" "$f/usr/sbin/nmb-guest-probe" "$f/usr/sbin/nmb-speedtest" "$f/usr/sbin/nmb"
	chmod 0644 -- "$f/etc/hotplug.d/net/50-nmb-mob" "$f/usr/libexec/nmb-wifi-state" "$f/usr/libexec/nmb-rcfg-areas" "$f/usr/libexec/nmb-rcfg-fw"
	mkdir -m 0755 -- "$f/mnt" "$f/mnt/nmb-data"
	local commit=${version##*.g}
	[[ "$commit" =~ ^[0-9a-f]{12}$ ]] || commit=''
	{
		printf "NMB_VERSION='%s'\n" "$version"
		[ -z "$commit" ] || printf "NMB_COMMIT='%s'\n" "$commit"
		printf "NMB_BUILD_TIME='%s'\n" "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf "NMB_BASE='%s'\nNMB_BOARD='%s'\n" "$NMB_BASE" "$NMB_BOARD"
	} >"$f/etc/nmb_release"
	chmod 0644 -- "$f/etc/config/nmb" "$f/etc/nmb_release" "$f/etc/banner" "$f/etc/banner.failsafe" "$f/etc/banner.ssh"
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
		cp -- "$log" "$out/$FAILED_LOG"
		die "make image failed with exit $rc; log: $out/$FAILED_LOG"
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
# feed package has the SHA-256 its signed list states (the files are hashed here; feed.rows keeps
# name, version and that SHA-256 for the lock).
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
	awk -v dl="$copy/dl" -v OFS='\t' '
		function flush() { if (f != "" && s != "" && ((p " - " v) in want) && f !~ /\//) print p, v, s, dl "/" f; p = v = f = s = "" }
		NR == FNR { want[$0] = 1; next }
		/^Package: / { flush(); p = $2 }
		/^Version: / { v = $2 }
		/^Filename: / { f = $2 }
		/^SHA256sum: / { s = $2 }
		END { flush() }' "$man" "$stage/lists"/* | LC_ALL=C sort -u >"$stage/feed.files"
	[ "$(wc -l <"$stage/feed.files")" -eq "$need" ] || die 'an installed package has no entry with a file and SHA-256 in the signed lists'
	awk -F'\t' '{ print $3 "  " $4 }' "$stage/feed.files" >"$stage/dl.sums"
	sha256sum --check --quiet --strict -- "$stage/dl.sums" >/dev/null 2>&1 || die 'a cached package differs from the SHA-256 in its signed list'
	cut -f1-3 -- "$stage/feed.files" >"$stage/feed.rows"
	printf 'manifest: nmbd %s, %s packages, each in a signed list or of the archive, none of the removed ones\n' "$version" "$(wc -l <"$man")"
}

# check_dropbear (K4): the staged key type must be one the built image's own dropbear verifies,
# read from the binary of the root file system the build made, so the rule of ipktool pubkey
# cannot drift away from the image (an ECDSA key on a dropbear without ECC is a lock-out).
check_dropbear() {
	local -a bins
	mapfile -t bins < <(find "$copy/build_dir" -type f -path '*/root-*/usr/sbin/dropbear')
	[ "${#bins[@]}" -eq 1 ] || die "expected one dropbear in the built root file system, found ${#bins[@]}"
	rootfs=${bins[0]%/usr/sbin/dropbear}
	[ "$public" -eq 0 ] || return 0
	[ "$(tr '\0' '\n' <"${bins[0]}" | grep -a -cxF -e "$keytype" || true)" -ge 1 ] ||
		die "the image's dropbear does not verify $keytype keys: this image would lock its owner out"
	printf 'dropbear of the image verifies %s keys\n' "$keytype"
}

# login_check (re-check finding 1): reading a type string proves no login. The built root file
# system must hold exactly the staged key file, and its own dropbear must accept and load that
# key (key-login-test.sh; with --login-identity a real login). Skipped only by --no-login-test.
login_check() {
	if [ "$public" -eq 1 ]; then
		if [ -e "$rootfs/etc/dropbear/authorized_keys" ] || [ -L "$rootfs/etc/dropbear/authorized_keys" ]; then
			die 'the built root file system of the public image holds an authorized_keys'
		fi
		login_result='skipped (public)'
		return 0
	fi
	cmp -s -- "$stage/files/etc/dropbear/authorized_keys" "$rootfs/etc/dropbear/authorized_keys" ||
		die 'the built root file system does not hold the staged authorized_keys'
	login_result=skipped
	[ "$login_test" -eq 1 ] || return 0
	"$LOGIN_TEST" --rootfs "$rootfs" --ipktool "$IPKTOOL" ${login_identity:+--identity "$login_identity"} ||
		die 'the login test failed: this image would lock its owner out; nothing was written to --out'
	login_result='passed (steps 1-4)'
	[ -z "$login_identity" ] || login_result='passed (real login)'
}

# no_login_warning: the last line of a run with --no-login-test (the set says it too: LOGIN-TEST).
no_login_warning() {
	[ "$login_test" -eq 1 ] || [ "$public" -eq 1 ] || printf 'WARNING: --no-login-test: nothing has shown that the dropbear of this image takes the key\n'
}

main() {
	parse_args "$@"
	out_folder
	[ "$update_lock" -eq 0 ] || [ "${#old_set[@]}" -eq 0 ] || die '--update-lock needs an empty --out' 2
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
	login_check
	if [ "$update_lock" -eq 1 ]; then
		write_lock
		no_login_warning
		return 0
	fi
	check_lock
	publish
	no_login_warning
}

main "$@"
