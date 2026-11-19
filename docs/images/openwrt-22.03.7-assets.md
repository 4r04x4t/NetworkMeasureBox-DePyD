# OpenWrt 22.03.7 assets (package I-11)

Downloaded 2026-11-19 from downloads.openwrt.org only (owner approval, commit `bdb4380`). Stored outside the
repository in `~/nmb-work/openwrt-22.03.7/` (one subfolder per file). Nothing was run from the downloads,
nothing was flashed, no QEMU guest was started.

## Files

Base URL: `https://downloads.openwrt.org/releases/22.03.7/targets/`

| File (URL below base) | Bytes | SHA-256 | Check |
| --- | --- | --- | --- |
| `ath79/generic/openwrt-imagebuilder-22.03.7-ath79-generic.Linux-x86_64.tar.xz` | 146,268,952 | `fba44e8dac5d7307a0b04686c1019b301fae08a67dc9e91309647b133c0cfc2d` | `sha256sum -c` OK against `ath79/generic/sha256sums` |
| `malta/be/openwrt-22.03.7-malta-be-vmlinux-initramfs.elf` | 20,802,400 | `47a80b289d53541eb9a283041487de68efd9508e49dd75099068f54070ac33b7` | `sha256sum -c` OK against `malta/be/sha256sums` |

Publisher lists fetched the same day (SHA-256 of the list files themselves):

| File | SHA-256 |
| --- | --- |
| `ath79/generic/sha256sums` | `4fe8b70bd2907a84cc1e2bddae6e334dd2aa9b4f3680c88ae9fae27891212d52` |
| `ath79/generic/sha256sums.asc` | `ca6fa1e9c0cb50dcb313e5a88c7abec2fdae6c5ace210003c1c176b014e04a1a` |
| `malta/be/sha256sums` | `40cad3079ae9f5ad6160f13362f2d905d4352bb041d74b82f4ddc0b1a2bb72a3` |
| `malta/be/sha256sums.asc` | `13d069b874512c648bddecf1d2b3415c83b89164cd92dbed1ee3fe0696a1db97` |

Cross-check with `docs/images/tplink-tl-wr1043nd-v1.md`: the factory (`b2fbbcbd...883a`) and sysupgrade
(`4f095632...c956`) lines in today's `ath79/generic/sha256sums` equal the values recorded there. The record had
no ImageBuilder or malta hash to compare.

Malta `sha256sums` also lists `openwrt-22.03.7-malta-be-vmlinux-initramfs.bin` (`d3020a59...e26f`) and
`openwrt-22.03.7-malta-be-vmlinux.elf` (no initramfs); not downloaded.

## Signature status: verified 2026-11-19 (gpg and usign), key trust via git.openwrt.org only

Owner approval 2026-11-19 ("yes, both"): fetch the 22.03 signing key from git.openwrt.org only.
Fetched with `curl --proto =https --max-redirs 0 -f` into a new empty folder
`~/nmb-work/openwrt-22.03.7/keys/fetch-2026-11-19/` (key files are not committed):

| File | URL | SHA-256 |
|---|---|---|
| `CD54E82DADB3684D.asc` | `https://git.openwrt.org/keyring/plain/gpg/CD54E82DADB3684D.asc` | `0501809e242be14e154cf3bf47a9f9170765e5ad60c4f688ccfccb03388f2511` |
| `usign-4d017e6f1ed5d616` | `https://git.openwrt.org/keyring/plain/usign/4d017e6f1ed5d616` | `f3c5fdf447d7c2743442e68077d60acc7c3e91754849e1f4b6be837b4204b7e2` |

Fingerprint check (`gpg --show-keys --with-subkey-fingerprints --with-colons`): primary
`BF856781A01293C8409ABE72CD54E82DADB3684D`, subkey `1FDFCF69F6FB7776B14DD61DAB3F404913AA0D5A` (matches the
expected fingerprint), uid "OpenWrt Build System (GnuPGP key for 22.03 release builds)
<pgpsign-22.03@openwrt.org>", created 2022-03-25, expired 2025-04-03 (epoch 1743673340).

gpg, temporary `GNUPGHOME` (`mktemp -d` in the scratchpad), `gpg --batch --status-fd 1 --verify sha256sums.asc sha256sums`:

