# Image record: TP-Link TL-WR1043ND v1 (OpenWrt 22.03.7 ath79/generic and TP-Link stock 3.13.15)

Package I-10 (work plan section 5.4, step 2: the first router port, owner decision 2026-11-18). Method: work plan
5.1 (read only on the PC, copies in fresh empty folders, no root, no loop mounts, files treated as untrusted data).
Nothing was flashed or booted on hardware. Each value names the command that produced it; a value that could not
be read says "not determined" and why. Only lists, versions and checksums are recorded; no file taken out of an
image (OpenWrt or TP-Link) is in this repository (porting plan 7H).

- Date: 2026-11-18. Where: dev PC, WSL2 Ubuntu, no root.
- Material (read only): `~/src/NMB-depythonization-firmwares/routers/tplink-tl-wr1043nd-v1/`.
- Work folder: `~/nmb-work/I-10/` (`in/` copies of the OpenWrt images, `x/` unpack, `stock/` stock copy and unpack, `web/` publisher lists).
- Abbreviations used below: `$R` = `~/nmb-work/I-10/x/root` (unsquashfs output), `vmlinux` = decompressed kernel.

## 1. Files and checksums

Command: `sha256sum`; publisher list `curl -s https://downloads.openwrt.org/releases/22.03.7/targets/ath79/generic/sha256sums`
(fetched 2026-11-18; content treated as data).

| File | Size (bytes) | SHA-256 | Check |
| :--- | ---: | :--- | :--- |
| `openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-factory.bin` | 8,126,464 | `b2fbbcbdb6dc45e37728b76a56c59a56d01918a7229bca72d66706880e6e883a` | OK, equals publisher list |
| `openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin` | 6,095,179 | `4f095632e7b511673757e52c0282842ec2675cfcc50752af3f7b9be479dec956` | OK, equals publisher list |
| `stock-tplink/TL-WR1043ND_V1_140319.zip` | 4,980,893 | `5909036add486dcb57f22d706ba974190a46b07904437cae1e215e64f1cc11c2` | TP-Link publishes no checksum; equals the material README |
| (in the zip) `wr1043nv1_en_3_13_15_up_boot(140319).bin` | 8,258,048 | `981c46797884c2696c2beb8660bddd7059a2b6f0312ef77e15fd64dcc848e8d6` | no publisher value |

## 2. Version and build

`cat $R/etc/openwrt_release`: OpenWrt 22.03.7, revision r20341-591b7e93d3, target ath79/generic, arch `mips_24kc`.
Squashfs creation date 2024-07-15 22:25:54 (binwalk).

## 3. Layout and header (factory vs sysupgrade)

`binwalk` on both images: gzip (lzma-loader) at 0x200, LZMA kernel at 0x2040 (uncompressed 7,624,744 bytes),
squashfs 4.0 xz at 0x22BE18 (3,797,546 bytes, 1351 inodes, block 256 KiB).

TP-Link v1 header, `xxd -l 0x100` (fields at 0x40 and 0x74..0x94):

| Field | factory | sysupgrade |
| :--- | :--- | :--- |
| vendor / version string | `OpenWrt` / `r20341-591b7e93d3` | same |
| hw_id / hw_rev | 0x10430001 / 1 | same |
| kernel load / entry | 0x80060000 / 0x80060000 | same |
| fw_length | 0x7C0000 | 0x7C0000 |
| kernel ofs / len | 0x200 / 0x22BC18 | same |
| rootfs ofs / len | 0x22BE18 / 0x39F22A | same |
| boot ofs / len | 0 / 0 (no bootloader) | 0 / 0 |
| MD5 field (0x4c) | differs | differs |

`cmp factory sysupgrade`: the first difference is at byte 77 (the MD5 field); the bodies are the same image.
The factory image is padded with 0xFF to 8,126,464 bytes; the sysupgrade image ends after the rootfs with the
OpenWrt metadata (`fwtool` JSON: `supported_devices` `tplink,tl-wr1043nd-v1`, `tl-wr1043nd`, version 22.03.7) and
a signature block that is the build placeholder "# fake certificate" (`tail -c +6074435 sysupgrade.bin | strings`).

## 4. Flash layout (from the device tree in the kernel)

DTB found at offset 0x74414C of `vmlinux` (search for `d00dfeed`), `dtc -I dtb -O dts`: model "TP-Link TL-WR1043ND v1";
partitions:

