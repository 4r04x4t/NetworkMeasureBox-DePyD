#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2016 # "a && b || usage"; sed texts are worker lines
# hotplug-repair (brief RT-1043a3 9.6, A3-R44, A3-R45): NMB's data stick hook and worker of
# tools/router/image-files run through the 22.03.7 rootfs's own hotplug-call and busybox, in a copy
# of the rootfs entered with chroot inside a user namespace (unshare --map-auto: uid 372 exists
# there), binaries through the host's qemu-mips binfmt entry. mount, umount and fsck.fat are
# recording stubs; the sticks are FAT16/FAT32 images made with mkfs.fat (clean, dirty bit set),
# one with another label and one that is not FAT. The cases are in hotplug-cases.sh.
# first-boot (brief 9.4): in the same copy, /etc/uci-defaults/90-nmb-identity under the image's own
# uci, on the board.json its own board_detect writes for this board and the configuration its own
# config_generate makes of it; the cases are in firstboot-cases.sh (a failure walked through every
# uci call of a boot) and firstboot-repair-cases.sh, run once with the script and then in parts with
# thirteen planted scripts, each of which must fail exactly the cases named for it (firstboot).
# uplink (brief RT-1043u 6.1, 6.2): in the same copy, 90-nmb-identity and then 91-nmb-uplink, the
# uplinks and the firewall around them: the cases of uplink-cases.sh and uplink-walk-cases.sh, what
# the image's fw4 prints for the result against fw-render.golden, that print loaded with the PC's
# nft into a private network namespace (fw-netns.sh), and the planted scripts; uplink-selftest.sh,
# sourced here, says what each part is.
# Wi-Fi (brief RT-1043u 6.3, 6.4): nmb-wifi and the Wi-Fi hook, wifi-selftest.sh, run at the end.
# mob and guard (brief RT-1043u 6.4): guard-selftest.sh, run at the end in a copy of its own.
# Usage: tools/router/hotplug-selftest.sh --rootfs DIR
# Exit: 0 all cases passed, 1 a case failed, 2 usage or environment.
set -euo pipefail

[ "$#" -eq 2 ] && [ "$1" = --rootfs ] || { echo 'usage: hotplug-selftest.sh --rootfs DIR' >&2; exit 2; }
ROOTFS=$2
HERE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly ROOTFS HERE
[ -x "$ROOTFS/bin/busybox" ] && [ -x "$ROOTFS/sbin/hotplug-call" ] || { echo "$ROOTFS is not the 22.03.7 rootfs" >&2; exit 2; }
command -v mkfs.fat >/dev/null || { echo 'mkfs.fat is needed' >&2; exit 2; }
# shellcheck source=tools/router/uplink-selftest.sh
. "$HERE/uplink-selftest.sh"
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
# Mode from /test/mount.mode: before (sleeps, then mounts), hang (the same, and a TERM does not
# end it), after (mounts, then sleeps), rootnmb (nmb/ comes out root-owned 0755, as if the uid
# option did nothing).
echo "mount $*" >>/test/rec.order
mode=$(cat /test/mount.mode)
[ "$mode" = hang ] && trap '' TERM
[ "$mode" = before ] || [ "$mode" = hang ] && sleep 8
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

# planted_firstboot NAME VARIANT RUN WANT: the first-boot cases RUN with a planted script: exactly
# the cases WANT (sorted, joined by blanks) must fail then.
planted_firstboot() {
	local out
	# shellcheck disable=SC2086 # RUN is a list of case names
	out=$(unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/firstboot.sh "/test/$2" $3) || true
	if [ "$(printf '%s\n' "$out" | sed -n 's/^FAIL \([^:]*\):.*/\1/p' | sort | paste -sd' ' -)" = "$4" ]; then
		echo "PASS plant-$1 (fails, as it must: $4)"
	else
		printf '%s\nFAIL plant-%s: not exactly these cases failed: %s\n' "$out" "$1" "$4"
		return 1
	fi
}

