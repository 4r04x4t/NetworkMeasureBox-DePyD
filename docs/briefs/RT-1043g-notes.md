# RT-1043g notes: trial build of the minimal NMB image (measurement only)

Date 2026-11-19. Device TP-Link TL-WR1043ND v1, OpenWrt 22.03.7 ath79/generic, profile
`tplink_tl-wr1043nd-v1`. **None of these images is for flashing**: nothing was flashed, no router
was touched, no QEMU guest was started. Images stay in `~/nmb-work/RT-1043g/out/{a,b,c}/` and are
not committed.

## Inputs
- ImageBuilder `openwrt-imagebuilder-22.03.7-ath79-generic.Linux-x86_64.tar.xz`, sha256
  fba44e8dac5d7307a0b04686c1019b301fae08a67dc9e91309647b133c0cfc2d, checked against the publisher
  sha256sums in I-11 (the sha256sums signatures verified 2026-11-19 in I-11, gpg and usign). Unpacked in its own folder
  `~/nmb-work/openwrt-22.03.7/ib/`; only its own `make image` was run.
- nmbd .ipk from `tools/router/build.sh --no-test` at main 8755a5c:
  `nmbd_0.0.0~git8755a5c03d82_mips_24kc.ipk`, 672,971 B, sha256
  ea45bdc9e5e17b202aa6136ca1cfbb0f12c89a8a40ad5a7bd42799afd7fb5c2d (binary 1,835,199 B stripped,
  494,680 B xz-9e; router:test skipped with --no-test, unsigned).
- Packages: the ImageBuilder fetched the indexes (`Packages.gz` + `Packages.sig`) and the .ipk
  files only from `https://downloads.openwrt.org/releases/22.03.7/` (targets/ath79/generic/packages
  and packages/mips_24kc/{base,luci,packages,routing,telephony}); every URL in the three build logs
  is on that host. `repositories.conf` keeps `option check_signature` with the shipped key
  `keys/4d017e6f1ed5d616`.
- WSL note: the IB's `find -execdir` refuses a PATH with the Windows entries
  (`prepare_rootfs` Error 1 on the first try); the builds ran with
  `PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`, `nice -n 10`, `GOMAXPROCS=2`.

