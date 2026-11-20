#!/usr/bin/env bash
# shellcheck disable=SC2015 # "check && pass || fail": pass is a printf and never fails
# Self-test of the NMB image recipe tools/router/imagebuilder.sh (brief RT-1043a3 6.2, 9.1, 9.4,
# 9.5.1; package RT-1043a3-3) against a fake ImageBuilder archive, a fake package cache with a
# signed feed list and a fake make, with throw-away keys made at test time in a temporary folder
# (ssh key pairs by ssh-keygen, usign pairs by openssl); no real key, no network, no real
# ImageBuilder. The recipe gets its own HOME and TMPDIR inside that folder. Every case prints
# PASS or FAIL.
# Cases: good run (staged files, modes, login, identity, package list, build tree from the
# archive, packages/ emptied, images through the staging folder, ib-clean with the scan for files
# newer than the run), key-not-in-log, key-not-in-argv, key-not-in-tree, staging-removed (exit,
# failing make, SIGTERM), stale-staging by lock (SIGKILL, held, free), out-folder, the input
# refusals of 6.2, the key refusals of K4, the xtrace refusals of K3, every check after the build
# (each leaves no image in --out), and planted recipes that the cases must catch.
# Usage: tools/router/imagebuilder-selftest.sh IPKTOOL
# Exit: 0 every case passed, 1 a case failed, 2 usage.
set -euo pipefail

[ "$#" -eq 1 ] && [ -x "$1" ] || { echo 'usage: imagebuilder-selftest.sh IPKTOOL' >&2; exit 2; }
IPKTOOL_REAL=$(realpath -- "$1")
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
TREE=$(git -C "$HERE" rev-parse --show-toplevel)
RECIPE="$HERE/imagebuilder.sh"
TSV="$HERE/image-packages.tsv"
readonly IPKTOOL_REAL HERE TREE RECIPE TSV
# never in the image (A3-R43, A3-R35): LTE modem modes, iPhone tethering, USB serial and
# Ethernet adapters, the automounter, WireGuard (later)
readonly NOT_IN_IMAGE='block-mount uqmi umbim kmod-usb-net-qmi-wwan kmod-usb-net-cdc-mbim usb-modeswitch kmod-usb-net-ipheth usbmuxd kmod-usb-serial kmod-usb-acm kmod-usb-net-asix kmod-usb-net-rtl8152 kmod-wireguard wireguard-tools'

T=$(mktemp -d)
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

# usign_pair DIR NAME: a usign secret and public key (no passphrase) from an openssl Ed25519 key.
usign_pair() {
	local d=$1 n=$2 seed pub
	openssl genpkey -algorithm ed25519 -out "$d/$n.pem" 2>/dev/null
	# the last 32 bytes of the DER forms are the seed and the public key
	seed=$(openssl pkey -in "$d/$n.pem" -outform DER | od -An -tx1 | tr -d ' \n')
	seed=${seed: -64}
	pub=$(openssl pkey -in "$d/$n.pem" -pubout -outform DER | od -An -tx1 | tr -d ' \n')
	pub=${pub: -64}
	local keynum=0102030405060708 sum
	sum=$(printf '%s%s' "$seed" "$pub" | xxd -r -p | openssl dgst -sha512 -binary | head -c 8 | od -An -tx1 | tr -d ' \n')
	{
		echo 'untrusted comment: throw-away selftest key'
		printf '4564424b00000000%032d%s%s%s%s' 0 "$sum" "$keynum" "$seed" "$pub" | xxd -r -p | base64 -w0
		echo
	} >"$d/$n.sec"
	{
		echo 'untrusted comment: throw-away selftest key'
		printf '4564%s%s' "$keynum" "$pub" | xxd -r -p | base64 -w0
		echo
	} >"$d/$n.pub"
	rm -f -- "$d/$n.pem"
}


# tplink_image FILE ROOTFSLEN: a synthetic image with a TP-Link v1 header (fw_length 0x7C0000,
# squashfs at 0x22BE18, ROOTFSLEN as eight hex digits: 00200000 fits the size rule).
tplink_image() {
	head -c 4096 /dev/zero >"$1"
	printf '\x01\x00\x00\x00' | dd of="$1" bs=1 seek=0 conv=notrunc status=none
	printf '\x00\x7c\x00\x00' | dd of="$1" bs=1 seek=$((0x7c)) conv=notrunc status=none
	printf '0022be18%s' "$2" | xxd -r -p | dd of="$1" bs=1 seek=$((0x88)) conv=notrunc status=none
}

