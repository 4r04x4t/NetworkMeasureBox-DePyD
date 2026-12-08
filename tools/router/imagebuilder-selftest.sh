#!/usr/bin/env bash
# shellcheck disable=SC2015 # "check && pass || fail": pass is a printf and never fails
# Self-test of the NMB image recipe tools/router/imagebuilder.sh (brief RT-1043a3 6.2, 9.1, 9.4,
# 9.5.1; package RT-1043a3-3) against a fake ImageBuilder archive, a fake package cache with a
# signed feed list and a fake make, with throw-away keys made at test time in a temporary folder
# (ssh key pairs by ssh-keygen, usign pairs by openssl); no real key, no network, no real
# ImageBuilder. The recipe runs from a copy in that folder (its lock file is made there by
# --update-lock, its login test is a recording stand-in) with its own HOME and TMPDIR. Every case
# prints PASS or FAIL. Nothing here depends on the clock: what a run wrote is found by comparing
# two listings with SHA-256, not by file times.
# Cases here: the lock's first making, good run (staged files, modes, login, identity, package
# list, build tree from the archive, packages/ and dl/ contents, images through the staging
# folder, the complete set in --out, ib-clean), key-not-in-log/argv/tree, staging-removed, the
# input refusals of 6.2 (with the memory budget of the package's nmbd, RT-1043b2a), the key refusals of K4 with real RSA keys of 2048 to 8192 bits, the
# xtrace refusals of K3, every check after the build (each leaves no image in --out).
# Cases in imagebuilder-cases.sh: --out and publishing (full disk, signals, older sets), the lock
# (replayed and changed feed lists), the login test, stale staging folders, and the planted
# recipes that the cases must catch. Cases in imagebuilder-publish-cases.sh (third check): the
# publish rules under SIGKILL and SIGTERM at each stage, the copy check, the lock on --out, and
# what the set says about the login test.
# Usage: tools/router/imagebuilder-selftest.sh IPKTOOL
# Exit: 0 every case passed, 1 a case failed, 2 usage or environment.
set -euo pipefail

[ "$#" -eq 1 ] && [ -x "$1" ] || { echo 'usage: imagebuilder-selftest.sh IPKTOOL' >&2; exit 2; }
IPKTOOL_REAL=$(realpath -- "$1")
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
TREE=$(git -C "$HERE" rev-parse --show-toplevel)
TSV="$HERE/image-packages.tsv"
readonly IPKTOOL_REAL HERE TREE TSV
unshare --map-auto --map-root-user true 2>/dev/null || { echo 'unshare --map-auto (subuid range) is needed' >&2; exit 2; }
# never in the image (A3-R43, A3-R35): LTE modem modes, iPhone tethering, USB serial and
# Ethernet adapters, the automounter, WireGuard (later)
readonly NOT_IN_IMAGE='block-mount uqmi umbim kmod-usb-net-qmi-wwan kmod-usb-net-cdc-mbim usb-modeswitch kmod-usb-net-ipheth usbmuxd kmod-usb-serial kmod-usb-acm kmod-usb-net-asix kmod-usb-net-rtl8152'
readonly SET_FILES='COMPLETE LOGIN-TEST SHA256SUMS build.log openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-factory.bin openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1.manifest'

T=$(mktemp -d)
RECIPE="$T/rt/tools/router/imagebuilder.sh"
readonly T RECIPE
cleanup() {
	chmod -R u+w -- "$T" 2>/dev/null || true
	rm -rf -- "$T"
}
trap cleanup EXIT

failed=0
pass() { printf 'PASS %s\n' "$1"; }
fail() {
	printf 'FAIL %s: %s\n' "$1" "$2"
	failed=1
}

# shellcheck source=tools/router/imagebuilder-fakes.sh
. "$HERE/imagebuilder-fakes.sh"
# shellcheck source=tools/router/imagebuilder-cases.sh
. "$HERE/imagebuilder-cases.sh"
# shellcheck source=tools/router/imagebuilder-publish-cases.sh
. "$HERE/imagebuilder-publish-cases.sh"