## Images
(a) `make image PROFILE=tplink_tl-wr1043nd-v1` (default). (b) `tools/router/imagebuilder.sh IB IPKDIR`
(main's recipe: -LuCI/uhttpd/lua, +WireGuard, +procd-ujail/seccomp, +nmbd). (c) the same with
`NMB_IB_PROFILE=minimal` (new minimal profile in imagebuilder.sh; the only other change there is
that the `make` line also expands the empty-by-default `MINIMAL` list).

Free overlay estimate: firmware partition 0x7C0000 = 124 erase blocks of 64 KiB; used = round up
(rootfs offset 0x22BE18 + squashfs bytes_used) to an erase block; kernel is 0x22BC18 = 2,276,376 B
in all three. The real rootfs_data also loses a few blocks to JFFS2 overhead and bad-block reserve:
this is an upper bound, not a measurement on the device.

| Image | sysupgrade bytes | squashfs bytes | blocks used / free | free overlay (est.) | packages | flashcheck -for openwrt-sysupgrade |
|---|---|---|---|---|---|---|
| a default  | 5,636,925 | 3,354,094 | 86 / 38 | 2,490,368 B | 109 | ACCEPTED, exit 0 |
| b recipe   | 6,226,749 | 3,933,793 | 95 / 29 | 1,900,544 B | 119 | ACCEPTED, exit 0 |
| c minimal  | 4,981,565 | 2,643,169 | 76 / 48 | 3,145,728 B | 95  | ACCEPTED, exit 0 |

Measured: b - a = +579,699 B squashfs (nmbd, WireGuard + 5 crypto kmods, udptunnel, wireguard-tools;
the -LuCI list removes nothing, LuCI is not in the default set). c - b = -1,290,624 B squashfs,
+19 free erase blocks.

sha256:
- a sysupgrade af04b16c37d923cb4baa1a90f6507a2b73c5a679644f194f1e3266dd57c04cc0
- a factory    35c4e0cf36358a29b8ea1be8a88a4140c35670ac6bb70a21f554c7e02946fd89
- b sysupgrade 0e088a5c3d20c083940fbcb47243e98d56dd8d305fb30bbcbd9bc6efb6273327
- b factory    0c423f076af1eecd6ef56a14fe9378ac8b1a7ac8ad3f78421a649ab3cc7ae0e6
- c sysupgrade 0debb02e1320b50185257585bedd24946423a9fe16514636053c863b9aca0192
- c factory    57a3e62f48cbcca097e01b6511491f077630a8edfe4a975394ebae612b60d269

(a) differs from the official sysupgrade (4f095632...c956): expected for a local IB run (build time,
squashfs order); `flashcheck compare` against the official file was not run (the official image was
not downloaded in I-11).

flashcheck: built from branch pkg/RT-1043f-prep (not on main) by `git archive` into the scratch
folder; all three report header v1, hw id 0x10430001, no bootloader, kernel gzip checksum correct,
TP-Link MD5 correct, OpenWrt metadata board tplink_tl-wr1043nd-v1, right only for the sysupgrade path.

## Keep / remove for the role "probe behind the main router" (image c)
Per-package effect: the compressed .ipk size from the IB `dl/` cache, an estimate of its squashfs
share (not built one by one); the measured total is the c - b line above.

| Package | Decision | Reason | .ipk bytes |
|---|---|---|---|
| kernel, base-files, busybox, procd, ubus, uci, libc, logd, fstools, mtd | keep | boot, config, logs, sysupgrade | - |
| netifd (+ busybox udhcpc) | keep | WAN/LAN addressing as a DHCP client behind the main router | - |
| odhcp6c | keep | IPv6 measurements need an address from RA/DHCPv6 | - |
| dropbear | keep | CLI and recovery access | - |
| firewall4, nftables, kmod-nft-offload | keep | inbound policy; kmod-nft-offload is a dependency of firewall4 (`-kmod-nft-offload` has no effect) | 5,301 |
| kmod-ath9k, kmod-cfg80211, iwinfo | keep | Wi-Fi survey stays possible; iwinfo is a dependency of kmod-cfg80211 in 22.03 (`-iwinfo` has no effect) | 7,212 |
| swconfig, kmod-gpio-button-hotplug | keep | switch ports, reset button for recovery | - |
| urandom-seed, urngd | keep | entropy for dropbear keys | - |
| kmod-wireguard, wireguard-tools | remove | WireGuard later (fix round 1): not added in the minimal profile | 37,652 + 27,312 |
| procd-ujail, procd-seccomp | keep | nmbd sandbox in its init script | - |
| nmbd | keep | the product, image-only | 672,971 |
| opkg | remove | owner: nmbd ships only inside the image, no packages on the overlay | 58,380 |
| ppp, ppp-mod-pppoe (+kmod-ppp, pppoe, pppox, slhc) | remove | the probe is not the PPPoE dialler | 115,176 + 10,738 + 38,876 |
| dnsmasq | remove | the main router serves DHCP/DNS (see recovery note) | 127,999 |
| odhcpd-ipv6only | remove | no RA/DHCPv6 server on a probe | 39,612 |
| wpad-basic-wolfssl (+libwolfssl) | remove | replaced by wpa-supplicant-mini (fix round 1) | 395,750 + 528,062 |
| wpa-supplicant-mini | add | station-only WPA/WPA2-PSK, no wolfSSL, no AP (fix round 1) | 217,151 |
| kmod-usb2, kmod-usb-ledtrig-usbport (+usb-core, ehci, phy, nls-base) | keep | restored to the default set (fix round 1) | 9,570 + 3,953 + 126,470 |
| uboot-envtools | remove | nothing in NMB writes the U-Boot env; never wanted on the probe | 13,970 |
| uclient-fetch, libustream-wolfssl, ca-bundle (+libuclient) | remove | updates are whole images; nmbd links no TLS on the router | 7,833 + 4,822 + 124,259 + 10,025 |
| luci*, uhttpd, lua*, rpcd | not present | not in the 22.03.7 default set; main's `-` list is a no-op | 0 |

Risks to judge before any flashing package:
- Without dnsmasq a PC on a LAN port gets no lease; recovery needs a static address on the PC in
  the OpenWrt default LAN subnet (or failsafe mode). wpa-supplicant-mini is station-only, so there is no Wi-Fi AP way in.
- Without opkg the probe cannot add a package; every change is a new image.
- Without uclient-fetch `sysupgrade` takes only a local file (scp then sysupgrade).

## NMB identity (proposal only, no files/ overlay yet)
- `/etc/banner`: "NetworkMeasureBox" with NMB version and the OpenWrt base (22.03.7 r20341-591b7e93d3).
- Hostname `nmb-probe` in `/etc/config/system` (uci-defaults script).
- `/etc/nmb_release` (NMB_VERSION, NMB_COMMIT, BASE=OpenWrt 22.03.7); leave `/etc/openwrt_release`
  untouched so sysupgrade and board checks keep working.
- Later via the IB `FILES=` overlay, in a package of its own.

## Not done / open
- No image booted (ath79 has no QEMU machine; malta is a different board).
- Per-package effect only estimated from .ipk sizes; overlay only estimated.
- router:test not run for this .ipk (--no-test); .ipk unsigned.
- Signature of the IB sha256sums: verified 2026-11-19 in I-11 (gpg + usign-equivalent), see the I-11 record on pkg/I-11.

## Fix round 1 (2026-11-19): owner decisions applied to the recipe, image c NOT rebuilt

Recipe change in `tools/router/imagebuilder.sh` (NMB_IB_PROFILE=minimal only; image b unchanged):
- Wi-Fi: `+wpa-supplicant-mini` (station-only WPA/WPA2-PSK, internal crypto: its Depends are
  hostapd-common, libc, libnl-tiny1, libubus only, no wolfSSL; 217,151 B .ipk). Chosen over
  `wpad-basic` (380,297 B, also no wolfSSL) because the probe needs no AP. `-wpad-basic-wolfssl`
  stays. Station config (uplink SSID/PSK) is not part of this round.
- USB restored: `kmod-usb2`, `kmod-usb-ledtrig-usbport` (back to the default set).
- USB storage: `kmod-usb-storage` (+kmod-scsi-core), `kmod-fs-vfat` (+kmod-nls-utf8),
  `kmod-nls-cp437`, `kmod-nls-iso8859-1`, `block-mount` (hotplug mount and fstab), `dosfstools`.
- USB tethering only: `kmod-usb-net-rndis`, `kmod-usb-net-cdc-ether`, `kmod-usb-net-cdc-ncm`
  (+kmod-usb-net, kmod-mii). No QMI/MBIM, usb-modeswitch, ipheth.
- WireGuard later: `kmod-wireguard`, `wireguard-tools` no longer added in the minimal profile.
- `uboot-envtools` stays out. The owner's condition "builds and boots in the trial" is only half
  met: the image built (round 0), but ath79 cannot be booted in QEMU. Boot stays open for the
  device step.

**Build blocked (resolved in the rebuild below):** the ImageBuilder `dl/` cache lacks these .ipk files (all present in the cached
indexes): wpa-supplicant-mini, kmod-usb-storage, kmod-scsi-core, kmod-fs-vfat, kmod-nls-cp437,
kmod-nls-iso8859-1, kmod-nls-utf8, block-mount, dosfstools, kmod-usb-net, kmod-usb-net-rndis,
kmod-usb-net-cdc-ether, kmod-usb-net-cdc-ncm, kmod-mii. Downloading beyond the cache was not
allowed this round, so `make image` was not run (it would fetch them). No new sysupgrade, no new
squashfs, no flashcheck verdict; SHA256SUMS in `out/` is unchanged (still round 0).

Estimate only (from .ipk sizes, not built): +652,025 B added (the list above plus the restored USB
base 126,470 B), -98,306 B removed (WireGuard, wireguard-tools, udptunnel4/6, crypto libs
chacha20/poly1305/curve25519/kpp, assuming nothing else uses them): net about +554 KB, about 9
erase blocks. Round-0 c had 48 free blocks (3,145,728 B), so about 39 blocks, about 2.5 MB free
overlay (upper bound): the owner's 1 MiB minimum should hold, to be confirmed by the build. Largest
costs: wpa-supplicant-mini 217 KB, USB core/EHCI/PHY/nls-base 126 KB, kmod-scsi-core 83 KB,
dosfstools 71 KB, kmod-fs-vfat 46 KB.

## Rebuild of image c (2026-11-19, after the owner's download approval)

Owner approval 2026-11-19 ("yes, both"): the 14 missing .ipk files from
`downloads.openwrt.org/releases/22.03.7` only. Before the run `repositories.conf` had six `src/gz` lines,
all under `https://downloads.openwrt.org/releases/22.03.7/` (targets/ath79/generic/packages and
packages/mips_24kc/{base,luci,packages,routing,telephony}), plus the local `file:packages`, and
`option check_signature` set. Run: `NMB_IB_PROFILE=minimal GOMAXPROCS=2 PATH=<no Windows entries>
nice -n 10 tools/router/imagebuilder.sh IB IPKDIR` (gate.sh count 1 before and right before), exit 0.
All 26 URLs in the log are on `https://downloads.openwrt.org/releases/22.03.7/`; opkg printed "Signature
check passed." for the indexes. The six index signatures were also checked independently: each
gunzipped `Packages` against its `.sig` with the 22.03 usign key `4d017e6f1ed5d616` (Ed25519 via
`openssl pkeyutl -verify -rawin`): all six "Signature Verified Successfully".

Fetched (`dl/` listing before vs after: exactly these 14, nothing else); size and SHA-256 compared with
the `Size:`/`SHA256sum:` lines of the signed index named in the third column: all 14 MATCH.

| .ipk | bytes | feed | sha256 |
|---|---|---|---|
| block-mount_2022-06-02-93369be0-2 | 23,396 | core | e06a87d6bf6ff29c02f48a0029d192f0a8daa722b66b329ad6a115b43852319f |
| dosfstools_4.2-2 | 70,632 | packages | a986aa133089bdb9dff53cd78c638a1bca38a5d32f0d4754401e38d09edec41d |
| kmod-fs-vfat_5.10.221-1 | 46,383 | core | 1ed24af98b6b58e08b933b7400a7d0c3c0cb66e8daec30ac6f9d0b0232f6b416 |
| kmod-mii_5.10.221-1 | 4,369 | core | 738b57ca90b4c257035d9fdde12f894eb93693780cf9287d7c2d150778d777b9 |
| kmod-nls-cp437_5.10.221-1 | 2,897 | core | 71b156b5705db24b1bbefaf0491b76286662bc70f8cbb21440917010e17b4f28 |
| kmod-nls-iso8859-1_5.10.221-1 | 2,537 | core | e9245f8588156d697ae723c68ce02343f766208d610cec45258bead4141d3b53 |
| kmod-nls-utf8_5.10.221-1 | 1,818 | core | 8dec85d6a334f6049634956ca75fa037e06b5aa4ef7e430417171dabe05c63a4 |
| kmod-scsi-core_5.10.221-1 | 82,574 | core | f901a216d6a0096fdd7f64a48e342c19fed43c37c101195286ebb8d8307dd9a7 |
| kmod-usb-net-cdc-ether_5.10.221-1 | 4,523 | core | 7b5a1386d4c66e5771f9bf741a918afa01346ccbc037e7a1366c7cb33ffea5e5 |
| kmod-usb-net-cdc-ncm_5.10.221-1 | 11,731 | core | 7108169f9e8b6d181faa4d736dc45e99a68cd5b53aaa32988b210ff4b15c7424 |
| kmod-usb-net-rndis_5.10.221-1 | 5,404 | core | 083350709877e54381d612b6fc15195a664138ec2282db16465572a55873df87 |
| kmod-usb-net_5.10.221-1 | 13,242 | core | 42ff70b5ac99e46611912bd972665886ebcb58ea078e9ade7893211a0b90c625 |
| kmod-usb-storage_5.10.221-1 | 25,375 | core | 3b0efffa3050e03f7880f23f28e24bb5b4d1fe351e2e870a75ef72f87317adbe |
| wpa-supplicant-mini_2022-01-16-cff80b4f-21.3 | 217,151 | base | 0c8077b9e4736e239baacfab07f2baafcaadc4d0801a59a691c85b0e4e5f8d22 |

(all `_mips_24kc.ipk`.) nmbd .ipk unchanged (ea45bdc9...5c2d, main 8755a5c, --no-test, unsigned).

Result (round-0 c moved to `out/c-round0/`, new c in `out/c/`, `out/SHA256SUMS` regenerated, old file kept
as `out/SHA256SUMS.round0`):

| Image | sysupgrade bytes | squashfs bytes | blocks used / free | free overlay (est.) | packages | flashcheck |
|---|---|---|---|---|---|---|
| c round 0 | 4,981,565 | 2,643,169 | 76 / 48 | 3,145,728 B | 95 | ACCEPTED openwrt-sysupgrade |
| c rebuild | 5,374,781 | 3,066,381 | 82 / 42 | 2,752,512 B | 106 | ACCEPTED openwrt-sysupgrade (exit 0), REFUSED stock-webui (exit 1) |

squashfs at 0x22BE18 (kernel 0x22BC18 unchanged), bytes_used from the superblock = rootfs_len in the
header. c rebuild - c round 0 = +423,212 B squashfs, -6 erase blocks (estimate was about +554 KB, -9).
Free overlay upper bound 2,752,512 B = 2.625 MiB, above the owner's 1 MiB minimum by 1.625 MiB (an
estimate from erase blocks; JFFS2 overhead not subtracted; not measured on the device).

