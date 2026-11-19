#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2016 # "a && b || usage"; sed texts are worker lines
# hotplug-repair (brief RT-1043a3 9.6, A3-R44, A3-R45): NMB's data stick hook and worker of
# tools/router/image-files run through the 22.03.7 rootfs's own hotplug-call and busybox, in a copy
# of the rootfs entered with chroot inside a user namespace (unshare --map-auto: uid 372 exists
# there), binaries through the host's qemu-mips binfmt entry. mount, umount and fsck.fat are
# recording stubs; the sticks are FAT16/FAT32 images made with mkfs.fat (clean, dirty bit set),
# one with another label and one that is not FAT. The cases are in hotplug-cases.sh.
# Usage: tools/router/hotplug-selftest.sh --rootfs DIR
# Exit: 0 all cases passed, 1 a case failed, 2 usage or environment.
set -euo pipefail

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || { echo 'usage: hotplug-selftest.sh --rootfs DIR' >&2; exit 2; }
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS HERE
[ -x "$ROOTFS/bin/busybox" ] && [ -x "$ROOTFS/sbin/hotplug-call" ] || { echo "$ROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }
command -v mkfs.fat >/dev/null || { echo 'mkfs.fat is needed' >&2; exit 2; }
unshare --map-auto --map-root-user true 2>/dev/null || { echo 'unshare --map-auto (subuid range) is needed' >&2; exit 2; }

T=$(mktemp -d)
# files of uid 372 inside are owned by a subuid outside: remove them from inside the namespace
trap 'unshare --map-auto --map-root-user rm -rf -- "$T"' EXIT
R="$T/r"

# fat_images DIR: clean and dirty FAT16/FAT32 sticks labelled NMB-DATA, another label, no FAT.
fat_images() {
	local d=$1
	mkfs.fat -F 16 -n NMB-DATA -C "$d/clean16" 16384 >/dev/null
	mkfs.fat -F 32 -n NMB-DATA -C "$d/clean32" 66000 >/dev/null 2>&1
	mkfs.fat -F 16 -n OTHER -C "$d/other" 16384 >/dev/null
	head -c 1048576 /dev/zero >"$d/notfat"
	cp -- "$d/clean16" "$d/dirty16"
	cp -- "$d/clean32" "$d/dirty32"
	printf '\x01' | dd of="$d/dirty16" bs=1 seek=$((0x25)) conv=notrunc status=none
	printf '\x01' | dd of="$d/dirty32" bs=1 seek=$((0x41)) conv=notrunc status=none
}

# variant NAME SEDEXPR: a planted worker; the sed must change it.
variant() {
	sed "$2" "$HERE/image-files/usr/libexec/nmb-data-worker" >"$R/test/$1"
	if cmp -s "$HERE/image-files/usr/libexec/nmb-data-worker" "$R/test/$1"; then
		echo "worker variant $1 changed nothing" >&2
		exit 2
	fi
}

stubs() {
	rm -f -- "$R/bin/mount" "$R/bin/umount"
	cat >"$R/bin/mount" <<'EOF'
#!/bin/sh
# recording mount: the vfat options make every file nmb 0700, so the stub makes nmb/ that way
echo "mount $*" >>/test/rec.order
mkdir -p "$6/nmb" && chown 372:372 "$6/nmb" && chmod 0700 "$6/nmb"
echo "$5 $6 vfat $4 0 0" >>/proc/mounts
EOF
	cat >"$R/bin/umount" <<'EOF'
#!/bin/sh
echo "umount $*" >>/test/rec.order
sed -i '\| /mnt/nmb-data |d' /proc/mounts
rm -rf /mnt/nmb-data/nmb
EOF
	cat >"$R/usr/sbin/fsck.fat" <<'EOF'
#!/bin/sh
# fsck.fat stub: mode from /test/fsck.mode; clears the dirty bit at /test/dirty.off when asked
echo "fsck $* $$" >>/test/rec.order
dev=$2
clear_bit() {
	off=$(cat /test/dirty.off)
	v=$(dd if="$dev" bs=1 skip="$off" count=1 2>/dev/null | hexdump -v -e '1/1 "%u"')
	v=$((v & 254))
	printf "\\$(printf %o "$v")" | dd of="$dev" bs=1 seek="$off" conv=notrunc 2>/dev/null
}
case "$(cat /test/fsck.mode)" in
clear1) clear_bit; echo 'Dirty bit is set. Fs was not properly unmounted'; exit 1 ;;
clear4) clear_bit; exit 4 ;;
clear0) clear_bit; exit 0 ;;
keep0) exit 0 ;;
sleep) exec sleep 30 ;;
esac
exit 8
EOF
	chmod 0755 -- "$R/bin/mount" "$R/bin/umount" "$R/usr/sbin/fsck.fat"
}

cp -a -- "$ROOTFS" "$R"
chmod -R u+w -- "$R"
cp -a -- "$HERE/image-files/." "$R/"
mkdir -p -- "$R/test/img" "$R/tmp/run" "$R/dev" "$R/proc"
cp -- "$HERE/image-files/usr/libexec/nmb-data-worker" "$R/test/worker.orig"
variant worker.limit3 's/^readonly FSCK_LIMIT=300$/readonly FSCK_LIMIT=3/'
variant worker.limit30 's/^readonly FSCK_LIMIT=300$/readonly FSCK_LIMIT=30/'
variant worker.fatinv 's/if \[ "\$(le16 22)" = 0 \]; then/if [ "$(le16 22)" != 0 ]; then/'
variant worker.umask 's/umask=0077/umask=0022/'
variant worker.nouid 's/VFAT_OPTS="uid=\$NMB_ID,/VFAT_OPTS="/'
fat_images "$R/test/img"
stubs
cp -- "$HERE/hotplug-cases.sh" "$R/test/cases.sh"
rc=0
unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/cases.sh || rc=$?
if [ "$rc" -ne 0 ]; then
	echo 'hotplug-selftest: FAILED'
	exit 1
fi
echo 'hotplug-selftest: all cases passed'