# fake_archive: the ImageBuilder archive. Its packages/ holds what must never reach a build (an
# older nmbd, a higher dropbear in a sub-folder, a link); keys/ holds the feed key; the kernel
# folder holds the two packages a real archive brings itself.
fake_archive() {
	local s="$T/src/fake-ib"
	mkdir -p -- "$s/target/linux/ath79" "$s/packages/sub/deeper" "$s/keys" "$s/build_dir/target-x/linux-y/linux-5"
	echo 'fake ImageBuilder' >"$s/Makefile"
	echo 'an older nmbd left by an earlier run' >"$s/packages/nmbd_0.0.0~gitold_mips_24kc.ipk"
	echo 'a higher dropbear' >"$s/packages/sub/deeper/dropbear_9999-1_mips_24kc.ipk"
	echo 'index' >"$s/packages/Packages"
	ln -s /etc/hostname "$s/packages/link.ipk"
	cp -- "$T/keys/feed.pub" "$s/keys/feedkey"
	echo libc >"$s/build_dir/target-x/linux-y/linux-5/libc_1.2.3-4_mips_24kc.ipk"
	echo kernel >"$s/build_dir/target-x/linux-y/linux-5/kernel_5.10.221-1-abc_mips_24kc.ipk"
	tar -C "$T/src" -cf "$T/ib.tar" fake-ib
	ibsum=$(sha256sum -- "$T/ib.tar")
	ibsum=${ibsum%% *}
}

# fake_cache: IMAGEBUILDER_DIR with dl/: one gzip feed list signed with the feed key, a fake .ipk
# per listed package; and a packages/ with a higher dropbear that nothing may read.
fake_cache() {
	local p f
	mkdir -p -- "$T/ib/dl" "$T/ib/packages"
	echo 'a higher dropbear' >"$T/ib/packages/dropbear_9999-1_mips_24kc.ipk"
	for p in dropbear base-files $(awk -F'\t' '!/^#/ && $2 == "add" && $1 != "nmbd" { print $1 }' "$TSV"); do
		f="${p}_1-1_mips_24kc.ipk"
		echo "body of $p" >"$T/ib/dl/$f"
		printf 'Package: %s\nVersion: 1-1\nFilename: %s\nSHA256sum: %s\nDescription: fake\n text\n\n' "$p" "$f" \
			"$(sha256sum -- "$T/ib/dl/$f" | cut -d' ' -f1)"
	done >"$T/list"
	"$IPKTOOL_REAL" sign -key "$T/keys/feed.sec" -in "$T/list" -out "$T/ib/dl/openwrt_base.sig"
	gzip -9nc "$T/list" >"$T/ib/dl/openwrt_base"
}

# setup: archive, cache, the signed .ipk, the ssh test keys, fake make and grep.
setup() {
	mkdir -p -- "$T/ipk" "$T/keys" "$T/bin" "$T/tmp" "$T/home"
	usign_pair "$T/keys" nmb
	usign_pair "$T/keys" other
	usign_pair "$T/keys" feed
	fake_archive
	fake_cache
	ipk="$T/ipk/nmbd_0.0.0~20261119083000.g6c21c6fc4bc7_mips_24kc.ipk"
	echo 'package body' >"$ipk"
	printf 'nmb-ipk-manifest 1\nfile %s\nsize %s\nsha256 %s\n' "${ipk##*/}" "$(stat -c %s -- "$ipk")" \
		"$(sha256sum -- "$ipk" | cut -d' ' -f1)" >"$ipk.manifest"
	"$IPKTOOL_REAL" sign -key "$T/keys/nmb.sec" -in "$ipk.manifest" -out "$ipk.manifest.sig"
	ssh-keygen -q -t ed25519 -N '' -C 'someone@somehost' -f "$T/keys/ssh"
	cut -d' ' -f2 <"$T/keys/ssh.pub" >"$T/keys/body"
	ssh-keygen -q -t ed25519 -N '' -C '' -f "$T/keys/priv"
	ssh-keygen -q -t rsa -b 3072 -N '' -C '' -f "$T/keys/rsa"
	ssh-keygen -q -t ecdsa -b 256 -N '' -C '' -f "$T/keys/ecdsa"
	ssh-keygen -q -t dsa -N '' -f "$T/keys/dss" 2>/dev/null || printf 'ssh-dss AAAAB3NzaC1kc3MAAAA= x\n' >"$T/keys/dss.pub"
	fake_tools
	find "$T/ib" "$T/src" -printf '%p %s %T@ %m\n' | sort >"$T/ib.list"
}