sha256: c sysupgrade 98dbf35842dffc29c9c5125dcb0a0404616465eddc22f6368d5f66ded9b882b6,
c factory 64ba725ecfd85cbb75790124603be1e69d62c9ca047523bb3e2688c749c9ec68,
c manifest 88f9ca4261e7cf599ea68c0e8d1bb7cfb3ac0dfd1dd3d2243171f32b5350e4ff.

Manifest (106 lines): has wpa-supplicant-mini (Depends hostapd-common, libc, libnl-tiny1, libubus20220601:
no wolfSSL), kmod-usb-storage, kmod-scsi-core, kmod-fs-vfat, kmod-nls-cp437, kmod-nls-iso8859-1,
kmod-nls-utf8, block-mount, dosfstools, kmod-usb-net-rndis, kmod-usb-net-cdc-ether, kmod-usb-net-cdc-ncm,
kmod-usb-net, kmod-mii, kmod-usb2 (+usb-core, ehci, phy-ath79-usb, nls-base), kmod-usb-ledtrig-usbport, nmbd.
`grep -i` for wolfssl, wireguard, uboot, dnsmasq, wpad, mbedtls, openssl, opkg, ppp: no match. Versus round 0
it drops kmod-wireguard, wireguard-tools, kmod-udptunnel4/6, kmod-crypto-kpp and crypto-lib
chacha20/chacha20poly1305/curve25519/poly1305, and adds the 15 USB/storage/tethering entries and
wpa-supplicant-mini.

flashcheck: rebuilt from pkg/RT-1043f-prep (c1e2ac2) by `git archive` into the scratch folder,
`CGO_ENABLED=0 go build`; header v1, hw id 0x10430001, boot length 0, kernel gzip checksum correct,
TP-Link MD5 correct, OpenWrt metadata board tplink_tl-wr1043nd-v1; "ACCEPTED for the path
openwrt-sysupgrade only"; for `-for stock-webui` "REFUSED: a sysupgrade image is not for the path
stock-webui".

Still open: no boot (ath79 has no QEMU machine), Wi-Fi station config not in the image, router:test not
run for the .ipk, nothing signed, nothing flashed.

## Recovery without dnsmasq (plain)
The image has no DHCP server. A PC plugged into a LAN port gets **no address**. To reach the probe:
set the PC by hand to a static address in the OpenWrt LAN subnet (for example 192.168.1.2/24,
the probe is 192.168.1.1), then `ssh root@192.168.1.1`. If the config is broken, use failsafe
mode (press the reset button while booting when the LED flashes; failsafe also runs at
192.168.1.1 with no DHCP), so the static PC address is needed there too.
