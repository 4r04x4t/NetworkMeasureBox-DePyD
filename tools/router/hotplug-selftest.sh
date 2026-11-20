#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2016 # "a && b || usage"; sed texts are worker lines
# hotplug-repair (brief RT-1043a3 9.6, A3-R44, A3-R45): NMB's data stick hook and worker of
# tools/router/image-files run through the 22.03.7 rootfs's own hotplug-call and busybox, in a copy
# of the rootfs entered with chroot inside a user namespace (unshare --map-auto: uid 372 exists
# there), binaries through the host's qemu-mips binfmt entry. mount, umount and fsck.fat are
# recording stubs; the sticks are FAT16/FAT32 images made with mkfs.fat (clean, dirty bit set),
# one with another label and one that is not FAT. The cases are in hotplug-cases.sh.
# first-boot (brief 9.4): in the same copy, /etc/uci-defaults/90-nmb-identity under the image's own
# uci on the configuration its own config_generate writes; the cases are in firstboot-cases.sh,
# run once with the script and once with its "done once" guard removed (that run must fail).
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

# variant NAME SEDEXPR [FILE]: a planted worker (or hook, with FILE); the sed must change it.
variant() {
	local src=${3:-$HERE/image-files/usr/libexec/nmb-data-worker}
	sed "$2" "$src" >"$R/test/$1"
	if cmp -s "$src" "$R/test/$1"; then
		echo "variant $1 changed nothing" >&2
		exit 2
	fi
}

stubs() {
	rm -f -- "$R/bin/mount" "$R/bin/umount"
	cat >"$R/bin/mount" <<'EOF'
#!/bin/sh
# recording mount: the vfat options make every file nmb 0700, so the stub makes nmb/ that way.
# Mode from /test/mount.mode: before (sleeps, then mounts), after (mounts, then sleeps), rootnmb
# (nmb/ comes out root-owned 0755, as if the uid option did nothing).
echo "mount $*" >>/test/rec.order
mode=$(cat /test/mount.mode)
[ "$mode" = before ] && sleep 8
mkdir -p "$6/nmb"
if [ "$mode" = rootnmb ]; then
	chmod 0755 "$6/nmb"
else
	chown 372:372 "$6/nmb" && chmod 0700 "$6/nmb"
fi
echo "$5 $6 vfat $4 0 0" >>/proc/mounts
[ "$mode" = after ] && sleep 8
exit 0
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
clear1)
	clear_bit
	echo 'Dirty bit is set. Fs was not properly unmounted'
	echo '/PRIVATE-NAME.TXT: Contains a free cluster. Assuming EOF. Corrected'
	exit 1
	;;
clear4) clear_bit; exit 4 ;;
clear0) clear_bit; exit 0 ;;
keep0) exit 0 ;;
sleep) exec sleep 30 ;;
esac
exit 8
EOF
	chmod 0755 -- "$R/bin/mount" "$R/bin/umount" "$R/usr/sbin/fsck.fat"
}

# firstboot: the first-boot cases, then the same cases with the guard line removed from the
# script: exactly the second-run case must fail then.
firstboot() {
	local identity="$HERE/image-files/etc/uci-defaults/90-nmb-identity" out
	cp -- "$HERE/firstboot-cases.sh" "$R/test/firstboot.sh"
	cp -- "$identity" "$R/test/identity.orig"
	cp -- "$ROOTFS/etc/config/firewall" "$R/test/firewall.orig"
	variant identity.noguard '/^\[ "\$(uci -q get system.nmb.identity)" = 1 \] && exit 0$/d' "$identity"
	# the board's LAN and WAN devices as board_detect writes them on the device (fixture)
	printf '%s\n' '{"model":{"id":"tplink,tl-wr1043nd-v1","name":"TP-Link TL-WR1043ND v1"},' \
		'"network":{"lan":{"device":"eth0.1","protocol":"static"},"wan":{"device":"eth0.2","protocol":"dhcp"}}}' >"$R/etc/board.json"
	unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/firstboot.sh || return 1
	out=$(unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/firstboot.sh /test/identity.noguard) || true
	if [ "$(printf '%s\n' "$out" | grep -c '^FAIL ')" = 1 ] && printf '%s\n' "$out" | grep -q '^FAIL second-run-changes-nothing'; then
		echo 'PASS plant-identity-guard-removed'
	else
		printf '%s\nFAIL plant-identity-guard-removed: the second-run case did not see the missing guard\n' "$out"
		return 1
	fi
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
variant worker.nouser0 's/^mount_point_ok() { \[ -n "\$(find "\$MNT" -maxdepth 0 -type d -user 0 -perm 0755)" \]; }$/mount_point_ok() { [ -n "$(find "$MNT" -maxdepth 0 -type d -perm 0755)" ]; }/'
variant worker.nonmbcheck 's/^\tnmb_dir_ok || {$/\ttrue || {/'
variant worker.fgmount '/^\tmount -t vfat/{s/ &$//;n;s/.*/\trc=$?; timed_out=0/;n;d}'
variant worker.noundo 's/^\t\tis_mounted && umount "\$MNT"$/\t\t:/'
variant worker.noclaim 's/^\t\tok=1$/\t\tok=0/'
hook="$HERE/image-files/etc/hotplug.d/block/50-nmb-data"
cp -- "$hook" "$R/test/hook.orig"
variant hook.nocmdline 's|^\t\t\tif \[ "\$(tr .*cmdline.*$|\t\t\tif true; then|' "$hook"
variant hook.noumount 's|^\t\tumount -l "\$nmb_mnt"$|\t\t:|' "$hook"
fat_images "$R/test/img"
stubs
cp -- "$HERE/hotplug-cases.sh" "$R/test/cases.sh"
rc=0
unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/cases.sh || rc=$?
if [ "$rc" -ne 0 ]; then
	echo 'hotplug-selftest: FAILED'
	exit 1
fi
firstboot || {
	echo 'hotplug-selftest: FAILED (first-boot cases)'
	exit 1
}
echo 'hotplug-selftest: all cases passed'