fake_tools() {
	cat >"$T/bin/make" <<'EOF'
#!/usr/bin/env bash
# fake make: records argv, its -C folder and what packages/ holds, keeps a copy of FILES, writes a
# root.squashfs and a root file system with a dropbear into the tree it was given (as the real
# one does in KDIR and TARGET_DIR), a manifest from the tree's feed list and two images with a
# TP-Link header. FAKE_MAKE selects one fault.
set -euo pipefail
mode=${FAKE_MAKE:-ok}
printf '%s\n' "$@" >"$FAKE_DIR/make.argv"
dir='' files='' bin='' prev=''
for a in "$@"; do
	case "$a" in
	FILES=*) files=${a#FILES=} ;;
	BIN_DIR=*) bin=${a#BIN_DIR=} ;;
	esac
	[ "$prev" != -C ] || dir=$a
	prev=$a
done
printf '%s\n' "$dir" >"$FAKE_DIR/make.dir"
umask >"$FAKE_DIR/make.umask"
find "$dir/packages" -mindepth 1 -printf '%P %y\n' | sort >"$FAKE_DIR/packages.seen"
cp -p -- "$dir/Makefile" "$FAKE_DIR/make.tree.mode"
cat -- "$dir"/packages/nmbd_*.ipk 2>/dev/null | sha256sum | cut -d' ' -f1 >"$FAKE_DIR/make.ipksum"
rm -rf -- "$FAKE_DIR/seen"
cp -a -- "$files" "$FAKE_DIR/seen"
mkdir -p -- "$dir/build_dir/target-x/linux-y" "$dir/build_dir/target-x/root-fake/usr/sbin"
tar -C "$files" -cf - . | xz >"$dir/build_dir/target-x/linux-y/root.squashfs"
{
	printf 'x\0ssh-rsa\0rsa-sha2-256\0sk-ssh-ed25519@openssh.com\0'
	[ "$mode" = no-ed25519 ] || printf 'ssh-ed25519\0'
} >"$dir/build_dir/target-x/root-fake/usr/sbin/dropbear"
case "$mode" in
fail) echo 'fake make fails'; exit 3 ;;
echo-key) cat -- "$files/etc/dropbear/authorized_keys" ;;
sleep)
	echo "$$" >"$FAKE_DIR/make.pid"
	exec sleep 60
	;;
esac
v=$(find "$dir/packages" -name 'nmbd_*_mips_24kc.ipk' -printf '%f\n' | sed 's/^nmbd_//; s/_mips_24kc\.ipk$//' | head -n 1)
[ "$mode" != stale-nmbd ] || v='0.0.0~gitold'
{
	[ "$mode" = no-nmbd ] || printf 'nmbd - %s\n' "$v"
	printf 'libc - 1.2.3-4\nkernel - 5.10.221-1-abc\n'
	gzip -dc -- "$dir/dl/openwrt_base" | awk '/^Package: /{p=$2} /^Version: /{print p " - " $2}'
	[ "$mode" != seccomp ] || printf 'procd-seccomp - 1-1\n'
	[ "$mode" != extra ] || printf 'tcpdump - 1-1\n'
} >"$bin/m"
[ "$mode" != dropbear-high ] || sed -i 's/^dropbear - .*/dropbear - 9999-1/' "$bin/m"
[ "$mode" != missing-add ] || sed -i '/^dosfstools - /d' "$bin/m"
mv -- "$bin/m" "$bin/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1.manifest"
img="$FAKE_DIR/image.bin"
[ "$mode" != big ] || img="$FAKE_DIR/image-big.bin"
for k in sysupgrade factory; do
	cp -- "$img" "$bin/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-$k.bin"
done
echo 'fake make done'
EOF
	cat >"$T/bin/grep" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$@" >>"$FAKE_DIR/argv.log"
exec /usr/bin/grep "$@"
EOF
	# FAKE_SWAP: the package in IPK_DIR changes right after its check passed
	cat >"$T/bin/ipktool" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$@" >>"\$FAKE_DIR/argv.log"
