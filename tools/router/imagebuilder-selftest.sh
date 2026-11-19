#!/usr/bin/env bash
# shellcheck disable=SC2015 # "check && pass || fail": pass is a printf and never fails
# Self-test of the NMB image recipe tools/router/imagebuilder.sh (brief RT-1043a3 6.2, 9.1, 9.4,
# 9.5.1; package RT-1043a3-3) against a fake ImageBuilder and a fake make, with throw-away keys
# made at test time in a temporary folder (an ssh key pair by ssh-keygen, a usign pair by
# openssl); no real key, no network, no real ImageBuilder. Every case prints PASS or FAIL.
# Cases: good run (staged files, modes, login, identity, package list, BIN_DIR, ib-clean),
# key-not-in-log, key-not-in-argv, key-not-in-tree, staging-removed (exit, failing make,
# SIGTERM), stale-staging, out-folder, the input refusals of 6.2, the key refusals of K4, the
# xtrace refusals of K3, the fake make that echoes the key; and two planted recipes (xtrace check
# removed, EXIT trap removed) that the cases must catch.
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

# tplink_image FILE: a synthetic image with a TP-Link v1 header (fw_length 0x7C0000, squashfs at
# 0x22BE18, 2 MiB long) that fits the size rule.
tplink_image() {
	head -c 4096 /dev/zero >"$1"
	printf '\x01\x00\x00\x00' | dd of="$1" bs=1 seek=0 conv=notrunc status=none
	printf '\x00\x7c\x00\x00' | dd of="$1" bs=1 seek=$((0x7c)) conv=notrunc status=none
	printf '\x00\x22\xbe\x18\x00\x20\x00\x00' | dd of="$1" bs=1 seek=$((0x88)) conv=notrunc status=none
}

# setup: fake ImageBuilder, its archive, the signed .ipk, the ssh test key, fake make and grep.
setup() {
	mkdir -p -- "$T/ib/target/linux/ath79" "$T/ib/packages" "$T/ipk" "$T/keys" "$T/bin" "$T/tmp"
	echo 'fake ImageBuilder' >"$T/ib/Makefile"
	echo 'an older nmbd left by an earlier run' >"$T/ib/packages/nmbd_0.0.0~gitold_mips_24kc.ipk"
	tar -C "$T" -cf "$T/ib.tar" ib
	ibsum=$(sha256sum -- "$T/ib.tar")
	ibsum=${ibsum%% *}
	usign_pair "$T/keys" nmb
	usign_pair "$T/keys" other
	ipk="$T/ipk/nmbd_0.0.0~20261119083000.g6c21c6fc4bc7_mips_24kc.ipk"
	echo 'package body' >"$ipk"
	printf 'nmb-ipk-manifest 1\nfile %s\nsize %s\nsha256 %s\n' "${ipk##*/}" "$(stat -c %s -- "$ipk")" \
		"$(sha256sum -- "$ipk" | cut -d' ' -f1)" >"$ipk.manifest"
	"$IPKTOOL_REAL" sign -key "$T/keys/nmb.sec" -in "$ipk.manifest" -out "$ipk.manifest.sig"
	ssh-keygen -q -t ed25519 -N '' -C 'someone@somehost' -f "$T/keys/ssh"
	cut -d' ' -f2 <"$T/keys/ssh.pub" >"$T/keys/body"
	ssh-keygen -q -t ed25519 -N '' -C '' -f "$T/keys/priv"
	ssh-keygen -q -t dsa -N '' -f "$T/keys/dss" 2>/dev/null || printf 'ssh-dss AAAAB3NzaC1kc3MAAAA= x\n' >"$T/keys/dss.pub"
	fake_tools
	find "$T/ib" -printf '%P %s %T@ %m\n' | sort >"$T/ib.list"
}

fake_tools() {
	cat >"$T/bin/make" <<'EOF'
#!/usr/bin/env bash
# fake make: records argv, keeps a copy of FILES, writes a root.squashfs into the ImageBuilder it
# was given (as the real one does in KDIR) and two images with a fitting TP-Link header.
set -euo pipefail
printf '%s\n' "$@" >"$FAKE_DIR/make.argv"
dir='' files='' bin=''
for a in "$@"; do
	case "$a" in
	FILES=*) files=${a#FILES=} ;;
	BIN_DIR=*) bin=${a#BIN_DIR=} ;;
	esac
done
prev=''
for a in "$@"; do [ "$prev" = -C ] && dir=$a; prev=$a; done
rm -rf -- "$FAKE_DIR/seen"
cp -a -- "$files" "$FAKE_DIR/seen"
mkdir -p -- "$dir/build_dir/target-x/linux-y"
tar -C "$files" -cf - . | xz >"$dir/build_dir/target-x/linux-y/root.squashfs"
case "${FAKE_MAKE:-ok}" in
fail) echo 'fake make fails'; exit 3 ;;
echo-key) cat -- "$files/etc/dropbear/authorized_keys" ;;
sleep) sleep 30 ;;
esac
v=$(find "$dir/packages" -name 'nmbd_*_mips_24kc.ipk' -printf '%f\n' | sed 's/^nmbd_//; s/_mips_24kc\.ipk$//')
[ "$(printf '%s\n' "$v" | wc -l)" -eq 1 ] || v=stale
{
	printf 'nmbd - %s\nprocd-ujail - 1\n' "$v"
	[ "${FAKE_MAKE:-ok}" != seccomp ] || printf 'procd-seccomp - 1\n'
} >"$bin/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1.manifest"
for k in sysupgrade factory; do
	cp -- "$FAKE_DIR/image.bin" "$bin/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-$k.bin"
