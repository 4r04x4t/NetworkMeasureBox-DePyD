# Router: the way back

How to get a TP-Link TL-WR1043ND v1 back to official OpenWrt 22.03.7 after the NMB image was flashed onto it.
Read all of it **before** the flash. Print it or keep it on the PC: during a recovery the router gives no
internet.

Status on 2026-11-26: written from the files of the running router (read over ssh, nothing changed), from the
OpenWrt 22.03.7 sources and from the repository's own records. **No step here has been run on this unit.**
What could not be confirmed is marked **[unconfirmed]** and listed in section 8.

## 0. The plain facts about this unit

- **There is one way back: OpenWrt itself.** Either the running system (`sysupgrade`, way A) or OpenWrt's
  failsafe mode (way B). Both need a kernel and a root file system that still start.
- The bootloader of this unit answered no TFTP recovery request in three tries (owner's probe, 2026-11-20).
  There is no 3.3 V serial adapter. So there is **no recovery below OpenWrt**.
- **A flash that does not reach failsafe leaves the unit dead** until someone opens it with a serial adapter
  or a clip programmer (section 5). A power cut during the write is the usual cause.
- With the NMB image, **failsafe takes only the ssh key built into that image**. No password works. A lost
  key, or an image built with the wrong key, is the same as no failsafe.
- The NMB image and the official image have **the same file name**
  (`openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin`). Only the folder and the
  SHA-256 tell them apart. Check the SHA-256 before every write.

Flash layout, read from `/proc/mtd` of this router:

| Partition | Name | Size (bytes) | Backup file | Same size | Written in recovery |
| :--- | :--- | ---: | :--- | :--- | :--- |
| mtd0 | `u-boot` | 131,072 (0x020000) | `mtd0-u-boot.bin` | yes | **never** |
| mtd1 | `firmware` | 8,192,000 (0x7D0000) | `mtd1-firmware.bin` | yes | by `sysupgrade`; by hand only in way C |
| mtd5 | `art` | 65,536 (0x010000) | `mtd5-art.bin` | yes | **never** |

mtd2 `kernel`, mtd3 `rootfs` and mtd4 `rootfs_data` are parts of mtd1, not extra space.

## 1. Before the flash: checklist

Do every point. If one fails, do not flash.

1. **Backups are there and whole.** On the PC:

   ```sh
   cd ~/nmb-work/tplink-backup-20261122 && sha256sum -c SHA256SUMS
   ```

   Four lines must end in `OK`: `mtd0-u-boot.bin`, `mtd1-firmware.bin`, `mtd5-art.bin`,
   `sysupgrade-config.tar.gz`. These files hold secrets of the router. Never publish or commit them. Keep a
   second copy on another disk.
2. **The official image is on the PC before the flash** (afterwards the router may give no internet).
   - URL: <https://downloads.openwrt.org/releases/22.03.7/targets/ath79/generic/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin>
   - Size: 6,095,179 bytes.
   - SHA-256: `4f095632e7b511673757e52c0282842ec2675cfcc50752af3f7b9be479dec956`
     (from <https://downloads.openwrt.org/releases/22.03.7/targets/ath79/generic/sha256sums>, read 2026-11-26).
   - Put it in a folder of its own, for example `~/nmb-work/way-back/`, and check it:

     ```sh
     sha256sum ~/nmb-work/way-back/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin
     ```

   - Use the `sysupgrade` file. The `factory` file is for the TP-Link web interface only.
3. **The ssh key of the NMB image works.** The private key is on the PC you will stand at, and the image set
   you flash has a `LOGIN-TEST` file that does not say `skipped`.
4. **Failsafe was tried once on this unit, on the official OpenWrt it runs now.** Do section 3 steps 1 to 4,
   log in, then type `reboot -f`. Nothing is written. Failsafe is the only net under the flash, and it has
   never been tried on this unit. If you cannot get into failsafe now, you will not get into it later.
5. **Cable.** The PC is on one of the LAN ports 1 to 4, not the WAN port. **Never flash over Wi-Fi.**
6. **Power.** Router and PC on stable power, the plug where nobody trips over it. No thunderstorm, no work on
   the house wiring. A laptop on battery is a good PC for this.
7. The PC can set a fixed address by hand (`192.168.1.2/24` and `192.168.243.2/24`, no gateway).
8. This document and the files of points 1 and 2 are on the PC itself, not on a network drive.

## 2. Way back A: the NMB image boots and ssh works

Use this when you can log in to the NMB system. It is the normal, safest way.

1. Log in. The NMB image answers on LAN ports 1 to 4, with the built-in key only:
   - `ssh root@192.168.243.1` with the PC set to `192.168.243.2/24`, or
   - the address your main router gave to the host `nmb`.
2. Copy the official image to the router's RAM (`-O` is needed: the router has no sftp server):

   ```sh
   scp -O ~/nmb-work/way-back/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin root@192.168.243.1:/tmp/official.bin
   ```

3. On the router, check the copy. The output must be the SHA-256 of section 1 point 2:

   ```sh
   sha256sum /tmp/official.bin
   ```

4. On the router, test, then flash without keeping the NMB settings:

   ```sh
   sysupgrade -T /tmp/official.bin && sysupgrade -n /tmp/official.bin
   ```

   - `-n` is required. The NMB settings (no password, DHCP client on the LAN) must not go into the official
     system.
   - **Never use `-F` here.** `-F` switches the image checks off. If `sysupgrade` refuses the official file,
     the file is wrong or damaged: stop and fetch it again. The only case for `-F` in this document is the
     note in way C.
5. What to expect:
   - The ssh session ends. The SYS LED blinks (about 2.5 times a second) while the flash is written.
   - **Do not touch the power for 5 minutes.** The write and the first boot together take a few minutes
     **[unconfirmed: not timed on this unit]**.
   - The router restarts by itself. The SYS LED blinks fast during the boot and is then **on, steady**.
6. The router is now a fresh official OpenWrt 22.03.7:
   - address `192.168.1.1`, DHCP server on (set the PC back to automatic, or to `192.168.1.2/24`);
   - `root` has **no password**, Wi-Fi is off. Keep it off every other network until step 8 is done.
   - ssh will warn that the host key changed. That is expected: `ssh-keygen -R 192.168.1.1`, and the same
     for `192.168.243.1`.
7. Restore the settings backup:

   ```sh
   scp -O ~/nmb-work/tplink-backup-20261122/sysupgrade-config.tar.gz root@192.168.1.1:/tmp/config.tar.gz
   ssh root@192.168.1.1 'sysupgrade -r /tmp/config.tar.gz && reboot'
   ```

8. After the restart the router has the settings of 2026-11-22 again: its address then was `192.168.1.1`,
   with the old password, ssh keys and host key (one more host key warning). Changes made after that day
   are not in the backup. Packages added with `opkg` are not in it either. Go to section 6.

## 3. Way back B: it boots, but ssh or the network settings are broken

Use this when the SYS LED shows a boot but no address answers. Failsafe starts OpenWrt from the read-only
part of the flash with a fixed address and ignores all saved settings.

1. PC on LAN port 1 to 4 by cable, fixed address `192.168.1.2`, netmask `255.255.255.0`, no gateway.
   Failsafe has no DHCP server. Nothing else on the router.
2. Pull the power plug, wait 5 seconds, plug it in.
3. Watch the SYS LED. When it starts to blink (5 times a second), press the **reset** button on the back
   briefly, again and again, about once a second. The window is only 2 seconds long. The QSS button on the
   front counts too. Short presses only.
4. Failsafe is reached when the SYS LED blinks **very fast** (10 times a second) and stays so. If the LED
   goes steady instead, the normal system started: go back to step 2.
5. Log in: `ssh root@192.168.1.1`.
   - NMB image: only with the key built into the image.
   - Official image: no password is asked.
   - The failsafe host key is new at every start. Remove the old one first: `ssh-keygen -R 192.168.1.1`.
6. Choose **one** of these.
   - **B1, repair the settings.** `mount_root`, then edit the files in `/etc/config/`, then `reboot -f`.
   - **B2, wipe the settings.** `firstboot -y && reboot -f`. The system starts as on its first boot. For
     the NMB image that is the NMB first boot (address `192.168.243.1`), not the official system.
   - **B3, go back to the official image.** Do not run `mount_root`. From the PC:

     ```sh
     scp -O ~/nmb-work/way-back/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin root@192.168.1.1:/tmp/official.bin
     ```

     On the router: `sha256sum /tmp/official.bin` (compare with section 1 point 2), then
     `sysupgrade -n /tmp/official.bin`. No `-F`. Then go on at way A step 5.
7. Leaving failsafe without a change: `reboot -f`.

Without a PC: on official OpenWrt, holding reset for 5 seconds or more while the system runs wipes the
settings, like B2. **[unconfirmed for the NMB image.]**

Failsafe does **not** help when the kernel or the read-only root file system is damaged: then the SYS LED
never starts to blink, and section 5 applies.

## 4. Way back C: the raw backup of mtd1

`mtd1-firmware.bin` is a copy of the whole `firmware` partition as it was on 2026-11-22: kernel, root file
system and the settings of that day in one piece. Its size (8,192,000 bytes) is exactly the size of the
`firmware` partition of this router.

**When it is right:** almost never. Way A or B3 with the official image, then the settings backup, gives
the same result with every check in place. Use C only when a root shell exists (normal or failsafe), and
`sysupgrade` of the official image fails for a reason that is not a wrong file. **C has never been run on
this unit [unconfirmed as a whole].**

Risks:

- `mtd` checks nothing. A wrong or cut file is written as it is, and the unit does not boot again.
- The file is 8.2 MB and must lie in RAM. The router has about 25 MB of usable RAM. If RAM runs out during
  the write, the write is cut. `sysupgrade` refuses the file (it has no OpenWrt metadata), so its checks
  cannot help.
- The system keeps running from the flash that is being overwritten. `sysupgrade` moves to RAM first;
  `mtd` by hand does not.
- A power cut during the write is as fatal as in any flash.

Steps, from failsafe (section 3 steps 1 to 5), without `mount_root`:

1. On the router: `free`. Go on only if the `available` column shows more than 12000 **[unconfirmed
   threshold]**.
2. From the PC:

   ```sh
   scp -O ~/nmb-work/tplink-backup-20261122/mtd1-firmware.bin root@192.168.1.1:/tmp/mtd1.bin
   ```

3. On the router: `sha256sum /tmp/mtd1.bin` and `ls -l /tmp/mtd1.bin`. The hash must be the one in
   `SHA256SUMS` on the PC, the size 8192000. If not: `rm /tmp/mtd1.bin`, stop.
4. On the router, type the partition **name**, never a number:

   ```sh
   mtd -r write /tmp/mtd1.bin firmware
   ```

5. Wait 5 minutes. If the router did not restart by itself, pull the plug once. It should come up with
   the settings of 2026-11-22 at `192.168.1.1`.

Note on `-F`: `sysupgrade -F -n /tmp/mtd1.bin` writes the same file from RAM. It is the only use of `-F`
this document knows, it is equally untried, and it is not recommended over step 4 without a test.

**Never write `u-boot` (mtd0) or `art` (mtd5).** `u-boot` is the bootloader and holds the unit's hardware
addresses; `art` is the Wi-Fi calibration of this one unit. A failed write of `u-boot` kills the unit at
once. OpenWrt marks both read-only, and no step in this document touches them. Their backups exist only
for a repair with a clip programmer (section 5). Never use `mtd -F`, `mtd erase` or `mtd unlock`.

## 5. What cannot be recovered without a serial adapter or a clip programmer

- **A `firmware` partition that does not boot into failsafe**: a write cut by a power loss, a wrong or
  damaged file forced in with `-F` or `mtd`, a kernel that does not start. Sign: the SYS LED never blinks
  after power-on. With a 3.3 V serial adapter the bootloader's console can load an image over TFTP; it is
  inside the case, on the board (`console=ttyS0,115200`). **[unconfirmed: pins and steps were not read.]**
- **A lost ssh key with the NMB image on the flash.** Normal mode and failsafe both want the key. Only the
  serial console gets in.
- **A damaged `u-boot`.** Nothing starts, the serial console is silent too. Only a clip programmer on the
  flash chip, writing `mtd0-u-boot.bin`, repairs it.
- **A damaged `art`.** The unit boots, but Wi-Fi is bad or gone. Only `mtd5-art.bin` brings it back, and
  the partition is read-only in OpenWrt: a programmer or a special build is needed.

None of these has happened. They are the reason for sections 0 and 1.

## 6. After going back: the check

Log in with `ssh root@192.168.1.1` and look at five things. `cat /etc/openwrt_release` says `22.03.7` and
`r20341-591b7e93d3`, and `ubus call system board` says `TP-Link TL-WR1043ND v1`. A PC on a LAN port gets an
address by DHCP and reaches the internet through the router. Wi-Fi is as it was before (`wifi status`; a
phone joins the old network with the old passphrase). The settings are restored: the old password or key
logs in, `uci show network` and `uci show wireless` show your values and not the defaults. `df -h /overlay`
shows about 2.0M in size with free space, and `logread | tail` shows no line repeating in a loop. If one
point fails, restore the settings again (way A step 7) before changing anything by hand.

## 7. Sources

| What | Source | Read |
| :--- | :--- | :--- |
| Release, board, partitions, RAM, overlay, `sysupgrade` and `mtd` options | this router over ssh, read only: `/etc/openwrt_release`, `/proc/mtd`, `ubus call system board`, `df`, `free`, `sysupgrade --help`, `mtd` | 2026-11-26 |
| Failsafe: 2 second window, any button, address `192.168.1.1`, LAN ports 1 to 4, ssh, leaving by `sysupgrade` | this router: `/lib/preinit/*`, `/etc/rc.button/failsafe`, `/etc/board.json` | 2026-11-26 |
| LED and blink rates, long reset press | this router: `/etc/diag.sh`, `/lib/functions/leds.sh`, `/etc/rc.button/reset`, `/proc/device-tree/aliases` | 2026-11-26 |
| Buttons, LEDs, partitions, read-only marks of `u-boot` and `art` | <https://raw.githubusercontent.com/openwrt/openwrt/v22.03.7/target/linux/ath79/dts/ar9132_tplink_tl-wr1043nd-v1.dts> | 2026-11-26 |
| Official image: name, size, SHA-256 | <https://downloads.openwrt.org/releases/22.03.7/targets/ath79/generic/sha256sums> and the file's HTTP header | 2026-11-26 |
| Backup files: names, sizes, checksums | `~/nmb-work/tplink-backup-20261122/SHA256SUMS`, `sha256sum -c` (contents not read) | 2026-11-26 |
| NMB image: key-only login, addresses, failsafe text, same file name | `docs/briefs/RT-1043a3-notes.md`, `tools/router/image-files/`, `tools/router/imagebuilder-selftest.sh` | 2026-11-26 |
| No TFTP recovery, no serial adapter | owner's probe of 2026-11-20, `docs/briefs/RT-1043a3-notes.md` | 2026-11-26 |
| OpenWrt failsafe guide | <https://openwrt.org/docs/guide-user/troubleshooting/failsafe_and_factory_reset> | **not readable** (bot protection) |
| OpenWrt device page | <https://openwrt.org/toh/tp-link/tl-wr1043nd> | **not readable** (bot protection) |

## 8. Not confirmed

- No step was run on this unit: not failsafe, not `sysupgrade` to the official image, not `sysupgrade -r`,
  not way C. Section 1 point 4 closes the first gap before the flash.
- The two OpenWrt wiki pages could not be read. The failsafe steps rest on the scripts of the router
  itself, which is the stronger source for this unit, but the wiki's device notes for v1 were not compared.
- Where the buttons sit (reset at the back, QSS at the front) is from memory of the model, not from a source.
  That both exist and both count is read from the router.
- Times (5 minutes) are a safe guess, not a measurement.
- Failsafe and the long reset press of the NMB image were read in its files, never run on hardware.
- Whether the NMB image has `sha256sum` and `mtd` was not checked in a built image. The official one has both.
- What is inside `sysupgrade-config.tar.gz` was not looked at (it holds secrets). That it restores address
  `192.168.1.1` and the login is taken from the router's state today.
- Way C: the RAM threshold, running `mtd` over the live root file system, and the `-F` note.
- Serial console pins and the bootloader's serial recovery steps.