| Partition | Offset | Size | Note |
| :--- | :--- | :--- | :--- |
| `u-boot` | 0x000000 | 0x020000 (128 KiB) | read-only; never written. `nvmem-cells` with `macaddr@1fc00` (`reg = <0x1fc00 0x06>`): the device MAC; `eth@19000000` and `wmac@180c0000` take `mac-address` from it |
| `firmware` | 0x020000 | 0x7D0000 (8,192,000) | `tplink,firmware`: split into kernel, rootfs, rootfs_data at run time |
| `art` | 0x7F0000 | 0x010000 (64 KiB) | read-only; Wi-Fi calibration only (`mtd-cal-data` at 0x1000) |

Total flash 8 MiB (sum of the partitions).

## 5. Free flash after install

Computed, not measured: the image (header + kernel + rootfs) ends at 0x22BE18 + 0x39F22A = 0x5CB042 inside
`firmware`. Rounded up to the next 64 KiB erase block (erase size assumed 64 KiB, the usual for this SPI NOR; not
read from the image): `rootfs_data` from 0x5D0000 to 0x7D0000 = **0x200000 = 2,097,152 bytes raw JFFS2**. Usable
space for an NMB package is lower by JFFS2 overhead and by the default config files; the real `df /overlay`
figure is **not determined** (needs the device or a boot, both outside this package).

## 6. RAM

**32 MB**, from the publisher: OpenWrt commit `f5cb556d4f` "treewide: Disable building 32M RAM devices" in
the `openwrt-23.05` history of `target/linux/ath79/image/generic-tp-link.mk` (GitHub API, fetched 2026-11-18),
which set `DEFAULT := n` on this device (`curl -sL https://github.com/openwrt/openwrt/commit/f5cb556d4f.diff`). Low-RAM notice: OpenWrt wiki "8/64 warning", https://openwrt.org/supported_devices/864_warning (fetched 2026-11-18; it recommends more than 32 MB). The device tree has no `memory` node (RAM is probed by the kernel).
Free RAM after boot: **not determined** (no measurement on hardware; QEMU cannot emulate the AR9132 board).

## 7. Kernel

`strings vmlinux | grep "Linux version"`: Linux 5.10.221, GCC 11.2.0 (OpenWrt), binutils 2.37, built 2024-07-15.
opkg `kernel` 5.10.221-1-2183c0da82cf7f227aeb28af12597c52 (`$R/usr/lib/opkg/status`).

Config: **not determined as a file**: no IKCONFIG (`strings vmlinux | grep -c IKCFG` = 0). The OpenWrt target
config for 22.03 ath79 was not fetched. Indicators from `strings vmlinux` (count of hits; a hit shows the code is
present, not the exact option): bridge 127, 802.1Q VLAN 1, bonding 3, jffs2 270, squashfs 36, overlay 125,
ag71xx 7, IPv6 152, WireGuard 0, `tun: Universal` 0, netem/HTB 0. So bridge, VLAN, IPv6, overlay, jffs2 are
built in; WireGuard, TUN and traffic shaping are not in the kernel or the installed modules (would be extra
kmods, which take flash).

## 8. Modules and firmware

`ls $R/lib/modules/5.10.221/` (67 `.ko` files, `ls $R/lib/modules/5.10.221/*.ko | wc -l`): ath, ath9k, ath9k_common, ath9k_hw, mac80211, cfg80211, compat;
nf_conntrack, nf_nat, nf_tables, nfnetlink, nf_flow_table(_inet/_ipv4/_ipv6), nft_* (chain_nat, counter, ct, fib,
fib_inet/ipv4/ipv6, flow_offload, hash, limit, log, masq, nat, numgen, objref, quota, redir, reject*), nf_reject_*,
nf_log_*, nf_defrag_*; ppp_async, ppp_generic, pppoe, pppox, slhc; usbcore, usb-common, ehci-hcd, ehci-platform,
ehci-fsl, fsl-mph-dr-of, ledtrig-usbport; gpio-button-hotplug; crypto (cmac, hmac, seqiv, drbg, jitterentropy_rng,
sha256_generic, libsha256, crc32c_generic, libcrc32c, crc-ccitt); nls_base.
Firmware: `ls -R $R/lib/firmware`: only `regulatory.db` (ath9k needs no firmware blob; calibration comes from `art`).

## 9. Switch and Wi-Fi