# setup: archive, cache, the signed .ipk, the ssh test keys, the recipe copy, fake tools.
setup() {
	local b
	mkdir -p -- "$T/ipk" "$T/keys" "$T/bin" "$T/tmp" "$T/home"
	usign_pair "$T/keys" nmb
	usign_pair "$T/keys" other
	usign_pair "$T/keys" feed
	fake_archive
	fake_cache
	recipe_copy
	ipk="$T/ipk/nmbd_0.0.0~20261119083000.g6c21c6fc4bc7_mips_24kc.ipk"
	fake_ipks '0.0.0~20261119083000.g6c21c6fc4bc7'
	use_ipk plain
	ssh-keygen -q -t ed25519 -N '' -C 'someone@somehost' -f "$T/keys/ssh"
	cut -d' ' -f2 <"$T/keys/ssh.pub" >"$T/keys/body"
	ssh-keygen -q -t ed25519 -N '' -C '' -f "$T/keys/priv"
	# real RSA keys at and around the limits (8192 bits takes ssh-keygen up to some minutes)
	for b in 2048 3072 4096 8192; do
		ssh-keygen -q -t rsa -b "$b" -N '' -C '' -f "$T/keys/rsa$b"
	done
	ssh-keygen -q -t ecdsa -b 256 -N '' -C '' -f "$T/keys/ecdsa"
	ssh-keygen -q -t dsa -N '' -f "$T/keys/dss" 2>/dev/null || printf 'ssh-dss AAAAB3NzaC1kc3MAAAA= x\n' >"$T/keys/dss.pub"
	fake_tools
	find "$T/ib" "$T/src" -printf '%p %s %T@ %m\n' | sort >"$T/ib.list"
}

# recipe [ENV=VALUE...] -- ARGS...: runs the recipe with the fakes; output in $T/run.out, rc in rc.
recipe() {
	local -a envs=()
	while [ "$1" != -- ]; do envs+=("$1"); shift; done
	shift
	rc=0
	env PATH="$T/bin:$PATH" FAKE_DIR="$T" TMPDIR="$T/tmp" HOME="$T/home" NMB_IPKTOOL="$T/bin/ipktool" "${envs[@]}" \
		"$@" >"$T/run.out" 2>&1 || rc=$?
}

# std_args OUT: the standard argument list.
std_args() {
	printf '%s\n' "$T/ib" "$T/ipk" --pub "$T/keys/nmb.pub" --ib-archive "$T/ib.tar" --ib-sha256 "$ibsum" \
		--out "$1" --ssh-key "$T/keys/ssh.pub"
}

# args_for OUT: the standard arguments in the array a; cur_out is the folder this run writes to
# (what refused looks into).
args_for() {
	mapfile -t a < <(std_args "$1")
	cur_out=$1
}

run_std() {
	local out=$1
	shift
	args_for "$out"
	recipe "$@" -- "$RECIPE" "${a[@]}"
}

no_body() { ! /usr/bin/grep -rqF -f "$T/keys/body" -- "$@" 2>/dev/null; }
staging_left() { [ -n "$(find "$T/tmp" -maxdepth 1 -name 'nmb-ib-stage.*')" ]; }
# images_in DIR...: anything of an image set, whole or half
images_in() { find "$@" \( -name '*.bin' -o -name '*.manifest' -o -name COMPLETE -o -name SHA256SUMS -o -name '.incoming.*' \) 2>/dev/null; }
names_in() { find "$1" -mindepth 1 -maxdepth 1 -printf '%f\n' | LC_ALL=C sort | paste -sd' ' -; }

# snapshot FILE OUT: every path the recipe could reach outside OUT (its HOME, its TMPDIR, the
# cache folder, the archive's source, the input folders, its own tree) with type and, for files,
# SHA-256. Two snapshots are equal when the run between them left nothing and changed nothing
# (9.5.1 ib-clean (b)); no file time is read. The fakes' records and the planted recipes are not
# the recipe's writes.
snapshot() {
	{
		find "$T" \( -path "$2" -o -path "$T/seen" -o -path "$T/plant-*" -o -name 'snap.*' \) -prune -o \
			! -name 'make.*' ! -name packages.seen ! -name argv.log ! -name run.out -printf '%y %p\n'
		find "$T" \( -path "$2" -o -path "$T/seen" -o -path "$T/plant-*" -o -name 'snap.*' \) -prune -o \
			-type f ! -name 'make.*' ! -name packages.seen ! -name argv.log ! -name run.out -exec sha256sum -- {} +
	} | LC_ALL=C sort >"$1"
}

