#!/usr/bin/env bash
# The fakes of imagebuilder-selftest.sh (sourced by it; brief RT-1043a3 9.5.1): throw-away usign
# keys, a synthetic TP-Link image, the fake ImageBuilder archive, the fake package cache with a
# signed feed list, the copy of the recipe the cases run (with a recording stand-in for
# key-login-test.sh), the two real nmbd packages (fake_ipks), and the fake make, grep, ipktool, cp, mv, rm, mkdir, rmdir and cmp. Uses the self-test's T, TSV,
# HERE and IPKTOOL_REAL; sets ibsum.
set -euo pipefail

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

# fake_cache [DROPBEAR_VERSION [DROPBEAR_BODY [KEY]]]: IMAGEBUILDER_DIR with dl/: one gzip feed
# list signed with the feed key (or KEY) and a fake .ipk per listed package; a packages/ with a
# higher dropbear and a keys/ with another key, which nothing may read; in dl/ a link that no
# build may copy. The arguments make the list a replayed (older) or a changed one.
fake_cache() {
	local p f v dv=${1:-1-1} body=${2:-body of dropbear} key=${3:-feed}
	mkdir -p -- "$T/ib/dl" "$T/ib/packages" "$T/ib/keys"
	find "$T/ib/dl" -mindepth 1 -delete
	echo 'a higher dropbear' >"$T/ib/packages/dropbear_9999-1_mips_24kc.ipk"
	cp -- "$T/keys/other.pub" "$T/ib/keys/otherkey"
	echo 'a file outside the cache' >"$T/outside.ipk"
	ln -s -- "$T/outside.ipk" "$T/ib/dl/linked_1-1_mips_24kc.ipk"
	for p in dropbear base-files $(awk -F'\t' '!/^#/ && $2 == "add" && $1 != "nmbd" { print $1 }' "$TSV"); do
		v=1-1
		[ "$p" != dropbear ] || v=$dv
		f="${p}_${v}_mips_24kc.ipk"
		echo "body of $p" >"$T/ib/dl/$f"
		[ "$p" != dropbear ] || echo "$body" >"$T/ib/dl/$f"
		printf 'Package: %s\nVersion: %s\nFilename: %s\nSHA256sum: %s\nDescription: fake\n text\n\n' "$p" "$v" "$f" \
			"$(sha256sum -- "$T/ib/dl/$f" | cut -d' ' -f1)"
	done >"$T/list"
	"$IPKTOOL_REAL" sign -key "$T/keys/$key.sec" -in "$T/list" -out "$T/ib/dl/openwrt_base.sig"
	gzip -9nc "$T/list" >"$T/ib/dl/openwrt_base"
}

# recipe_copy: the recipe as the cases run it, in a tree of its own: its lock file is the test's
# (made by --update-lock from the fake packages), and key-login-test.sh is a recording stand-in,
# because the real one needs the image's MIPS dropbear (key-login-selftest.sh tests that one).
recipe_copy() {
	local d="$T/rt/tools/router"
	mkdir -p -- "$d"
	cp -a -- "$HERE/image-files" "$HERE/image-public" "$TSV" "$HERE/imagebuilder.sh" "$HERE/imagebuilder-out.sh" "$HERE/imagebuilder-lock.sh" "$d/"
	cat >"$d/key-login-test.sh" <<'EOF'
#!/usr/bin/env bash
# stand-in for key-login-test.sh: records its arguments; FAKE_LOGIN=fail refuses the image
printf '%s\n' "$@" >"$FAKE_DIR/make.login"
[ "${FAKE_LOGIN:-ok}" != fail ] || { echo 'stand-in login test: refused'; exit 1; }
echo 'stand-in login test: passed'
EOF
	chmod 0755 -- "$d/key-login-test.sh"
}

fake_make() {
	cat >"$T/bin/make" <<'EOF'
#!/usr/bin/env bash
# fake make: records argv, its -C folder, what packages/ and dl/ hold and the network devices it
# sees, keeps a copy of FILES, writes a root.squashfs and a root file system with FILES and a
# dropbear into the tree it was given (as the real one does in KDIR and TARGET_DIR), a manifest
# from the tree's feed list and two images with a TP-Link header. FAKE_MAKE selects one fault.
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
find "$dir/dl" -mindepth 1 -printf '%P %y\n' | sort >"$FAKE_DIR/make.dl"
awk 'NR > 2 { sub(/:.*/, "", $1); print $1 }' /proc/net/dev | sort | paste -sd' ' - >"$FAKE_DIR/make.net"
cp -p -- "$dir/Makefile" "$FAKE_DIR/make.tree.mode"
cat -- "$dir"/packages/nmbd_*.ipk 2>/dev/null | sha256sum | cut -d' ' -f1 >"$FAKE_DIR/make.ipksum"
rm -rf -- "$FAKE_DIR/seen"
cp -a -- "$files" "$FAKE_DIR/seen"
root="$dir/build_dir/target-x/root-fake"
mkdir -p -- "$dir/build_dir/target-x/linux-y" "$root/usr/sbin"
cp -a -- "$files/." "$root/"
[ "$mode" != root-key ] || echo 'ssh-ed25519 AAAA' >"$root/etc/dropbear/authorized_keys"
tar -C "$files" -cf - . | xz >"$dir/build_dir/target-x/linux-y/root.squashfs"
{
	printf 'x\0ssh-rsa\0rsa-sha2-256\0sk-ssh-ed25519%sopenssh.com\0' @
	[ "$mode" = no-ed25519 ] || printf 'ssh-ed25519\0'
} >"$root/usr/sbin/dropbear"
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
}