- Switch: Realtek **RTL8366RB**, DTS `compatible = "realtek,rtl8366rb"`, bit-banged SMI on GPIO 18/19, reset line.
  Driver: OpenWrt swconfig driver built into this kernel (`strings vmlinux`: "Realtek RTL8366RB ethernet switch
  driver version 0.2.4", also RTL8366S 0.2.2 and `rtl8366_smi`); configured with `swconfig` (`$R/sbin/swconfig`).
  `$R/etc/board.d/02_network`: `switch0` ports "1:lan" "2:lan" "3:lan" "4:lan" "0:wan" "5@eth0" (single CPU port,
  WAN as VLAN on eth0). From 23.05 on the driver is the package `kmod-switch-rtl8366rb` (DEVICE_PACKAGES, see 14).
- Wi-Fi: AR9132 built-in WMAC (`qca,ar9130-wmac` at 0x180C0000), driver ath9k (modules above), wpad-basic-wolfssl
  (hostapd + wpa_supplicant), `iw`, `iwinfo`.
- Ethernet: ag71xx (in kernel).

## 10. Init, C library, package manager

- Init: procd (`$R/sbin/procd`, `$R/etc/inittab` `::sysinit:/etc/init.d/rcS S boot`), with ujail and seccomp.
- C library: musl 1.2.3 (opkg `libc` 1.2.3-4; `qemu-mips-static -L $R $R/lib/libc.so` prints "musl libc (mips-sf)
  Version 1.2.3"); loader `/lib/ld-musl-mips-sf.so.1` (soft float).
- Package manager: opkg; 140 packages installed (`grep -c ^Package: $R/usr/lib/opkg/status`); feeds in
  `$R/etc/opkg/distfeeds.conf` point to downloads.openwrt.org 22.03.7 `mips_24kc`.

## 11. Busybox

busybox 1.35.0-5 (opkg). Applets present as links (`find $R -type l -lname '*busybox'`, 116): `[ [[ ash awk basename
brctl cat chgrp chmod chown chroot clear cmp cp crond crontab cut date dd df dirname dmesg du echo egrep env expr
false fgrep find flock free fsync grep gunzip gzip halt head hexdump hwclock id ifconfig ip kill killall less ln lock
logger login ls md5sum mkdir mkfifo mknod mkswap mktemp mount mv nc netmsg netstat nice nslookup ntpd passwd pgrep
pidof ping ping6 pivot_root poweroff printf ps pwd readlink reboot reset rm rmdir route sed seq sh sha256sum sleep
sort start-stop-daemon strings swapoff swapon switch_root sync sysctl tail tar tee test time top touch tr traceroute
traceroute6 true udhcpc umount uname uniq uptime vi wc which xargs yes zcat`. Note: `ip` is the busybox applet,
not iproute2.

## 12. Tools present

`ls $R/{bin,sbin,usr/bin,usr/sbin}` and `find $R -name <tool>`: nft (nftables-json, firewall4), dnsmasq, wpad
(hostapd/wpa_supplicant links), iw, iwinfo, pppd (+ppp-mod-pppoe), odhcpd-ipv6only, odhcp6c, dropbear, uhttpd +
LuCI, ubus, uci, swconfig, mtd, sysupgrade, fw_printenv/fw_setenv, uclient-fetch (wget link), ucode, lua 5.1,
jsonfilter, usign. Not present: iproute2 `ip`/`tc`, ethtool, curl, tcpdump.

## 13. How an update is written

`sysupgrade` (`$R/sbin/sysupgrade`) with the sysupgrade image: metadata checked by `fwtool`, then written to the
`firmware` MTD partition by `mtd`; config kept unless `-n`. First install from stock: the factory image through
the TP-Link web upgrade (same hw_id 0x10430001). No A/B: a failed write leaves the device on U-Boot (recovery
needs serial or TFTP; not tested here).

## 14. OpenWrt support status of newer releases

Commands: `curl -s https://downloads.openwrt.org/releases/<v>/targets/ath79/{generic,tiny}/sha256sums | grep -i wr1043nd`
and the device definition in `target/linux/ath79/image/generic-tp-link.mk` (raw.githubusercontent.com,
openwrt/openwrt, branches openwrt-22.03, -23.05, -24.10, -25.12, main), fetched 2026-11-18.

| Release | v1 image built? | Source definition |
| :--- | :--- | :--- |
| 22.03.7 | yes (generic) | defined, no `DEFAULT := n` |
| 23.05.0, 23.05.6 | no (only v2, v3, v4 in generic; none in tiny) | defined, `DEFAULT := n`; `kmod-switch-rtl8366rb` in DEVICE_PACKAGES (already there before f5cb556d4f, which added only the `DEFAULT := n` line) |
| 24.10.0, 24.10.5, 24.10.8 | no | same (`DEFAULT := n`) |
| 25.12.6 | no | same (`DEFAULT := n`) |
| main | — | same (`DEFAULT := n`); DTS `ar9132_tplink_tl-wr1043nd-v1.dts` still present |

So the device stays in the source tree (ath79/generic, not tiny) but the buildbots stop building it from 23.05
because of 32 MB RAM (commit `f5cb556d4f`). A newer image is possible only as a self build (ImageBuilder/source
with the device enabled); whether it then fits and runs is not determined.

## 15. Stock firmware (the way back, porting plan 7H)

`7z l` the zip: `TL-WR1043ND(UN)_V1_140319/wr1043nv1_en_3_13_15_up_boot(140319).bin` (8,258,048 bytes, dated
2014-03-19) and TP-Link's upgrade PDF. `xxd` header and `binwalk`:

- Outer TP-Link v1 header: vendor "TP-LINK Technologies", version "ver. 1.0", hw_id 0x10430001 rev 1, kernel load
  0x80002000 / entry 0x801AE000, fw_length 0x7E0200, kernel ofs 0x200 len 0xCA63A, rootfs ofs 0x100000 len
  0x6C0000, **boot ofs 0 len 0x1C310: the file carries a bootloader** (U-Boot 1.1.4, "Mar 19 2014", at 0x176A0).
- Size 8,258,048 = 0x200 header + 0x20000 boot area + 0x7C0000 firmware with a second TP-Link header at 0x20200.
- Kernel: gzip `vmlinux.bin` at 0x20400 (version not read). Rootfs: squashfs 3.1, big endian, LZMA, 545 inodes, at
  0x120200: **not unpacked** (vendor squashfs 3.x LZMA variant; no reader on the PC, work plan 5.1 missing tools),
  so the stock file list, kernel version and module vermagic are **not determined**.
- The inner header at 0x20200 (`xxd -s 0x20240`) is already firmware-only: hw_id 0x10430001, fw_length 0x7C0000,
  kernel ofs 0x200 len 0xCA63A, rootfs ofs 0x100000 len 0x6C0000, boot len 0.
- Rule for the way back: the bootloader part is never written (roadmap 6B.3); the `u-boot` partition also holds the
  device's own MAC (0x1FC00), another reason never to write it. Going back means writing only the firmware part:
  the stock file cut at 0x20200 (the firmware-only image with its own header) is enough to the `firmware` partition with `mtd`/`sysupgrade -F`; the exact procedure and tool are
  not determined here and belong to the RT-1043 package. Nothing from this closed firmware goes into the repository:
  only this list, the versions and the checksums.
- Licence: TP-Link proprietary with GPL parts; the GPL source release was not checked (not determined).
- 7H gaps under OpenWrt for this device: none found that need stock parts. Switch (rtl8366rb) and Wi-Fi (ath9k) are
  in OpenWrt; the Wi-Fi calibration comes from the device's own `art` partition and the MAC from the `u-boot` partition;
  neither is ever written.

## 16. QEMU

The userland runs under QEMU user mode: `qemu-mips-static -L $R $R/bin/busybox uname -m` prints `mips`; musl
`libc.so` prints its version; `nft --version` starts but fails on netlink ("Protocol not supported", expected in
user mode). Binaries: `file $R/bin/busybox` = ELF 32-bit MSB, MIPS32 rel2, interpreter `/lib/ld-musl-mips-sf.so.1`.
So NMB binaries for this target (Go `GOARCH=mips GOMIPS=softfloat`, musl or static) can be tested with
`qemu-mips` user mode against this rootfs. A full system boot of this board image is not possible
(`qemu-system-mips` has no AR9132 machine); a `malta` big-endian OpenWrt build would be a separate image, not
determined here. Nothing was booted.

## 17. Not determined

- Real free overlay space (`df`) and free RAM after boot: needs hardware.
- Full kernel config (no IKCONFIG; target config not fetched).
- Flash erase block size (assumed 64 KiB).
- Stock firmware contents (squashfs 3.1 LZMA reader missing), stock kernel version, TP-Link GPL release.
- Exact way-back procedure (RT-1043).
- Whether a self-built 23.05+ image fits the 8 MiB flash and 32 MB RAM.