# stray: what the last run left or changed outside --out (the lines of the two snapshots that differ).
stray() { LC_ALL=C comm -3 -- "$T/snap.before" "$T/snap.after" | tr -d '\t'; }

case_good() {
	rm -f -- "$T/argv.log"
	snapshot "$T/snap.before" "$T/out1"
	run_std "$T/out1"
	[ "$rc" -eq 0 ] || { fail good-run "rc $rc: $(cat "$T/run.out")"; return; }
	snapshot "$T/snap.after" "$T/out1"
	pass good-run
	local s="$T/seen"
	[ "$(cat "$s/etc/dropbear/authorized_keys")" = "$(cut -d' ' -f1,2 <"$T/keys/ssh.pub")" ] &&
		pass comment-dropped || fail comment-dropped 'staged key is not TYPE BODY of the test key'
	[ "$(stat -c %a "$s/etc/dropbear/authorized_keys") $(stat -c %a "$s/etc/dropbear")" = '600 700' ] &&
		/usr/bin/grep -qx "	option PasswordAuth 'off'" "$s/etc/config/dropbear" &&
		/usr/bin/grep -qx "	option RootPasswordAuth 'off'" "$s/etc/config/dropbear" &&
		! /usr/bin/grep -q "'on'" "$s/etc/config/dropbear" &&
		pass mode-and-login || fail mode-and-login 'modes or dropbear password options wrong'
	identity_checks "$s"
	no_body "$T/run.out" "$T/out1/build.log" && pass key-not-in-log || fail key-not-in-log 'key body in output'
	no_body "$T/argv.log" "$T/make.argv" "$T/make.login" && pass key-not-in-argv || fail key-not-in-argv 'key body in an argv'
	no_body "$TREE/tools" "$TREE/docs" "$T/rt" && pass key-not-in-tree || fail key-not-in-tree 'key body in the worktree'
	staging_left && fail staging-removed 'staging left after a normal run' || pass staging-removed-exit
	package_checks
	build_tree_checks
	ib_clean
}

identity_checks() {
	local s=$1 bad='' f
	/usr/bin/grep -qx "NMB_VERSION='0.0.0~20261119083000.g6c21c6fc4bc7'" "$s/etc/nmb_release" || bad+=' nmb_release-version'
	/usr/bin/grep -qx "NMB_COMMIT='6c21c6fc4bc7'" "$s/etc/nmb_release" || bad+=' nmb_release-commit'
	/usr/bin/grep -qx "NMB_BOARD='tplink,tl-wr1043nd-v1'" "$s/etc/nmb_release" || bad+=' board'
	/usr/bin/grep -qF '0.0.0~20261119083000.g6c21c6fc4bc7' "$s/etc/banner" || bad+=' banner'
	/usr/bin/grep -qF 'NetworkMeasureBox' "$s/etc/banner.failsafe" || bad+=' banner.failsafe'
	# failsafe tells the truth about this unit (owner's probe 2026-11-20): its ssh needs the
	# built-in key, no password works, a serial console is the only other way back (no word of a
	# bootloader recovery), and an image is copied in with scp -O (the image has no sftp server)
	/usr/bin/grep -q 'takes only the ssh key built into' "$s/etc/banner.failsafe" &&
		/usr/bin/grep -q 'no password works: root has none' "$s/etc/banner.failsafe" &&
		/usr/bin/grep -q 'serial console' "$s/etc/banner.failsafe" && /usr/bin/grep -q 'scp -O' "$s/etc/banner.failsafe" &&
		/usr/bin/grep -q 'LAN ports 1-4' "$s/etc/banner.failsafe" &&
		! /usr/bin/grep -qiE 'tftp|passwd|password login is off' "$s/etc/banner.failsafe" || bad+=' failsafe-text'
	! /usr/bin/grep -rqi 'tftp' "$s/etc" || bad+=' tftp-named-in-the-image'
	# before the login only the product name: no digit, so no version of NMB or of the base
	[ "$(cat "$s/etc/banner.ssh")" = ' NetworkMeasureBox' ] &&
		/usr/bin/grep -qx "	option BannerFile '/etc/banner.ssh'" "$s/etc/config/dropbear" || bad+=' pre-login-banner'
	/usr/bin/grep -qx "set system.@system\[0\].hostname='nmb'" "$s/etc/uci-defaults/90-nmb-identity" || bad+=' hostname'
	/usr/bin/grep -qx "set network.lan.proto='dhcp'" "$s/etc/uci-defaults/90-nmb-identity" || bad+=' lan-dhcp'
	[ "$(head -n 1 "$s/etc/shadow")" = 'root:*:0:0:99999:7:::' ] || bad+=' root-locked'
	[ "$(stat -c %a "$s/etc/shadow")" = 600 ] || bad+=' shadow-mode'
	[ "$(stat -c %a "$s/mnt/nmb-data")" = 755 ] || bad+=' mount-point'
	/usr/bin/grep -qx "set wireless.nmb_uplink.mode='sta'" "$s/etc/hotplug.d/ieee80211/20-nmb-wifi-sta" &&
		/usr/bin/grep -qxF "	nmb_b=\"\${nmb_b}set wireless.\$nmb_radio.disabled='1'" "$s/etc/hotplug.d/ieee80211/20-nmb-wifi-sta" &&
		! /usr/bin/grep -qE "\.(ssid|key)=" "$s/etc/hotplug.d/ieee80211/20-nmb-wifi-sta" || bad+=' wifi-sta'
	for f in openwrt_release os-release; do
		[ ! -e "$s/etc/$f" ] || bad+=" $f-shipped"
		! /usr/bin/grep -qE "etc/$f" "$HERE"/imagebuilder*.sh || bad+=" recipe-writes-$f"
	done
	[ -z "$bad" ] && pass identity || fail identity "$bad"
	staged_root "$s"
}