# firstboot: the first-boot cases (firstboot-cases.sh says what they are), then some of them
# again with planted scripts, each of which drops one rule of the script:
#   guard-removed            both markers set, and the script goes on all the same
#   guessed-name-marked      a guessed bridge name counts as the real one
#   stock-address-first      the stock address is taken away before lanfix is there (the old order)
#   no-gate                  the identity part does not ask whether lanfix is in flash and let in
#   no-read-back             lanfix is not read back after its batch
#   zone-not-checked         the lanfix marker is set though the firewall entry was not made
#   lan-batch-not-checked    the identity marker is set though its batch did nothing
#   unreadable-is-unset      a marker that cannot be read counts as not set
#   no-repair                a marked lanfix that is missing or not complete is not written again
#                            (fourth and fifth check, M2); the gate alone then keeps the stock address
#   no-repair-loose-gate     the same, and the gate does not ask whether lanfix is complete
#   guessed-keeps-marker     the repair on a guessed bridge name leaves the lanfix marker set
#   no-log-line              a boot that does not finish writes nothing to the system log
#   log-says-static          the log line calls a lan that is a DHCP client static
# shellcheck disable=SC2016 # the sed texts are lines of the script
firstboot() {
	local identity="$HERE/image-files/etc/uci-defaults/90-nmb-identity"
	local done_line='^\[ "\$nmb_id\$nmb_lf" = 11 \] && exit 0$'
	cp -- "$HERE/firstboot-cases.sh" "$R/test/firstboot.sh"
	cp -- "$HERE/firstboot-repair-cases.sh" "$R/test/firstboot-repair.sh"
	cp -- "$identity" "$R/test/identity.orig"
	cp -- "$ROOTFS/etc/config/firewall" "$R/test/firewall.orig"
	variant identity.noguard "s/$done_line/nmb_id=0; nmb_lf=0/" "$identity"
	variant identity.guessed '/^\[ "\$nmb_known" = 1 \] || nmb_end /d' "$identity"
	variant identity.stockfirst "/$done_line/a\\
uci -q batch <<UCI\\
set network.lan.proto='dhcp'\\
delete network.lan.ipaddr\\
commit network\\
UCI" "$identity"
	variant identity.nogate '/^# the stock address may go only/,/^$/d' "$identity"
	variant identity.noreadback '/^\tnmb_lanfix_ok || nmb_end /d' "$identity"
	variant identity.nozonecheck '/^\tnmb_in_zone "\$nmb_z" lanfix || nmb_end /d' "$identity"
	variant identity.nolancheck '/^nmb_line "\$nmb_net" "network\.lan\.proto=.dhcp." || nmb_end /,/network\.lan\.ipaddr=/d' "$identity"
	variant identity.readfail 's/^nmb_sys=\$(uci -q show system) || nmb_end .*$/nmb_sys=$(uci -q show system)/;/^case "\$nmb_sys" in \*"=system"\*) ;; \*) nmb_end .* ;; esac$/d' "$identity"
	variant identity.norepair 's/^\tnmb_lanfix_ok && nmb_make=0$/\tnmb_make=0/' "$identity"
	variant identity.loosegate '/^nmb_lanfix_ok || nmb_end /d' "$R/test/identity.norepair"
	variant identity.keepmarker 's/^\tif \[ "\$nmb_known" != 1 \] && \[ "\$nmb_lf" = 1 \]; then$/\tif false; then/' "$identity"
	variant identity.logstatic 's/lan is a DHCP client/lan has its static address/' "$identity"
	variant identity.nolog '/^\tlogger -t nmb-identity /d' "$identity"
	unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/firstboot.sh || return 1
	planted_firstboot guard-removed identity.noguard 'second-run walk-owner-fail repair-owner' \
		'lanfix-removed-by-owner-stays-removed second-run-changes-nothing walk-owner-settings-fail' || return 1
	planted_firstboot guessed-name-marked identity.guessed 'no-lan-device guessed-complete' \
		'guessed-name-with-a-complete-lanfix-keeps-the-stock-address no-lan-device-board-json no-lan-device-stock-bridge' || return 1
	planted_firstboot stock-address-first identity.stockfirst 'no-lan-device walk-fresh-half' \
		'no-lan-device-board-json no-lan-device-no-name-changes-nothing no-lan-device-stock-bridge walk-first-boot-half' || return 1
	planted_firstboot no-gate identity.nogate gate stock-address-kept-without-lanfix || return 1
	planted_firstboot no-read-back identity.noreadback half-fault lanfix-half-written-not-accepted || return 1
	planted_firstboot zone-not-checked identity.nozonecheck zone-fault lanfix-not-marked-without-zone-entry || return 1
	planted_firstboot lan-batch-not-checked identity.nolancheck identity-fault identity-not-marked-when-its-batch-fails || return 1
	planted_firstboot unreadable-is-unset identity.readfail 'unparsable walk-owner-silent' \
		'unparsable-system-first-boot-changes-nothing unparsable-system-owner-settings-kept walk-owner-settings-silent' || return 1
	planted_firstboot no-repair identity.norepair 'repair-tail repair-regenerated repair-removed repair-guessed batch-cut gate-netmask' \
		'lanfix-batch-cut-then-committed-is-remade lanfix-remade-after-network-file-lost-its-tail lanfix-remade-after-network-file-made-anew lanfix-remade-after-removal-with-the-identity-marker lanfix-remade-on-a-guessed-name-not-marked' || return 1
	planted_firstboot no-repair-loose-gate identity.loosegate gate-netmask stock-address-not-removed-while-lanfix-has-no-netmask || return 1
	planted_firstboot guessed-keeps-marker identity.keepmarker 'repair-guessed guessed-walk' \
		'lanfix-remade-on-a-guessed-name-not-marked walk-guessed-repair-kill' || return 1
	planted_firstboot no-log-line identity.nolog log ends-unfinished-with-one-log-line || return 1
	planted_firstboot log-says-static identity.logstatic log ends-unfinished-with-one-log-line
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
variant worker.nonmbcheck 's/^\tnmb_dir_ok || { reason/\ttrue || { reason/'
variant worker.mlimit3 's/^readonly MOUNT_LIMIT=60$/readonly MOUNT_LIMIT=3/'
variant worker.mlimit3fg '/^\tmount -t vfat/{s/ &$//;n;s/.*/\trc=$?; timed_out=0/;n;d}' "$R/test/worker.mlimit3"
variant worker.noundo 's/^\tis_mounted && umount "\$MNT"$/\t:/'
variant worker.noclaim 's/^\t\tok=1$/\t\tok=0/'
# a mount that hangs in the kernel cannot be killed: in these copies the worker's KILL is taken out,
# and the mount stub (mode hang) ignores the TERM
variant worker.nokill 's/^\t\tkill -KILL "\$child" 2>\/dev\/null$/\t\t:/'
variant worker.nokill.nonote 's/^stopped() { \[ "\$stop" = 1 \] || \[ -e "\$note" \]; }$/stopped() { [ "$stop" = 1 ]; }/' "$R/test/worker.nokill"
variant worker.nostale 's/^\tif \[ -n "\$at" \] && { /\tif false \&\& [ -n "$at" ] \&\& { /'
hook="$HERE/image-files/etc/hotplug.d/block/50-nmb-data"
cp -- "$hook" "$R/test/hook.orig"
variant hook.nocmdline 's|^\t\t\tif \[ "\$(tr .*cmdline.*$|\t\t\tif true; then|' "$hook"
variant hook.noumount 's|^\t\tumount -l "\$nmb_mnt"$|\t\t:|' "$hook"
variant hook.anydev 's|^\t\t\tif \[ "\$(tr .*cmdline.*$|\t\t\tif tr "\\000" " " <"/proc/$pid/cmdline" 2>/dev/null \| grep -q "^/bin/sh $nmb_worker "; then|' "$hook"
variant hook.nodevtype '/^\t\[ "\$DEVTYPE" = partition \] || exit 0$/d' "$hook"
variant hook.nodirty 's/^\tfor f in refused dirty; do$/\tfor f in refused; do/' "$hook"
variant hook.norepaired '/storage\.repaired/d' "$hook"
variant hook.nonote '/^\t: >"\/var\/run\/nmb-data\.\$DEVNAME\.stop"$/d' "$hook"
fat_images "$R/test/img"
stubs
cp -- "$HERE/hotplug-cases.sh" "$R/test/cases.sh"
rc=0
unshare --map-auto --map-root-user chroot "$R" /bin/sh /test/cases.sh || rc=$?
if [ "$rc" -ne 0 ]; then
	echo 'hotplug-selftest: FAILED'
	exit 1
fi
"$HERE/ntp-kick-cases.sh" || {
	echo 'hotplug-selftest: FAILED (clock kick cases, ntp-kick-cases.sh)'
	exit 1
}
firstboot || {
	echo 'hotplug-selftest: FAILED (first-boot cases)'
	exit 1
}
uplink || {
	echo 'hotplug-selftest: FAILED (uplink cases)'
	exit 1
}
# Wi-Fi (brief RT-1043u 6.3, 6.4): nmb-wifi and the Wi-Fi hook in their own copy of the rootfs,
# whose programs are recorders (wifi-selftest.sh says what each part is)
"$HERE/wifi-selftest.sh" --rootfs "$ROOTFS" || {
	echo 'hotplug-selftest: FAILED (Wi-Fi cases)'
	exit 1
}
# the tethering hook, the boot guard and the boot text (brief RT-1043u 6.4): a copy of their own
"$HERE/guard-selftest.sh" --rootfs "$ROOTFS" || {
	echo 'hotplug-selftest: FAILED (tethering hook and guard cases)'
	exit 1
}
echo 'hotplug-selftest: all cases passed'