done
echo 'fake make done'
EOF
	cat >"$T/bin/grep" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$@" >>"$FAKE_DIR/argv.log"
exec /usr/bin/grep "$@"
EOF
	cat >"$T/bin/ipktool" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$@" >>"\$FAKE_DIR/argv.log"
exec "$IPKTOOL_REAL" "\$@"
EOF
	chmod 0755 -- "$T/bin/make" "$T/bin/grep" "$T/bin/ipktool"
	tplink_image "$T/image.bin"
}

# recipe [ENV=VALUE...] -- ARGS...: runs the recipe with the fakes; output in $T/run.out, rc in rc.
recipe() {
	local -a envs=()
	while [ "$1" != -- ]; do envs+=("$1"); shift; done
	shift
	rc=0
	env PATH="$T/bin:$PATH" FAKE_DIR="$T" TMPDIR="$T/tmp" NMB_IPKTOOL="$T/bin/ipktool" "${envs[@]}" \
		"$@" >"$T/run.out" 2>&1 || rc=$?
}

# args OUT [overrides]: the standard argument list.
std_args() {
	local out=$1
	shift
	printf '%s\n' "$T/ib" "$T/ipk" --pub "$T/keys/nmb.pub" --ib-archive "$T/ib.tar" --ib-sha256 "$ibsum" \
		--out "$out" --ssh-key "$T/keys/ssh.pub" "$@"
}

run_std() {
	local out=$1
	shift
	local -a a
	mapfile -t a < <(std_args "$out")
	recipe "$@" -- "$RECIPE" "${a[@]}"
}

no_body() { ! /usr/bin/grep -rqF -f "$T/keys/body" -- "$@" 2>/dev/null; }
staging_left() { [ -n "$(find "$T/tmp" -maxdepth 1 -name 'nmb-ib-stage.*')" ]; }

case_good() {
	rm -f -- "$T/argv.log"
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
	ib_clean
}

identity_checks() {
	local s=$1 bad=''
	/usr/bin/grep -qx "NMB_VERSION='0.0.0~20261119083000.g6c21c6fc4bc7'" "$s/etc/nmb_release" || bad+=' nmb_release-version'
	/usr/bin/grep -qx "NMB_COMMIT='6c21c6fc4bc7'" "$s/etc/nmb_release" || bad+=' nmb_release-commit'
	/usr/bin/grep -qx "NMB_BOARD='tplink,tl-wr1043nd-v1'" "$s/etc/nmb_release" || bad+=' board'
	/usr/bin/grep -qF '0.0.0~20261119083000.g6c21c6fc4bc7' "$s/etc/banner" || bad+=' banner'
	/usr/bin/grep -qF 'NetworkMeasureBox' "$s/etc/banner.failsafe" || bad+=' banner.failsafe'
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
	[ "$(sed -n 's/^BIN_DIR=//p' "$T/make.argv")" = "$(realpath "$T/out1")" ] && pass bin-dir || fail bin-dir 'BIN_DIR is not --out'
}

# ib_clean (K1b): the original ImageBuilder is unchanged and has no root.* of the run; nothing of
# the run is left in TMPDIR.
ib_clean() {
	local now
	now=$(find "$T/ib" -printf '%P %s %T@ %m\n' | sort)
	if [ "$now" != "$(cat "$T/ib.list")" ] || [ -n "$(find "$T/ib" -name 'root.*')" ] || [ -n "$(ls -A "$T/tmp")" ]; then
		fail ib-clean 'original ImageBuilder changed or run files left'
	else
		pass ib-clean
	fi
}

# refused NAME ARGS...: the recipe must fail (rc != 0), make no image and leave no staging.
refused() {
	local name=$1 out="$T/out-$1"
	shift
	"$@"
	if [ "$rc" -eq 0 ] || [ -n "$(find "$out" -name '*.bin' 2>/dev/null)" ] || staging_left || ! no_body "$T/run.out"; then
		fail "$name" "accepted or left something (rc $rc): $(head -c 300 "$T/run.out")"
	else
		pass "$name"
	fi
}