# staged_root DIR (brief RT-1043u U-R31, 6.4): the staged root holds exactly the paths of
# staged-root.want, each of its type; nothing under lib/preinit, no dropbear program, the guard,
# its init script, the data worker and nmb-wifi 0755, the tethering hook and nmb-wifi-state 0644.
# Failsafe runs from the image's own files alone, so the allow list keeps this package out of it.
staged_root() {
	local bad
	bad=$(staged_root_bad "$1")
	[ -z "$bad" ] && pass staged-root || fail staged-root "$bad"
}
# staged_root_bad DIR [WANT]: what differs from WANT (the text of staged-root.want), or nothing
staged_root_bad() {
	local s=$1 want=${2:-$(cat -- "$HERE/staged-root.want")} got bad=''
	want=$(printf '%s\n' "$want" | LC_ALL=C sort)
	got=$(find "$s" -mindepth 1 -printf '%P %y\n' | LC_ALL=C sort)
	[ "$got" = "$want" ] ||
		bad+=" paths($(diff <(printf '%s\n' "$want") <(printf '%s\n' "$got") | sed -n 's/^[<>] //p' | paste -sd, -))"
	[ "$(stat -c %a "$s/usr/libexec/nmb-ssh-guard" "$s/etc/init.d/nmb-guard" "$s/usr/libexec/nmb-data-worker" "$s/etc/hotplug.d/net/50-nmb-mob" "$s/usr/sbin/nmb-wifi" "$s/usr/libexec/nmb-wifi-state" 2>/dev/null | paste -sd' ' -)" = '755 755 755 644 755 644' ] || bad+=' modes'
	printf '%s' "$bad"
}

# package_checks (A3-R35, A3-R43): PACKAGES= of the fake make equals the table; nothing of the
# not-in-image list is added.
package_checks() {
	local want got p
	want=$(awk -F'\t' '!/^#/ && $2 == "add" { print $1 } !/^#/ && $2 == "remove" { print "-" $1 }' "$TSV" | sort)
	got=$(sed -n 's/^PACKAGES=//p' "$T/make.argv" | tr ' ' '\n' | sed '/^$/d' | sort)
	[ "$want" = "$got" ] && pass package-list || fail package-list "make PACKAGES differs from image-packages.tsv"
	awk -F'\t' '!/^#/ && ($3 == "" || ($2 != "add" && $2 != "remove")) { exit 1 }' "$TSV" &&
		pass package-reasons || fail package-reasons 'a row without a decision or reason'
	for p in $NOT_IN_IMAGE; do
		if printf '%s\n' "$got" | /usr/bin/grep -qx -- "$p"; then
			fail not-in-image "$p is added"
			return
		fi
	done
	pass not-in-image
}