| Folder | `sha256sums` SHA-256 | Result |
|---|---|---|
| `sums-ath79` | `4fe8b70bd2907a84cc1e2bddae6e334dd2aa9b4f3680c88ae9fae27891212d52` | `VALIDSIG 1FDF..0D5A`, made 2024-07-23 11:51:16 CEST, "Good signature" `[expired]` (`EXPKEYSIG`) |
| `sums-malta` | `40cad3079ae9f5ad6160f13362f2d905d4352bb041d74b82f4ddc0b1a2bb72a3` | `VALIDSIG 1FDF..0D5A`, made 2024-07-23 04:27:21 CEST, "Good signature" `[expired]` (`EXPKEYSIG`) |

The signatures are cryptographically valid and were made before the key expired; gpg flags them only because
the key has expired since. gpg reports no trust path (no web of trust was set up, by design).

usign: `usign`/`signify` are not installed and no system package was installed. The `.sig` files name key
`4d017e6f1ed5d616` (bytes 2..9 of the decoded signature). The usign key file (comment "Public usign key for 22.03
release builds") is byte-identical to `keys/4d017e6f1ed5d616` bundled in the ImageBuilder (same SHA-256). The
usign check was done with OpenSSL 3.0.13 instead: the 32-byte Ed25519 public key from the usign blob wrapped
in an SPKI DER header, the 64-byte signature from the `.sig` blob, `openssl pkeyutl -verify -rawin` over
`sha256sums` (usign signs the file bytes directly): `sums-ath79` "Signature Verified Successfully" (rc 0),
`sums-malta` "Signature Verified Successfully" (rc 0); a copy of `sums-malta/sha256sums` with one byte appended
fails (rc 1). This is an equivalent check, not a run of the usign tool itself.

Trust limit: the key itself is trusted only because it came from git.openwrt.org over HTTPS and its
fingerprint matches the one on `https://openwrt.org/docs/guide-user/security/signatures` (read earlier, same
operator). There is no independent web-of-trust path, no second host and no out-of-band check; a compromise of
the OpenWrt web infrastructure would not be detected by this check.

## ImageBuilder contents (listed, not run)

`tar -tJvf`: 4,512 entries, 580 executable files, 2 `.ipk` files bundled (the rest come from feeds at build
time). `make info` was not run; the profile was read as data from `.targetinfo`,
`target/linux/ath79/image/generic-tp-link.mk` and `include/target.mk` extracted into a separate folder.

Profile `tplink_tl-wr1043nd-v1` ("TP-Link TL-WR1043N/ND v1", SOC `ar9132`, `$(Device/tplink-8m)`,
`TPLINK_HWID := 0x10430001`, supported devices `tplink,tl-wr1043nd-v1 tl-wr1043nd`, image metadata yes).

Target `ath79/generic` Default-Packages (arch `mips_24kc`):

```
base-files ca-bundle dropbear fstools libc libgcc libustream-wolfssl logd mtd netifd opkg uci uclient-fetch
urandom-seed urngd busybox procd procd-ujail wpad-basic-wolfssl dnsmasq firewall4 nftables kmod-nft-offload
odhcp6c odhcpd-ipv6only ppp ppp-mod-pppoe kmod-gpio-button-hotplug swconfig kmod-ath9k uboot-envtools iwinfo
```

Profile packages (DEVICE_PACKAGES): `kmod-usb2 kmod-usb-ledtrig-usbport`. No LuCI, uhttpd or Lua in the
default set (they come only from the release's "luci" collection, not the ImageBuilder default).

## Malta big-endian initramfs kernel (read as data, not booted)

- `file`: ELF 32-bit MSB executable, MIPS32 rel2, static, stripped; `readelf -h`: entry `0x8082a838`, o32.
- Kernel: `Linux version 5.10.221 ... OpenWrt GCC 11.2.0 r20341-591b7e93d3 ... #0 SMP Mon Jul 15 22:25:54 2024`
  (same revision as the WR1043ND image).
- Machine for QEMU: `qemu-system-mips -M malta` (big-endian 32-bit), `-kernel` the `.elf`, `-nographic`.
- Console: serial `ttyS0` (string `console=ttyS0,%d...` in the kernel; OpenWrt malta default).
- RAM: not determined by boot; plan 256 MB (`-m 256`), within the 512 MB limit. Root is the built-in initramfs,
  so no disk is needed.