# fake_hold TOOL: a TOOL that stops where FAKE_HOLD says, so a case can signal or kill the recipe
# at a chosen point of publishing and end the right process. FAKE_HOLD is a list of specs
# "TOOL|PATTERN|WHEN" (no blank inside): the first call of TOOL whose arguments match the shell
# pattern *PATTERN* stops, once. WHEN: before (the call is made after the release), after (the
# call is made, then it stops), half (cp: 100 bytes of the source are written and that is all).
# Spec number N writes its pid to make.hold.N and make.pid and waits for make.release.N (a
# minute at most). cp also has FAKE_CP (the copy of the sysupgrade image into .incoming is wrong
# and cp says nothing: short = 100 bytes, flip = one byte changed), and cmp has FAKE_CMP_OUT (it
# calls the COMPLETE in --out different from the staged one).
fake_hold() {
	local real
	real=$(command -v "$1")
	cat >"$T/bin/$1" <<EOF
#!/usr/bin/env bash
n=0
for spec in \${FAKE_HOLD:-}; do
	n=\$((n + 1))
	IFS='|' read -r tool pat when <<<"\$spec"
	[ "\$tool" = $1 ] || continue
	# shellcheck disable=SC2254 # a pattern
	case "\$*" in *\$pat*) ;; *) continue ;; esac
	[ ! -e "\$FAKE_DIR/make.held.\$n" ] || continue
	: >"\$FAKE_DIR/make.held.\$n"
	rc=0 i=0
	case "\$when" in
	after) $real "\$@" || rc=\$? ;;
	half) head -c 100 -- "\${*: -2:1}" >"\${*: -1}" ;;
	esac
	echo "\$\$" >"\$FAKE_DIR/make.hold.\$n"
	echo "\$\$" >"\$FAKE_DIR/make.pid"
	until [ -e "\$FAKE_DIR/make.release.\$n" ] || [ "\$i" -ge 1200 ]; do
		sleep 0.05
		i=\$((i + 1))
	done
	[ "\$when" = before ] || exit "\$rc"
	break
done
if [ $1 = cp ] && [ -n "\${FAKE_CP:-}" ]; then
	case "\$*" in
	*/.incoming.*-squashfs-sysupgrade.bin)
		if [ "\$FAKE_CP" = short ]; then
			head -c 100 -- "\${*: -2:1}" >"\${*: -1}"
		else
			$real "\$@" && printf X | dd of="\${*: -1}" bs=1 seek=10 conv=notrunc status=none
		fi
		exit 0
		;;
	esac
fi
if [ $1 = cmp ] && [ -n "\${FAKE_CMP_OUT:-}" ]; then
	case "\${*: -1}" in */.incoming.*) ;; */COMPLETE) exit 1 ;; esac
fi
exec $real "\$@"
EOF
}

# fake_ipks (RT-1043b2a): two real nmbd packages of one name and version, made by "ipktool
# build" from the tree's package files, each with a signed manifest: $T/ipk-plain holds a
# program that prints a line, $T/ipk-fault one that calls crypto/rand (the 33 MB writable
# segment that did not start on the router). Both are built for the router's target.
fake_ipks() {
	local kind version=$1
	mkdir -p -- "$T/prog"
	printf 'package main\n\nimport "fmt"\n\nfunc main() { fmt.Println("plain") }\n' >"$T/prog/plain.go"
	printf 'package main\n\nimport (\n\t"crypto/rand"\n\t"fmt"\n)\n\nfunc main() {\n\tvar b [16]byte\n\t_, err := rand.Read(b[:])\n\tfmt.Println(b, err)\n}\n' >"$T/prog/fault.go"
	for kind in plain fault; do
		(cd -- "$TREE" && GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$T/prog/$kind" "$T/prog/$kind.go") ||
			{ echo "the $kind stand-in for nmbd did not build" >&2; exit 2; }
		mkdir -p -- "$T/ipk-$kind"
		"$IPKTOOL_REAL" build -bin "$T/prog/$kind" -files "$HERE/files" -control "$HERE/control" -version "$version" \
			-arch mips_24kc -mtime 0 -out "$T/ipk-$kind" >/dev/null
		rm -f -- "$T/ipk-$kind/Packages"
		"$IPKTOOL_REAL" sign -key "$T/keys/nmb.sec" -in "$T/ipk-$kind/nmbd_${version}_mips_24kc.ipk.manifest" \
			-out "$T/ipk-$kind/nmbd_${version}_mips_24kc.ipk.manifest.sig"
	done
}

# use_ipk KIND: IPK_DIR holds the plain or the fault package (file, manifest, signature).
use_ipk() {
	cp -- "$T/ipk-$1"/nmbd_* "$T/ipk/"
}

fake_tools() {
	fake_make
	local t
	for t in cp mv rm mkdir rmdir cmp; do fake_hold "$t"; done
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
	chmod 0755 -- "$T/bin/make" "$T/bin/grep" "$T/bin/ipktool" "$T/bin/cp" "$T/bin/mv" "$T/bin/rm" "$T/bin/mkdir" "$T/bin/rmdir" "$T/bin/cmp"
	tplink_image "$T/image.bin" 00200000
	# 0x22BE18 + 0x4A0000 ends in the block that leaves 15 erase blocks: under 1 MiB of overlay
	tplink_image "$T/image-big.bin" 004a0000
}