# build_tree_checks: the build ran in the tree unpacked from the archive inside the staging folder
# (not in IMAGEBUILDER_DIR); its packages/ held the verified nmbd and nothing else; its dl/ held
# the cache's plain files only; the images were built into the staging folder and reached --out
# as one complete set.
build_tree_checks() {
	local dir bin
	dir=$(cat "$T/make.dir")
	bin=$(sed -n 's/^BIN_DIR=//p' "$T/make.argv")
	case "$dir" in
	"$T"/tmp/nmb-ib-stage.*/unpack/fake-ib) pass build-from-archive ;;
	*) fail build-from-archive "make ran in $dir" ;;
	esac
	[ "$(cat "$T/packages.seen")" = "${ipk##*/} f" ] && pass packages-folder-emptied ||
		fail packages-folder-emptied "packages/ held: $(tr '\n' ';' <"$T/packages.seen")"
	scn_cache_types '' && pass cache-plain-files-only || fail cache-plain-files-only "dl/ held: $(tr '\n' ';' <"$T/make.dl")"
	# the real ImageBuilder refuses to build with another umask; the tree is unpacked the same way
	[ "$(cat "$T/make.umask")" = 0022 ] && [ "$(stat -c %a "$T/make.tree.mode")" = 644 ] && pass make-umask-022 ||
		fail make-umask-022 "make ran with umask $(cat "$T/make.umask"), the tree's Makefile had mode $(stat -c %a "$T/make.tree.mode")"
	case "$bin" in
	"$T"/tmp/nmb-ib-stage.*/out) pass images-built-in-staging ;;
	*) fail images-built-in-staging "BIN_DIR was $bin" ;;
	esac
	complete_set "$T/out1" && pass complete-set-in-out || fail complete-set-in-out "--out holds: $(names_in "$T/out1")"
	[ "$(sed -n 1p "$T/make.login")" = --rootfs ] && [[ "$(sed -n 2p "$T/make.login")" == "$T"/tmp/nmb-ib-stage.*/root-fake ]] &&
		! /usr/bin/grep -qx -- --identity "$T/make.login" && pass login-test-on-by-default ||
		fail login-test-on-by-default "the login test got: $(tr '\n' ' ' <"$T/make.login" 2>/dev/null)"
}

# complete_set DIR: exactly the seven files of a set, each as its SHA256SUMS states, COMPLETE naming
# that SHA256SUMS.
complete_set() {
	[ "$(names_in "$1")" = "$SET_FILES" ] || return 1
	(cd -- "$1" && sha256sum --check --quiet --strict SHA256SUMS >/dev/null 2>&1) || return 1
	[ "$(wc -l <"$1/SHA256SUMS")" -eq 5 ] &&
		[ "$(cat "$1/COMPLETE")" = "nmb image set complete, sha256sums $(sha256sum <"$1/SHA256SUMS" | cut -d' ' -f1)" ]
}

# ib_clean (K1b, 9.5.1): the cache folder and the archive's source are unchanged and hold no
# root.* of the run; nothing is left in TMPDIR; outside --out the run left and changed nothing.
ib_clean() {
	local now left
	now=$(find "$T/ib" "$T/src" -printf '%p %s %T@ %m\n' | sort)
	left=$(stray)
	if [ "$now" != "$(cat "$T/ib.list")" ] || [ -n "$(find "$T/ib" "$T/src" -name 'root.*')" ] || [ -n "$(ls -A "$T/tmp")" ] || [ -n "$left" ]; then
		fail ib-clean "inputs changed or run files left: $left"
	else
		pass ib-clean
	fi
}

# refused NAME CMD...: the recipe must fail (rc != 0), leave nothing of an image set in the folder
# this run was given (cur_out) or in TMPDIR, leave no staging, and not print the key.
refused() {
	local name=$1
	shift
	"$@"
	if [ "$rc" -eq 0 ] || [ -n "$(images_in "$cur_out" "$T/tmp")" ] || staging_left || ! no_body "$T/run.out"; then
		fail "$name" "accepted or left something (rc $rc): $(head -c 300 "$T/run.out")"
	else
		pass "$name"
	fi
}

# refused_with NAME TEXT CMD...: refused, and for the reason TEXT.
refused_with() {
	local name=$1 text=$2
	shift 2
	refused "$name" "$@"
	/usr/bin/grep -qF -- "$text" "$T/run.out" || fail "$name" "refused, but not with '$text': $(head -c 300 "$T/run.out")"
}