if [ "\$1" = check ] && [ -n "\${FAKE_SWAP:-}" ]; then
	"$IPKTOOL_REAL" "\$@" || exit
	echo 'swapped in after the check' >>"\$FAKE_SWAP"
	exit 0
fi
exec "$IPKTOOL_REAL" "\$@"
EOF
	chmod 0755 -- "$T/bin/make" "$T/bin/grep" "$T/bin/ipktool"
	tplink_image "$T/image.bin" 00200000
	# 0x22BE18 + 0x4A0000 ends in the block that leaves 15 erase blocks: under 1 MiB of overlay
	tplink_image "$T/image-big.bin" 004a0000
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
images_in() { find "$@" \( -name '*.bin' -o -name '*.manifest' \) 2>/dev/null; }

# stray MARKER OUT: files newer than MARKER that the run left outside OUT (9.5.1 ib-clean (b)):
# in its HOME, its TMPDIR, the cache folder, the archive's source, the input folders. The fakes'
# own records and the planted recipes are not the recipe's writes.
stray() {
	find "$T" \( -path "$2" -o -path "$T/seen" -o -path "$T/plant-*" \) -prune -o \
		-type f -newer "$1" ! -name 'make.*' ! -name packages.seen ! -name argv.log ! -name run.out -print
}

case_good() {
	rm -f -- "$T/argv.log"
	touch -- "$T/marker"
	sleep 0.1
	run_std "$T/out1"
	[ "$rc" -eq 0 ] || { fail good-run "rc $rc: $(cat "$T/run.out")"; return; }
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
	no_body "$T/argv.log" "$T/make.argv" && pass key-not-in-argv || fail key-not-in-argv 'key body in an argv'
	no_body "$TREE/tools" "$TREE/docs" && pass key-not-in-tree || fail key-not-in-tree 'key body in the worktree'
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
	# failsafe tells the truth: its ssh needs the built-in key; no password advice
	/usr/bin/grep -q 'takes only the ssh key built into' "$s/etc/banner.failsafe" &&
		/usr/bin/grep -q 'serial console' "$s/etc/banner.failsafe" && /usr/bin/grep -q 'TFTP recovery' "$s/etc/banner.failsafe" &&
		! /usr/bin/grep -q 'passwd' "$s/etc/banner.failsafe" || bad+=' failsafe-text'
	# before the login only the product name: no digit, so no version of NMB or of the base
	[ "$(cat "$s/etc/banner.ssh")" = ' NetworkMeasureBox' ] &&
		/usr/bin/grep -qx "	option BannerFile '/etc/banner.ssh'" "$s/etc/config/dropbear" || bad+=' pre-login-banner'
	/usr/bin/grep -qx "set system.@system\[0\].hostname='nmb'" "$s/etc/uci-defaults/90-nmb-identity" || bad+=' hostname'
	/usr/bin/grep -qx "set network.lan.proto='dhcp'" "$s/etc/uci-defaults/90-nmb-identity" || bad+=' lan-dhcp'
	[ "$(head -n 1 "$s/etc/shadow")" = 'root:*:0:0:99999:7:::' ] || bad+=' root-locked'
	[ "$(stat -c %a "$s/etc/shadow")" = 600 ] || bad+=' shadow-mode'
	[ "$(stat -c %a "$s/mnt/nmb-data")" = 755 ] || bad+=' mount-point'
	/usr/bin/grep -qx "set wireless.nmb_uplink.mode='sta'" "$s/etc/hotplug.d/ieee80211/20-nmb-wifi-sta" &&
		/usr/bin/grep -qx "set wireless.\$radio.disabled='1'" "$s/etc/hotplug.d/ieee80211/20-nmb-wifi-sta" &&
		! /usr/bin/grep -qE "\.(ssid|key)=" "$s/etc/hotplug.d/ieee80211/20-nmb-wifi-sta" || bad+=' wifi-sta'
	for f in openwrt_release os-release; do
		[ ! -e "$s/etc/$f" ] || bad+=" $f-shipped"
		! /usr/bin/grep -qE "etc/$f" "$RECIPE" || bad+=" recipe-writes-$f"
	done
	[ -z "$bad" ] && pass identity || fail identity "$bad"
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
# (not in IMAGEBUILDER_DIR); its packages/ held the verified nmbd and nothing else; the images
# were built into the staging folder and moved to --out after the checks.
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
	# the real ImageBuilder refuses to build with another umask; the tree is unpacked the same way
	[ "$(cat "$T/make.umask")" = 0022 ] && [ "$(stat -c %a "$T/make.tree.mode")" = 644 ] && pass make-umask-022 ||
		fail make-umask-022 "make ran with umask $(cat "$T/make.umask"), the tree's Makefile had mode $(stat -c %a "$T/make.tree.mode")"
	case "$bin" in
	"$T"/tmp/nmb-ib-stage.*/out) pass images-built-in-staging ;;
	*) fail images-built-in-staging "BIN_DIR was $bin" ;;
	esac
	[ "$(images_in "$T/out1" | wc -l)" -eq 3 ] && [ -f "$T/out1/build.log" ] && pass images-moved-to-out ||
		fail images-moved-to-out "--out holds: $(find "$T/out1" -mindepth 1 -printf '%f ')"
}