with_args() {
	local name=$1
	shift
	local -a a
	mapfile -t a < <(std_args "$T/out-$name")
	local i
	for ((i = 0; i < ${#a[@]}; i++)); do
		case "${a[$i]}" in
		"$1") a[i]=$2 ;;
		esac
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
	refused out-in-tree with_args out-in-tree "$T/out-out-in-tree" "$TREE/build/nmb-ib-out"
	mkdir -m 0755 -- "$T/out-open"
	refused out-folder-mode with_args out-folder-mode "$T/out-out-folder-mode" "$T/out-open"
}

case_trace() {
	local -a a
	mapfile -t a < <(std_args "$T/out-x")
	refused xtrace-bash-x recipe -- bash -x "$RECIPE" "${a[@]}"
	refused xtrace-shellopts recipe SHELLOPTS=xtrace -- "$RECIPE" "${a[@]}"
	printf 'set -x\n' >"$T/bashenv"
	refused xtrace-bash-env recipe BASH_ENV="$T/bashenv" -- "$RECIPE" "${a[@]}"
	refused key-echoed-by-make recipe FAKE_MAKE=echo-key -- "$RECIPE" "${a[@]}"
	/usr/bin/grep -q 'key found in the build log' "$T/run.out" && [ ! -e "$T/out-x/build.log" ] &&
		pass key-echo-caught || fail key-echo-caught 'echoed key not reported or log kept'
	refused failing-make recipe FAKE_MAKE=fail -- "$RECIPE" "${a[@]}"
	refused removed-package-in-image recipe FAKE_MAKE=seccomp -- "$RECIPE" "${a[@]}"
}

case_signals() {
	local -a a
	mapfile -t a < <(std_args "$T/out-sig")
	env PATH="$T/bin:$PATH" FAKE_DIR="$T" TMPDIR="$T/tmp" NMB_IPKTOOL="$T/bin/ipktool" FAKE_MAKE=sleep \
		"$RECIPE" "${a[@]}" >"$T/run.out" 2>&1 &
	local pid=$! n=0
	until [ -e "$T/make.argv" ] && [ "$(sed -n 's/^BIN_DIR=//p' "$T/make.argv")" = "$(realpath -m "$T/out-sig")" ]; do
		sleep 0.2
		n=$((n + 1))
		[ "$n" -lt 100 ] || break
	done
	kill -TERM "$pid"
	wait "$pid" || true
	pkill -f "^sleep 30$" -P "$(pgrep -f "$T/bin/make" | head -n 1)" 2>/dev/null || true
	staging_left && fail staging-removed-sigterm 'staging left after SIGTERM' || pass staging-removed-sigterm
	mkdir -p -- "$T/tmp/nmb-ib-stage.OLD" "$T/tmp/nmb-ib-stage.NEW"
	touch -d '2 days ago' -- "$T/tmp/nmb-ib-stage.OLD"
	run_std "$T/out-stale"
	[ ! -e "$T/tmp/nmb-ib-stage.OLD" ] && [ -e "$T/tmp/nmb-ib-stage.NEW" ] &&
		pass stale-staging || fail stale-staging 'old staging survived or a recent one was removed'
	rm -rf -- "$T/tmp/nmb-ib-stage.NEW"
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

case_plants() {
	local p
	local -a a
	mapfile -t a < <(std_args "$T/out-p1")
	# the recipe never holds the key in a shell variable, so a trace cannot show it; the plant
	# prints the staged file instead, which key-not-in-log must see
	# shellcheck disable=SC2016 # the sed text is the planted recipe line
	p=$(plant print-key '/^\tprintf .ssh key: /a\	cat -- "$f/etc/dropbear/authorized_keys"') || { fail plant-print-key 'plant failed'; return; }
	recipe -- "$p" "${a[@]}"
	no_body "$T/run.out" && fail plant-print-key 'the printed key was not seen: key-not-in-log proves nothing' || pass plant-print-key-caught
	mapfile -t a < <(std_args "$T/out-p2")
	p=$(plant trap 's/^\ttrap cleanup EXIT$/\t:/') || { fail plant-trap 'plant failed'; return; }
	recipe -- "$p" "${a[@]}"
	staging_left && pass plant-trap-caught || fail plant-trap 'staging check did not see the missing trap'
	find "$T/tmp" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
}

setup
case_good
case_inputs
case_trace
case_signals
case_plants
if [ "$failed" -ne 0 ]; then
	echo 'imagebuilder-selftest: FAILED'
	exit 1
fi
echo 'imagebuilder-selftest: all cases passed'