# with_args NAME FROM TO: the standard run into $T/out-NAME with one argument replaced.
with_args() {
	local name=$1 i
	shift
	args_for "$T/out-$name"
	for ((i = 0; i < ${#a[@]}; i++)); do
		[ "${a[$i]}" != "$1" ] || a[i]=$2
		[ "$i" -eq 0 ] || [ "${a[$((i - 1))]}" != --out ] || cur_out=${a[$i]}
	done
	recipe -- "$RECIPE" "${a[@]}"
}

case_inputs() {
	local ipk2="$T/ipk/nmbd_0.0.0~20261119083001.g6c21c6fc4bc8_mips_24kc.ipk" b
	mv -- "$ipk.manifest.sig" "$T/sig.keep"
	refused no-signature with_args no-signature x x
	"$IPKTOOL_REAL" sign -key "$T/keys/other.sec" -in "$ipk.manifest" -out "$ipk.manifest.sig"
	refused bad-signature with_args bad-signature x x
	mv -- "$T/sig.keep" "$ipk.manifest.sig"
	cp -- "$ipk" "$T/ipk.keep"
	echo 'changed' >>"$ipk"
	refused manifest-mismatch with_args manifest-mismatch x x
	cp -- "$T/ipk.keep" "$ipk"
	# RT-1043b2a: a signed package whose manifest matches, but whose nmbd has the 33 MB
	# writable segment that did not start on the router (as every package before router:mem)
	use_ipk fault
	refused_with nmbd-over-memory-budget 'needs more memory at start than the router has' with_args nmbd-over-memory-budget x x
	/usr/bin/grep -qF 'LOAD segment 2 (writable)' "$T/run.out" && pass nmbd-over-memory-budget-names-the-segment ||
		fail nmbd-over-memory-budget-names-the-segment "$(head -c 300 "$T/run.out")"
	use_ipk plain
	cp -- "$ipk" "$ipk2"
	refused two-ipk with_args two-ipk x x
	rm -f -- "$ipk2"
	mv -- "$ipk" "$T/ipk.keep"
	refused no-ipk with_args no-ipk x x
	mv -- "$T/ipk.keep" "$ipk"
	refused ib-checksum with_args ib-checksum "$ibsum" "$(printf '%064d' 0)"
	refused private-key-refused with_args private-key-refused "$T/keys/ssh.pub" "$T/keys/priv"
	cat "$T/keys/ssh.pub" "$T/keys/ssh.pub" >"$T/keys/two.pub"
	refused two-key-lines with_args two-key-lines "$T/keys/ssh.pub" "$T/keys/two.pub"
	refused type-refused with_args type-refused "$T/keys/ssh.pub" "$T/keys/dss.pub"
	# the image's dropbear has no ECC: an ECDSA key would build an image nobody can log into
	refused_with ecdsa-key-refused 'ssh-ed25519 or ssh-rsa' with_args ecdsa-key-refused "$T/keys/ssh.pub" "$T/keys/ecdsa.pub"
	# real ssh-keygen RSA keys: 2048 bits is too weak, 3072 to 8192 bits are taken
	refused_with rsa-2048-key-refused '3072 to 8192 bits' with_args rsa-2048 "$T/keys/ssh.pub" "$T/keys/rsa2048.pub"
	for b in 3072 4096 8192; do
		with_args "rsa$b" "$T/keys/ssh.pub" "$T/keys/rsa$b.pub"
		[ "$rc" -eq 0 ] && /usr/bin/grep -q '^dropbear of the image verifies ssh-rsa keys$' "$T/run.out" &&
			pass "rsa-$b-key-accepted" || fail "rsa-$b-key-accepted" "rc $rc: $(head -c 300 "$T/run.out")"
	done
	refused out-in-tree with_args out-in-tree "$T/out-out-in-tree" "$T/rt/build/nmb-ib-out"
	mkdir -m 0755 -- "$T/out-open"
	refused out-folder-mode with_args out-folder-mode "$T/out-out-folder-mode" "$T/out-open"
}

case_trace() {
	args_for "$T/out-x"
	refused xtrace-bash-x recipe -- bash -x "$RECIPE" "${a[@]}"
	refused xtrace-shellopts recipe SHELLOPTS=xtrace -- "$RECIPE" "${a[@]}"
	printf 'set -x\n' >"$T/bashenv"
	refused xtrace-bash-env recipe BASH_ENV="$T/bashenv" -- "$RECIPE" "${a[@]}"
	refused_with key-echoed-by-make 'key found in the build log' recipe FAKE_MAKE=echo-key -- "$RECIPE" "${a[@]}"
	[ -z "$(find "$T/out-x" -name '*.log')" ] && pass key-echo-log-not-kept || fail key-echo-log-not-kept 'a log was kept'
	refused failing-make recipe FAKE_MAKE=fail -- "$RECIPE" "${a[@]}"
	[ "$(names_in "$T/out-x")" = build-failed.log ] && pass failed-make-leaves-its-log-only ||
		fail failed-make-leaves-its-log-only "--out holds: $(names_in "$T/out-x")"
}

# case_after_build: every check after the build; each failing image must be gone, not in --out.
case_after_build() {
	local m sums
	args_for "$T/out-ab"
	refused_with removed-package-in-image 'still holds the removed package procd-seccomp' recipe FAKE_MAKE=seccomp -- "$RECIPE" "${a[@]}"
	refused_with size-rule-refused 'breaks the size rule' recipe FAKE_MAKE=big -- "$RECIPE" "${a[@]}"
	refused_with nmbd-other-version 'does not hold nmbd' recipe FAKE_MAKE=stale-nmbd -- "$RECIPE" "${a[@]}"
	refused_with nmbd-missing 'does not hold nmbd' recipe FAKE_MAKE=no-nmbd -- "$RECIPE" "${a[@]}"
	refused_with added-package-missing 'lacks the package dosfstools' recipe FAKE_MAKE=missing-add -- "$RECIPE" "${a[@]}"
	refused_with higher-version-dropbear 'no signed list names: dropbear' recipe FAKE_MAKE=dropbear-high -- "$RECIPE" "${a[@]}"
	refused_with package-outside-signed-lists 'no signed list names: tcpdump' recipe FAKE_MAKE=extra -- "$RECIPE" "${a[@]}"
	refused_with dropbear-without-key-type "does not verify ssh-ed25519 keys" recipe FAKE_MAKE=no-ed25519 -- "$RECIPE" "${a[@]}"
	refused_with root-holds-another-key 'does not hold the staged authorized_keys' recipe FAKE_MAKE=root-key -- "$RECIPE" "${a[@]}"
	echo 'changed' >>"$T/ib/dl/dropbear_1-1_mips_24kc.ipk"
	refused_with cached-package-changed 'differs from the SHA-256 in its signed list' recipe -- "$RECIPE" "${a[@]}"
	fake_cache
	rm -f -- "$T/ib/dl/openwrt_base.sig"
	refused_with feed-list-no-signature 'has no signature' recipe -- "$RECIPE" "${a[@]}"
	fake_cache
	# the package file is changed right after its check: what is built from is what was checked
	cp -- "$ipk" "$T/ipk.keep"
	recipe FAKE_SWAP="$ipk" -- "$RECIPE" "${a[@]}"
	[ "$rc" -eq 0 ] && [ "$(cat "$T/make.ipksum")" = "$(sha256sum <"$T/ipk.keep" | cut -d' ' -f1)" ] &&
		! cmp -s "$ipk" "$T/ipk.keep" && pass input-changed-after-check || fail input-changed-after-check "rc $rc, or the changed file was built from"
	cp -- "$T/ipk.keep" "$ipk"
	# a failing run into a folder that holds an earlier, checked set does not touch it
	sums=$(sha256sum "$T/out1"/*)
	for m in big seccomp; do
		run_std "$T/out1" FAKE_MAKE="$m"
	done
	[ "$rc" -ne 0 ] && [ "$sums" = "$(sha256sum "$T/out1"/*)" ] && complete_set "$T/out1" && pass failed-run-leaves-checked-images ||
		fail failed-run-leaves-checked-images "rc $rc or --out changed"
}

setup
case_lock_first
case_good
case_inputs
case_trace
case_after_build
case_out
case_publish
case_lock
case_login
case_public
case_signals
case_stale
case_plants
case_publish_plants
if [ "$failed" -ne 0 ]; then
	echo 'imagebuilder-selftest: FAILED'
	exit 1
fi
echo 'imagebuilder-selftest: all cases passed'