# ib_clean (K1b, 9.5.1): the cache folder and the archive's source are unchanged and hold no
# root.* of the run; nothing is left in TMPDIR; no file newer than the run exists outside --out.
ib_clean() {
	local now left
	now=$(find "$T/ib" "$T/src" -printf '%p %s %T@ %m\n' | sort)
	left=$(stray "$T/marker" "$T/out1")
	if [ "$now" != "$(cat "$T/ib.list")" ] || [ -n "$(find "$T/ib" "$T/src" -name 'root.*')" ] || [ -n "$(ls -A "$T/tmp")" ] || [ -n "$left" ]; then
		fail ib-clean "inputs changed or run files left: $left"
	else
		pass ib-clean
	fi
}

# refused NAME CMD...: the recipe must fail (rc != 0), leave no image or manifest in the folder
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
	local ipk2="$T/ipk/nmbd_0.0.0~20261119083001.g6c21c6fc4bc8_mips_24kc.ipk"
	mv -- "$ipk.manifest.sig" "$T/sig.keep"
	refused no-signature with_args no-signature x x
	"$IPKTOOL_REAL" sign -key "$T/keys/other.sec" -in "$ipk.manifest" -out "$ipk.manifest.sig"
	refused bad-signature with_args bad-signature x x
	mv -- "$T/sig.keep" "$ipk.manifest.sig"
	cp -- "$ipk" "$T/ipk.keep"
	echo 'changed' >>"$ipk"
	refused manifest-mismatch with_args manifest-mismatch x x
	cp -- "$T/ipk.keep" "$ipk"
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
	with_args rsa "$T/keys/ssh.pub" "$T/keys/rsa.pub"
	[ "$rc" -eq 0 ] && /usr/bin/grep -q '^dropbear of the image verifies ssh-rsa keys$' "$T/run.out" &&
		pass rsa-3072-key-accepted || fail rsa-3072-key-accepted "rc $rc: $(head -c 300 "$T/run.out")"
	refused out-in-tree with_args out-in-tree "$T/out-out-in-tree" "$TREE/build/nmb-ib-out"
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
	echo 'changed' >>"$T/ib/dl/dropbear_1-1_mips_24kc.ipk"
	refused_with cached-package-changed 'differs from the SHA-256 in its signed list' recipe -- "$RECIPE" "${a[@]}"
	echo 'body of dropbear' >"$T/ib/dl/dropbear_1-1_mips_24kc.ipk"
	cp -- "$T/ib/dl/openwrt_base.sig" "$T/sig.keep"
	"$IPKTOOL_REAL" sign -key "$T/keys/other.sec" -in "$T/list" -out "$T/ib/dl/openwrt_base.sig"
	refused_with feed-list-other-key 'not signed with a key of the ImageBuilder archive' recipe -- "$RECIPE" "${a[@]}"
	rm -f -- "$T/ib/dl/openwrt_base.sig"
	refused_with feed-list-no-signature 'has no signature' recipe -- "$RECIPE" "${a[@]}"
	mv -- "$T/sig.keep" "$T/ib/dl/openwrt_base.sig"
	# the package file is changed right after its check: what is built from is what was checked
	cp -- "$ipk" "$T/ipk.keep"
	recipe FAKE_SWAP="$ipk" -- "$RECIPE" "${a[@]}"
	[ "$rc" -eq 0 ] && [ "$(cat "$T/make.ipksum")" = "$(sha256sum <"$T/ipk.keep" | cut -d' ' -f1)" ] &&
		! cmp -s "$ipk" "$T/ipk.keep" && pass input-changed-after-check || fail input-changed-after-check "rc $rc, or the changed file was built from"
	cp -- "$T/ipk.keep" "$ipk"
	# a failing run into a folder that holds earlier, checked images does not replace them
	sums=$(sha256sum "$T/out1"/*)
	for m in big seccomp; do
		run_std "$T/out1" FAKE_MAKE="$m"
	done
	[ "$rc" -ne 0 ] && [ "$sums" = "$(sha256sum "$T/out1"/*)" ] && pass failed-run-leaves-checked-images ||
		fail failed-run-leaves-checked-images "rc $rc or --out changed"
}

# holder LOCKFILE: a live process that holds the lock, as a running recipe would; its pid in hpid.
holder() {
	bash -c 'exec 7<"$1"; flock -n 7; exec sleep 60' _ "$1" &
	hpid=$!
	sleep 0.5
}

# wait_make_sleeping: the fake make of this start (not an earlier one) wrote its pid and sleeps.
wait_make_sleeping() {
	local n=0
	until [ -s "$T/make.pid" ]; do
		sleep 0.2
		n=$((n + 1))
		[ "$n" -lt 100 ] || return 1
	done
}

start_sleeping_run() {
	rm -f -- "$T/make.pid"
	args_for "$1"
	env PATH="$T/bin:$PATH" FAKE_DIR="$T" TMPDIR="$T/tmp" HOME="$T/home" NMB_IPKTOOL="$T/bin/ipktool" FAKE_MAKE=sleep \
		"$RECIPE" "${a[@]}" >"$T/run.out" 2>&1 &
	rpid=$!
	wait_make_sleeping
}

case_signals() {
	local d
	# SIGTERM: bash runs the trap when the make it waits for has ended; the fake make is stopped
	# by the pid it wrote
	start_sleeping_run "$T/out-sig" || { fail staging-removed-sigterm 'the fake make did not start'; return; }
	kill -TERM "$rpid"
	kill -TERM "$(cat "$T/make.pid")"
	wait "$rpid" || true
	staging_left && fail staging-removed-sigterm 'staging left after SIGTERM' || pass staging-removed-sigterm
	# SIGKILL: no trap runs; the staging folder with the key stays while the make of that run
	# lives (it holds the lock), and the first run after it removes the folder
	start_sleeping_run "$T/out-kill" || { fail stale-staging-sigkill 'the fake make did not start'; return; }
	kill -KILL "$rpid"
	wait "$rpid" 2>/dev/null || true
	run_std "$T/out-stale1"
	if [ "$rc" -eq 0 ] && staging_left && ! no_body "$T/tmp"; then pass stale-staging-held-is-kept; else fail stale-staging-held-is-kept "rc $rc, or the folder of a live make was removed"; fi
	kill -KILL "$(cat "$T/make.pid")"
	while kill -0 "$(cat "$T/make.pid")" 2>/dev/null; do sleep 0.2; done
	run_std "$T/out-stale2"
	if [ "$rc" -eq 0 ] && ! staging_left && no_body "$T/tmp"; then pass stale-staging-sigkill; else fail stale-staging-sigkill "rc $rc, or the killed run's staging survived the next run"; fi
	# by lock, not by age: a folder from this minute that nobody holds goes (with and without a
	# lock file), an old one that a live process holds stays
	mkdir -p -- "$T/tmp/nmb-ib-stage.FREE" "$T/tmp/nmb-ib-stage.NOLOCK" "$T/tmp/nmb-ib-stage.HELD"
	: >"$T/tmp/nmb-ib-stage.FREE/lock"
	: >"$T/tmp/nmb-ib-stage.HELD/lock"
	touch -d '2 days ago' -- "$T/tmp/nmb-ib-stage.HELD"
	holder "$T/tmp/nmb-ib-stage.HELD/lock"
	run_std "$T/out-stale3"
	d=$(find "$T/tmp" -maxdepth 1 -name 'nmb-ib-stage.*' -printf '%f ')
	[ "$rc" -eq 0 ] && [ "$d" = 'nmb-ib-stage.HELD ' ] && pass stale-staging-by-lock || fail stale-staging-by-lock "rc $rc, left: $d"
	kill -KILL "$hpid"
	wait "$hpid" 2>/dev/null || true
	run_std "$T/out-stale3"
	staging_left && fail stale-staging-released 'the folder stayed after its holder ended' || pass stale-staging-released
}

# plant NAME SEDEXPR: a recipe copy with one line changed, in its own tree (no git).
plant() {
	local d="$T/plant-$1/tools/router"
	mkdir -p -- "$d"
	cp -a -- "$HERE/image-files" "$TSV" "$d/"
	sed "$2" "$RECIPE" >"$d/imagebuilder.sh"
	chmod 0755 -- "$d/imagebuilder.sh"
	cmp -s "$RECIPE" "$d/imagebuilder.sh" && { echo "plant $1 changed nothing"; return 1; }
	printf '%s\n' "$d/imagebuilder.sh"
}

# planted NAME SEDEXPR SEEN [ENV=VALUE]: runs the planted recipe (fake make fault ENV) into
# $T/out-NAME; the plant is caught when the condition SEEN (a function) holds afterwards.
planted() {
	local name=$1 p
	p=$(plant "$name" "$2") || { fail "plant-$name" 'the plant changed nothing'; return; }
	args_for "$T/out-p-$name"
	touch -- "$T/marker"
	sleep 0.1
	recipe ${4:+"$4"} -- "$p" "${a[@]}"
	"$3" && pass "plant-$name-caught" || fail "plant-$name" "the case did not see the plant (rc $rc)"
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
}

seen_key_printed() { ! no_body "$T/run.out"; }
seen_accepted() { [ "$rc" -eq 0 ]; }
seen_image_in_out() { [ -n "$(images_in "$cur_out")" ]; }
seen_packages_left() { [ "$(cat "$T/packages.seen")" != "${ipk##*/} f" ]; }
seen_swapped_built() { [ "$rc" -eq 0 ] && [ "$(cat "$T/make.ipksum")" != "$(sha256sum <"$T/ipk.keep" | cut -d' ' -f1)" ]; }
seen_stray() { [ -n "$(stray "$T/marker" "$cur_out")" ]; }

# case_plants: each planted recipe drops one rule; the case that guards the rule must see it.
# shellcheck disable=SC2016 # the sed texts are recipe lines
case_plants() {
	# the recipe never holds the key in a shell variable, so a trace cannot show it; the plant
	# prints the staged file instead, which key-not-in-log must see
	planted print-key '/^\tprintf .ssh key: /a\	cat -- "$f/etc/dropbear/authorized_keys"' seen_key_printed
	planted trap 's/^\ttrap cleanup EXIT$/\t:/' staging_left
	planted no-imagesize '/"\$IPKTOOL" imagesize /d' seen_accepted FAKE_MAKE=big
	planted no-dropbear-check 's/^\tcheck_dropbear$/\t:/' seen_accepted FAKE_MAKE=no-ed25519
	# two rules stop a version no signed list names (the name-and-version set, the cache hash
	# count): the plant drops both
	planted no-signed-set-check 's/^\t\[ -z "\$extra" \] || die .*/\t:/;/has no entry with a file and SHA-256/d' seen_accepted FAKE_MAKE=dropbear-high
	planted images-straight-to-out 's|BIN_DIR="\$stage/out")$|BIN_DIR="$out")|' seen_image_in_out FAKE_MAKE=big
	planted packages-not-emptied '/^\tfind "\$copy\/packages" "\$copy\/dl" -mindepth 1 -delete$/d' seen_packages_left
	planted packages-top-level-only 's|^\tfind "\$copy/packages" "\$copy/dl" -mindepth 1 -delete$|\tfind "$copy/packages" -maxdepth 1 -type f -delete|' seen_packages_left
	# builds from IPK_DIR again instead of the checked copy, and does not hash what it copied
	planted unchecked-copy 's|^\tcp -- "\$ipk" "\$copy/packages/"$|\tcp -- "$ipkdir"/nmbd_*.ipk "$copy/packages/"|;/the copied nmbd package differs from the verified one/d' seen_swapped_built FAKE_SWAP="$ipk"
	cp -- "$T/ipk.keep" "$ipk"
	planted write-outside-out '/^\tprintf .ssh key: /a\	cp -- "$stage/body" "$HOME/.nmb-ib-last"' seen_stray
}

setup
case_good
case_inputs
case_trace
case_after_build
case_signals
case_plants
if [ "$failed" -ne 0 ]; then
	echo 'imagebuilder-selftest: FAILED'
	exit 1
fi
echo 'imagebuilder-selftest: all cases passed'
