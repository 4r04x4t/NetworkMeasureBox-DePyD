# Notes RT-1043a3: router fix package

Implementation notes of brief `docs/briefs/RT-1043a3.md`. The brief is split (section 15); this file gets one
section per part.

## Part RT-1043a3-1: init script and package

Branch `pkg/RT-1043a3-1` from main `9e46ea0`. Requirements: A3-R01..R05 (PC parts), R15, R16, R19, R21..R24,
R27..R34. Not here: the sandbox (a3-2: R06..R14, R25, R31, R42) and the image recipe (a3-3).

### Files

| File | Change |
| :--- | :--- |
| `tools/router/files/etc/init.d/nmbd` | jail `nmbd-jail requirejail` without namespace options, no mounts, no seccomp, no `env`; `respawn 3600 30 0`; `limits core nofile fsize`; `START=99`; `ids_ok` refuses unless nmb is uid/gid 372 and the only name with that id |
| `tools/router/files/etc/seccomp/nmbd.json` | deleted |
| `tools/router/files/lib/upgrade/keep.d/nmbd` | new: `/etc/nmb/` |
| `tools/router/control/postinst`, `prerm` | postinst refuses a foreign uid/gid 372 or nmb with another id before `default_postinst`; prerm gets the `IPKG_NO_SCRIPT` guard |
| `tools/router/ipktool/` | Depends `libc, procd-ujail`; `Maintainer`, `License: MIT`; `version` command (`0.0.0~<UTC>.g<hash>`); tests `files_test.go`, `version_test.go` |
| `cmd/nmbd/profile_router.go` (+ full profile, `main.go`) | GOGC 50 unless the environment sets a valid GOGC |
| `tools/router/build.sh` | version from ipktool; steps `router:docs`, `router:version`, `router:user`, `router:init`; `router:opkg` checks the new file list and control fields |
| `tools/router/qemu-user.sh`, `qemu-init-shim.sh`, `qemu-user.init.want` | namespace-word and required-line checks; id fixtures; new record |
| `tools/router/qemu-system.sh`, `qemu-fakes/qemu-system-fake`, `qemu-selftest.sh` | `system:place` (state, not opkg's exit code), PID by `/proc/<pid>/exe`, `system:jail`, `system:limits`, `system:respawn`, `system:user-clash`; fake answers and planted faults |
| `docs/briefs/RT-1043.md` | the text changes of brief section 6.5 and a row RT-1043a3 |

### Differences from the brief, found while implementing

- `default_postinst` writes the group line as `nmb:x:372:nmb` (its `user_add` also names nmb as a member), not
  `nmb:x:372:` as brief 8.3 reads; the tests use the real line.
- The image's opkg does not run maintainer scripts with `--offline-root` ("Offline root mode: not running
  nmbd.postinst"). `router:user` therefore runs the installed `postinst` with `IPKG_INSTROOT` in the image's busybox
  after the offline install, which is what the ImageBuilder does after its own opkg run. The old `router:opkg`
  step never ran the postinst at all.
- `system:jail` expects `Seccomp: 0` until a3-2 adds nmbd's own filter (then `2` in the sandbox run).

### Where each check ran

PC = amd64 unit or script test; Q = qemu-mips-static with the 22.03.7 rootfs; fake = qemu-system.sh against the
fake guest. **No guest step of this part ran on a real malta guest** (see below).

| Id | Test | Where |
| :--- | :--- | :--- |
| A3-R01 | `user:init` word check (`init_jail_words`), self-test `user-init-ns-*`, `-mount-back`, `-seccomp-back`, `-env-back` | Q, PC |
| A3-R02 | want-file; required lines; self-test `user-init-no-*`, `-jail-named-nmbd`; `system:jail` rows | Q, PC, fake |
| A3-R03 | `TestCapabilitiesFile`; `system:jail` Cap rows | PC, fake |
| A3-R04 | `system:jail` | fake only |
| A3-R05 | self-test `system-procd-two-pids-fail` | PC (fake) |
| A3-R15 | `TestNoProcdSeccomp`; `router:opkg` file list and Depends; want-file | PC, Q |
| A3-R16 | `router:docs` | PC |
| A3-R19 | `TestBuildVersionOrders`, `TestVersionCLI`; `router:version` (image's `opkg compare-versions`) | PC, Q |
| A3-R21 | `TestKeepFile`; `router:opkg` installs it | PC, Q |
| A3-R22 | want-file; `system:respawn` (7 kills) | Q, fake |
| A3-R23 | `TestRouterProfile` (GOGC cases); want-file has no `env`; word check | PC, Q |
| A3-R24 | want-file; `system:limits`; the runner prints "data limit not set: not measured" | Q, fake |
| A3-R27 | `router:user` good root | Q |
| A3-R28 | `router:user` three planted roots | Q |
| A3-R29 | `user:init` four id fixtures; self-test; `system:user-clash` | Q, PC, fake |
| A3-R30 | want-file; `router:user` checks `etc/rc.d/S99nmbd` and `K10nmbd` after the image's `rc.common enable` | Q |
| A3-R32 | `TestControlScriptsGuard`; `router:user` prerm run with `IPKG_NO_SCRIPT=1` | PC, Q |
| A3-R33 | self-test `system-place-*` | PC (fake) |
| A3-R34 | `checkControl` in `TestBuildLayout`; `router:opkg` control fields | PC, Q |

A3-R21's run of `list_static_conffiles` is `keep_listed` in `router:opkg`: its `sed` and `find` lines with the
image's busybox inside the offline root, with one change: the leading `/` of each listed path is removed so that
`find` runs inside that root and not on the PC.

### Guest

The malta/be initramfs image of workflow RT-1043g is on the PC (`~/nmb-work/openwrt-22.03.7/malta-initramfs`,
SHA-256 equal to the publisher's list). The steps `system:jail`, `system:limits`, `system:respawn`,
`system:user-clash` need a process that stays alive under procd; nmbd has no daemon mode before RT-1043b and the
stand-in `jailprobe` is part a3-2. They are therefore **fake only** in this part.

One real run of `qemu-system.sh` (this part's version, `--ram 64`, `--timeout 120`, under the shared lock) on
2026-11-19: `system:image` ok, `system:boot` ok, then `system:ipk` FAILED: the 676,492 B package as base64 over
the serial console had not finished (about 70 KB of console echo) when the 120 s answer time ran out, so
`system:place` and every later step did not run; `system:free` and `system:stop` failed behind the still busy
console and the runner stopped its own guest PID. This is the RT-1043c transfer route, not changed here; the
guest steps of this part stay **not run on a guest**.

### Planted faults (each seen failing once, 2026-11-19)

Go tests, each fault in a fresh scratch copy of the tree: Maintainer removed and License changed
(`TestBuildLayout`), `procd-seccomp` back in Depends and the seccomp file back (`TestNoProcdSeccomp`), keep file
removed (`TestKeepFile`), a second capability (`TestCapabilitiesFile`), prerm guard removed
(`TestControlScriptsGuard`), hash-only version (`TestBuildVersionOrders`), `setGC` dropped (`TestRouterProfile`):
all failed.

`user:init` on the real rootfs (qemu-mips busybox), each with the merged want-file: `log` back in the jail,
`respawn 3600 5 5`, `START=95`, the `env` line back, a limit removed, the `user` line removed, `ids_ok` removed, the
`seccomp` parameter back: all failed with the expected message. With the runner's word check removed, a planted
`log` together with its own record passed (so the word check, not the want-file, is what catches it in the
self-test); with the check in place the same input failed.

`qemu-system.sh` against the fake guest, each check removed in a copy of the runner while the fake plants the
fault it guards: two PIDs, wrong SHA-256 after a zero opkg exit, a thread with other capabilities, parent not
ujail, respawn stopping after six kills, open-file limit 1024: each planted runner passed the step, the real runner
fails it (self-test cases). For `system:user-clash` the removed PID check is still caught by the second row (no
refusal message on the console).

`build.sh` in two scratch copies: postinst id check removed (`router:user`: all three planted roots changed
`passwd`/`group`); an `opkg install nmbd` line added to `docs/DEVELOPMENT.md` (`router:docs`); `Require-User`
changed to 373 (`router:user`: lines differ); hash-only version (`router:version`: the image's opkg does not order
`0.0.0~git6c21…` before `0.0.0~git0000…`). All failed.

### Found by its own test

`router:docs` caught this part's first `docs/DEVELOPMENT.md` text, which named the forbidden phrase while
describing the check; the text was reworded.

## Part RT-1043a3-3: the image recipe

Branch `pkg/RT-1043a3-3` from `pkg/int-batch1` `882a49c`. Requirements: A3-R17, R18, R20, R35..R37, R39..R41,
R43..R45, R48 (R46, R47 go to the package that writes the archive). Nothing was flashed; no router was touched.

### Files

| File | Change |
| :--- | :--- |
| `tools/router/imagebuilder.sh` | rewritten: verify step (one signed `.ipk`, `ipktool verify`, `ipktool check`, ImageBuilder archive SHA-256), throw-away ImageBuilder copy in a 0700 staging folder with traps, `BIN_DIR=--out`, key rules K1-K5, the minimal package list as two commented arrays, `--offline` (make in a user + network namespace), size rule and manifest check after the build. Builds only the minimal NMB image; `NMB_IB_PROFILE` other than `minimal` is refused |
| `tools/router/image-packages.tsv` | the package table with decision and reason per row |
| `tools/router/image-files/` | `etc/banner`, `etc/banner.failsafe`, `etc/config/dropbear` (password login off), `etc/shadow` (root `*`), `etc/uci-defaults/90-nmb-identity` (hostname `nmb`, LAN DHCP client, interfaces `mob` and `wwan` in the wan zone), `etc/hotplug.d/ieee80211/20-nmb-wifi-sta` (station only, radio disabled, no SSID or key), `etc/hotplug.d/net/50-nmb-mob` (tethering device by driver), `etc/hotplug.d/block/50-nmb-data` and `usr/libexec/nmb-data-worker` (data stick) |
| `tools/router/ipktool/` | commands `check` (A3-R18), `pubkey` (K4), `imagesize` (A3-R20); tests and two fuzz targets in `recipe_test.go` |
| `tools/router/imagebuilder-selftest.sh` | the recipe against a fake ImageBuilder and make, 35 cases |
| `tools/router/hotplug-selftest.sh`, `hotplug-cases.sh` | `hotplug-repair`: 18 cases in a rootfs copy (user namespace + chroot, the image's busybox through binfmt qemu-mips) |
| `tools/router/build.sh` | steps `router:recipe`, `router:nokey`, `router:hotplug` (with `--rootfs`) |
| `.gitignore` | `authorized_keys`, `tools/router/image-files/etc/dropbear/` |

### Owner decisions applied that differ from the brief text

- `--ssh-key` defaults to `~/.ssh/id_ed25519.pub` (owner, 2026-11-19); brief 9.5 said "no default path". The file
  is read only by `ipktool pubkey`.
- The release file is `/etc/nmb_release` (owner's name), not `/etc/nmb-release` (brief 6.3, 9.4).
- `block-mount` is not in the image (brief 9.6); RT-1043g's list had it.
- `procd-seccomp` is removed (B2); RT-1043g's minimal list still added it.

### Differences from the brief, found while implementing

- Root's shadow entry is `root:*:...`. **Corrected 2026-11-20:** the first text of this note said that dropbear
  2022.82 refuses every login when the hash starts with `!`. That was wrong. `checkusername` in `svr-auth.c`
  (tag `DROPBEAR_2022.82`, read 2026-11-20) never reads the password field: it checks the name's length, that
  the user exists, `norootlogin`, the restricted group and that the shell is a listed one. The hash is read only
  for the `none` method (an empty hash with blank passwords allowed) and by the password method. So `*` and `!`
  both allow key login and both give no usable password; `*` stays. U-24 is closed.
- The worker's status files are in the root-owned `/var/run/nmb-data/` (checked root 0755, not a link), not in
  `/tmp/nmb/`: that folder belongs to uid 372, and root writing named files there would follow a link nmbd
  planted. nmbd (RT-1043b or later) reads them there.
- The worker writes its own pid file after it holds its `flock` and the hook starts it with `start-stop-daemon -S
  -b -p` without `-m`: with `-m`, a second start whose worker then lost the lock overwrote the pid file, and
  `remove` stopped the wrong process (found by `one-worker` + `hook-detached-and-remove`).
- The ImageBuilder's own `packages/` folder held an older `nmbd_0.0.0~git8755a5c03d82` from RT-1043g; the
  ImageBuilder chose it over the new one, and its `Depends` pulled `procd-seccomp` back. Since the fix round
  (below) the unpacked ImageBuilder folder is no longer the build source at all.
- Because the recipe never holds the key in a shell variable (only paths), `bash -x` cannot show it; the
  plant for key-not-in-log is therefore a recipe that prints the staged file.
- busybox `sleep` takes whole seconds only.

### Trial build (2026-11-19, test key, not for flashing)

Inputs: the ImageBuilder above (archive SHA-256 fba44e8d...2d checked by the recipe), nmbd `.ipk`
`0.0.0~20261119142350.g882a49ccae03` (676,544 B, sha256 6fc09acc...1ffa0) from `build.sh --no-test`, its manifest
signed with a throw-away usign key; a throw-away ed25519 ssh key made in the scratch folder. `--offline`: the
build ran without a network; every package came from the `dl/` cache. Results:

| Item | Value |
| :--- | ---: |
| sysupgrade | 5,374,781 B, sha256 cf6a3e19d4a3ea0ff260df7ea4c0572f6c04e95d9b1236485d1967959cb6883b |
| factory | 8,126,464 B, sha256 7bf963b3a9851d5829ee546e04f2d717c8d7ac90f303b79a1f74ada4a6984402 |
| manifest | 104 packages, sha256 820f1c2a84191a8eea4ee0bd675a0941b54e1b3baf956b999326e50e808aa380 |
| squashfs | 3,033,265 B at 0x22BE18 (limit of 6.4: 4,801,000 B) |
| rounded end / fw_length | 0x520000 / 0x7C0000 |
| overlay estimate | 2,752,512 B = 42 erase blocks of 64 KiB (upper bound, JFFS2 overhead not subtracted) |

Checked in the unpacked squashfs: `authorized_keys` equals the test key's type and body (comment dropped), 0600
in a 0700 folder; `root:*`; dropbear `PasswordAuth 'off'`, `RootPasswordAuth 'off'`; `/etc/nmb_release`;
`/mnt/nmb-data` 0755; no dnsmasq, odhcpd, opkg, block. The key body was not in the build log, the recipe's
output, the worktree or the repository, and not in any process's argv or environment during the build (a poller
over `/proc/*/cmdline` and `/proc/*/environ`, body read from a file; its positive control with the body in an
argv was seen). The original ImageBuilder tree was unchanged (stat and SHA-256 lists before and after); the
staging folder was gone. flashcheck (pkg/RT-1043f-prep c1e2ac2): sysupgrade ACCEPTED for openwrt-sysupgrade
(exit 0), REFUSED for stock-webui (exit 1); factory ACCEPTED for stock-webui.

### Not done here

- No boot: ath79 has no QEMU machine. The first-boot scripts (uci-defaults, Wi-Fi station hook, tethering hook)
  are content-tested only; their run on a device is RT-1043f.
- U-24 (dropbear `!` rule): closed in the fix round, see the corrected note above.
- The data stick cases run with stub `mount`/`fsck.fat`; the real vfat mount and fsck.fat exit codes are U-18,
  U-23 (guest or device).

## Part RT-1043a3-3, fix round of 2026-11-20 (after the independent check)

Nothing was flashed; no router was touched. The trial build below used a throw-away test key.

### How the owner reaches the probe

| Way | Needs | Address |
| :--- | :--- | :--- |
| Normal, with a DHCP server on the LAN | the ssh key built into the image | the address the main router gave to the host `nmb` |
| Fixed address, with or without a DHCP server | the ssh key; a PC on the same cable or switch set to `192.168.243.2/24` (no gateway) | `ssh root@192.168.243.1` |
| IPv6 link-local, with or without a DHCP server | the ssh key; no address setting on the PC | `ping -6 ff02::1%<PC interface>` lists the neighbours' `fe80::` addresses, then `ssh root@fe80::...%<PC interface>` |
| Failsafe (reset button during boot) | **the same ssh key** | `ssh root@192.168.1.1`, PC set to `192.168.1.2/24` |
| Serial console | hardware access (a 3.3 V serial adapter, which the owner does not have); no key | not in this package (RT-1043f checklist) |

All four ssh ways work on LAN ports 1-4 only: the fixed address, the DHCP address and failsafe sit on the LAN
bridge, and ssh does not answer on the WAN port. There is no recovery over the network for this unit: the owner's
probe of 2026-11-20 (three tries) showed that its bootloader sends no TFTP request (corrected in the second fix
round; the earlier text named a bootloader recovery as a way back).

- The fixed address is interface `lanfix`: static `192.168.243.1/24` on the LAN bridge (the same device as `lan`),
  in the firewall's lan zone, with no gateway and no DNS. No DHCP server runs on it or anywhere in the image, so
  the PC's address is set by hand. It is set once, at the first boot, by `90-nmb-identity`. If the main LAN itself
  uses 192.168.243.0/24, the owner changes `network.lanfix.ipaddr` (the change survives upgrades, see below).
  Tested: the uci result, under the image's own uci. **Not run:** netifd bringing up `lan` and `lanfix` on one
  bridge, and the IPv6 link-local way; there is no ath79 emulation, both belong to RT-1043f's first boot.
- **Failsafe is key-only too.** Failsafe starts dropbear with the files of the ROM: root's entry there is `*`
  (no password) and the built-in `authorized_keys` is there. This is kept on purpose (a reset button must not
  open a root shell to anyone on the LAN port). The consequence, now said in `banner.failsafe`, in the comment
  of `90-nmb-identity` and here: failsafe is **not** a way in for someone who lost the key. Without the key the
  only other way back is a serial console (see the note under the table). The earlier text ("failsafe is the way in
  if the key is lost", brief 9.4 and 9.5) is wrong for this image.
- The banner dropbear shows before the login (`BannerFile`) is `/etc/banner.ssh`: the product name only. The
  versions of NMB and of the base system are in `/etc/banner`, shown after the login.
- **Clean flash only.** Coming from stock OpenWrt, flash with `sysupgrade -n` (or the factory image from the
  stock TP-Link firmware). A sysupgrade that keeps the stock settings also keeps the stock `/etc/config/dropbear`
  (password login on), the stock `/etc/shadow` and whatever `authorized_keys` was there: the image's login rules
  would not apply. Upgrades from one NMB image to the next keep the settings as usual.

### Owner decisions and findings applied that differ from the brief text

- **K4 key types:** only `ssh-ed25519` and `ssh-rsa` (3072 bits or more). The brief also lists the three ECDSA
  types and `sk-ssh-ed25519@openssh.com`. The image's dropbear 2022.82 is built without ECC (the binary of the
  22.03.7 rootfs holds the type strings `ssh-ed25519`, `ssh-rsa`, `rsa-sha2-256`, `sk-ssh-ed25519@openssh.com`
  and no `ecdsa-sha2-*`), so an ECDSA key gave an image nobody could log into. `sk-*` keys are refused as well.
  Every other type gets one fixed message. The recipe also reads the type string in the dropbear binary of the
  root file system it just built (a whole NUL-ended string, so `sk-ssh-ed25519@openssh.com` does not count as
  `ssh-ed25519`) and fails when the staged type is not there.
- **`90-nmb-identity` runs once.** A new image brings the file again after every sysupgrade, and the kept
  settings were overwritten (LAN back to DHCP, the owner's static address deleted, `mob.metric` reset). The
  script now sets `system.nmb.identity='1'` and does nothing when it finds it.
- **The build tree is the checked archive.** The recipe copies the archive into the 0700 staging folder, checks
  the SHA-256 of that copy and unpacks it there; `make image` runs in that tree. `IMAGEBUILDER_DIR` is now only
  the package cache: plain files `dl/*.ipk` and `dl/openwrt_*` are copied in; nothing else of it is read. The
  tree's `packages/` and `dl/` are emptied of everything (any type, any depth) first; `packages/` then holds the
  verified nmbd alone. The nmbd package, its manifest and the signature are copied into staging **before** the
  checks, the copies are checked, and the package's SHA-256 is compared again after it was copied into
  `packages/`.
- **The whole package list is checked.** After the build, every feed list in the tree's `dl/` must carry a
  signature made with a key from the archive's `keys/` (recorded before `make` ran, which adds a local key). Each
  line of the image manifest must then be a name and version of those lists, a package the archive holds itself
  (`libc`, `kernel`), or the verified nmbd; every added package must be there and no removed one; and each cached
  `.ipk` of an installed feed package must have the SHA-256 its signed list states. An offline build takes the
  lists as they lie in the cache, so the recipe does not rely on opkg for this check.
- **Images reach `--out` only after every check.** `BIN_DIR` is `<staging>/out`; the two images, the manifest and
  the scanned log are moved to `--out` at the end. A failed run leaves no image there (and does not touch images
  of an earlier, passed run); the log of a failed `make` is `build-failed.log`.
- **Stale staging by lock, not by age.** A run holds `flock` on `<staging>/lock` from its start, and so does
  every process it started. The next run removes each `nmb-ib-stage.*` folder of this user whose lock it can
  take, or that has no lock file. A folder whose `make` still lives after its recipe was killed stays until that
  `make` ends.

### The data stick, changed

- **One place, claimed first.** The worker writes `storage.dev` under a lock before it repairs or mounts. A
  second `NMB-DATA` stick finds the place taken (or the mount point in use), writes its own line
  `storage.refused` (`sdb1: the data stick place is in use`) and touches nothing else: no fsck, no mount, no
  other status file. Its line goes when it is removed. It is not taken into use when the first stick is pulled
  later; it must be plugged again.
- **Removal during the mount.** `mount` runs in the background like `fsck.fat`; the worker's TERM handler only
  notes the stop and ends the running child, and the main flow then unmounts a mount that still came through.
  The hook's remove unmounts by the mount table's device name, whether or not a status file was written.
  Changed in the second fix round: the hook no longer kills a worker that is slow to end, see there.
- **The remove hook signals only the worker.** It reads `/proc/<pid>/cmdline` and signals the pid of the pid file
  only when that is `/bin/sh /usr/libexec/nmb-data-worker <dev>`.
- **Nothing from the stick in the status files.** `fsck.fat`'s text is not kept (it names files). The repair
  record is one line: time, device, `fsck.fat exit <n>` and `nothing-to-correct` (exit 0) or `errors-corrected`
  (exit 1).

### Found by the trial build, not by the fake

The fake `make` did not know that a freshly unpacked ImageBuilder runs its prerequisite check and refuses any umask
but 022 ("other values produce broken packages"); the recipe's own umask is 077. The first trial of this round
stopped there (`make` exit 2, no image in `--out`, log in `build-failed.log`). The archive is now unpacked and
`make` is run with umask 022 inside the 0700 staging folder; the fake `make` records its umask and the mode of
the tree's `Makefile` (case `make-umask-022`).

### Tests added, and the plant each one was seen to catch (2026-11-20)

Recipe self-test (`imagebuilder-selftest.sh`, fake archive, fake cache with a signed feed list, fake `make`; 64
cases). The recipe runs with its own `HOME` and `TMPDIR` inside the test folder.

| Finding | Cases | Plant that failed them |
| :--- | :--- | :--- |
| 1 key types | Go `TestPubkeyRefused` (three ECDSA types, two `sk-*`, `ssh-dss`: the fixed message); `ecdsa-key-refused`, `rsa-3072-key-accepted`, `dropbear-without-key-type` | ECDSA and `sk-ssh-ed25519` put back into the Go table: `TestPubkeyRefused` failed. In-suite recipe plant `no-dropbear-check`: the fake image whose dropbear lacks `ssh-ed25519` was accepted |
| 4 images after the checks | every case of `case_after_build` goes through `refused`, which now looks into the folder the run really got and into `TMPDIR`; `images-built-in-staging`, `images-moved-to-out`, `failed-run-leaves-checked-images` | in-suite plant `images-straight-to-out` (`BIN_DIR=--out`): an image that breaks the size rule lay in `--out` |
| 5 packages, manifest, archive | `build-from-archive`, `packages-folder-emptied` (the archive's `packages/` holds an older nmbd, a higher dropbear two folders down, a link, an index), `higher-version-dropbear`, `package-outside-signed-lists`, `added-package-missing`, `nmbd-other-version`, `nmbd-missing`, `cached-package-changed`, `feed-list-other-key`, `feed-list-no-signature`, `input-changed-after-check` | in-suite plants `packages-not-emptied`, `packages-top-level-only` (the old rule), `no-signed-set-check`, `unchecked-copy` |
| 6 stale staging | `stale-staging-sigkill` (recipe killed with KILL while the fake make sleeps), `stale-staging-held-is-kept`, `stale-staging-by-lock`, `stale-staging-released` | by hand in the recipe: the lock ignored (`held-is-kept` and `by-lock` failed); the old age rule put back (`sigkill`, `by-lock`, `released` failed) |
| 10 size rule | `size-rule-refused` (a fake image with 15 free blocks) | in-suite plant `no-imagesize`: accepted |
| 10 ib-clean (b) | `ib-clean` now also lists every file newer than the run's start outside `--out` (the run's `HOME`, `TMPDIR`, cache folder, archive source, input folders) | in-suite plant `write-outside-out`: a file in `HOME` was listed |
| 12 banner | `identity` (`pre-login-banner`, `failsafe-text`) | not planted |
| umask | `make-umask-022` | by hand: umask 022 removed from the `make` call, the case failed |

The scan for newer files covers the folders the test gives the recipe, not the real `$HOME` or `/tmp`: other work
on the PC writes there while the gate runs. `pkill` is gone from the self-test: the fake `make` writes its pid,
and the test stops that pid.

Data stick and first boot (`hotplug-selftest.sh`: 31 cases of `hotplug-cases.sh`, then 5 of `firstboot-cases.sh`
and one plant, in the rootfs copy under the image's busybox and uci).

| Finding | Cases | Plant that failed them |
| :--- | :--- | :--- |
| 3 identity once | `second-run-changes-nothing` (the owner's static address, metric and hostname are set, then the script runs again) | `plant-identity-guard-removed`: the guard line deleted, exactly that case fails |
| 3b fixed address | `lan-fixed-address`, `lanfix-no-dhcp-server-gateway-dns`, on the stock configuration the image's own `config_generate` writes | not planted |
| 7 pulled during mount | `pulled-while-mount-sleeps` (the mount stub sleeps 8 s, then mounts), `pulled-while-mount-returns` (it mounts, then sleeps) | variants `worker.fgmount` (mount in the foreground again), `worker.noundo` + `hook.noumount`; and the worker and hook of `7b71886` under the new cases: both cases failed |
| 8 second stick | `second-stick-refused` (the second one is dirty: no fsck call, no second mount, the first stick's files and the mount table unchanged, `storage.refused` written and removed) | variant `worker.noclaim`; `7b71886`: failed |
| 9 repair record | `repair-log-fixed-words-only` (the fsck stub prints a file name) | `7b71886`: failed |
| 10 nmb/ check | `nmb-dir-wrong-refused` (the mount stub gives a root-owned `nmb/`) | variant `worker.nonmbcheck`; the same change made in the real worker: the case failed |
| 10 `-user 0` | `mount-point-not-root-refused` (a 0755 mount point of uid 372) | variant `worker.nouser0`; the same change made in the real worker: the case failed |
| 12 only the worker is signalled | `remove-spares-foreign-pid` | variant `hook.nocmdline`; `7b71886`: failed |

The rootfs copy has no kernel `/proc`: the cases write `/proc/mounts` and the `/proc/<pid>/cmdline` the hook
reads. `/etc/board.json` of the first-boot cases is a fixture (LAN `eth0.1`, WAN `eth0.2`); on the device
`board_detect` writes it.

### Trial build of the fix round (2026-11-20, test key, not for flashing)

Inputs: the archive (SHA-256 fba44e8d...2d, checked and unpacked by the recipe), the old unpacked ImageBuilder
only as the `dl/` cache, nmbd `.ipk` `0.0.0~20261120041725.g69991e7729b5` (676,588 B, sha256 511905e4...18aa)
from `build.sh --no-test`, its manifest signed with a throw-away usign key, a throw-away ed25519 ssh key.
`--offline`, 61 s.

| Item | Value |
| :--- | ---: |
| sysupgrade | 5,374,781 B, sha256 cff270cd158bb48d78e6f69354a11982a7e1ecef413c8fab7a0fdd4b82e4768f |
| factory | 8,126,464 B, sha256 9bbbdb9314f7d69c445e9f8b760b2c749b09a15be8dd3ac0e0ff74c58cc04e2f |
| manifest | 104 packages, sha256 c30bd096293ed0463919e6c3ca0b3689a4be1d9b8cb35f26ecc9c5411e5fe771; the same names and versions as the trial of 2026-11-19 but for nmbd |
| feed lists | 6, each signed with the archive's key `4d017e6f1ed5d616`; 103 cached `.ipk` hashes equal their lists; `libc` and `kernel` from the archive |
| squashfs | 3,034,757 B at 0x22BE18 |
| rounded end / fw_length | 0x520000 / 0x7C0000 |
| overlay estimate | 2,752,512 B = 42 erase blocks of 64 KiB (upper bound, JFFS2 overhead not subtracted) |
| flash range, sysupgrade | 0x020000-0x54033C |
| flash range, factory | 0x020000-0x7DFFFF (the whole `firmware` area, nothing beyond) |

Checked in the unpacked squashfs: `authorized_keys` is the test key's type and body, 0600 in a 0700 folder;
`root:*`; dropbear `PasswordAuth 'off'`, `RootPasswordAuth 'off'`, `BannerFile '/etc/banner.ssh'` (the product
name only); the identity script, the worker and the hook equal the tree's; `/mnt/nmb-data` 0755; the image's
dropbear holds `ssh-ed25519` and `ssh-rsa` and no ECDSA type; no dnsmasq, odhcpd, opkg, uhttpd. The key body
was not in the kept log, the recipe's output or the worktree. The old ImageBuilder folder and the archive were
unchanged (stat list before and after); no staging folder was left. flashcheck (pkg/RT-1043f-prep c1e2ac2):
sysupgrade ACCEPTED for openwrt-sysupgrade (exit 0), REFUSED for stock-webui (exit 1); factory ACCEPTED for
stock-webui and for tftp.

### Open after the fix round

- Upgrades from stock OpenWrt that keep settings: not handled, documented above as "clean flash only".
- Sticks without a partition table: not in scope (the hook takes `DEVTYPE=partition` only).
- A mount that hangs in the kernel longer than the hook waits (5 s): see "The data stick, changed".
- A second stick that was refused is not taken into use when the first is pulled.
- Brief 9.4, 9.5 and K4 still carry the old text (failsafe as the way in without the key; ECDSA and `sk-*`
  types); this file says what the image does.
- No boot: `lanfix` beside `lan` on one bridge under netifd, the IPv6 link-local way and failsafe with the key
  are not run on a device (RT-1043f).

## Part RT-1043a3-3, second fix round of 2026-11-20 (after the independent re-check)

Nothing was flashed; no router was touched. This unit has no recovery way (no TFTP request from its bootloader,
no serial adapter): an image whose ssh key cannot log in is a dead router. The round is about that.

### 1 The ssh key: what is checked by reading, and what by asking the image's dropbear

- `ipktool pubkey` takes RSA keys of **3072 to 8192 bits** only (it had no upper limit). dropbear 2022.82 reads no
  mpint above 8240 bits (`buffer.c`, `BUF_MAX_MPINT`), so it cannot load a 16384-bit modulus: it answers "this
  key may log in" for the stored line and then denies every login. The blob must be the one canonical form:
  exponent and modulus as positive mpints (not empty, sign bit clear, a leading zero byte only where it is
  needed), exponent odd, at least 65537 and at most 64 bits, modulus odd; nothing after the last string. Ed25519:
  one string of exactly 32 bytes.
- Reading a key proves no login, so the recipe now **asks the image's own dropbear**: `key-login-test.sh`, on by
  default, off only with `--no-login-test` (a WARNING line says so). It copies the root file system the build
  made, and starts its dropbear (MIPS code through the PC's qemu-mips binfmt entry) in a chroot inside a user
  and network namespace of its own, on the namespace's loopback, with the image's `authorized_keys` and the
  flags the image's init script derives from `/etc/config/dropbear` (`-F -s -g -b`, host key by the image's
  `dropbearkey`). The PC's OpenSSH client talks to it. The recipe first compares the root file system's
  `authorized_keys` with the staged file byte by byte.

What the login test proves **without any private key**, each by the image's dropbear:

1. password login is off: it offers `publickey` and nothing else for root;
2. it finds `/etc/dropbear/authorized_keys`, accepts its owner and mode, and answers `SSH_MSG_USERAUTH_PK_OK`
   for exactly the staged key (fingerprint compared) and user root;
3. given the staged key with a **made-up signature**, its own key reader loads the key and goes on to the
   signature check: the line `Pubkey auth bad signature for 'root' with key SHA256:...` in its log. A key it
   cannot load never gets there. The made-up signature comes from `ipktool agent`, an ssh agent that holds no
   private key: it lists the staged public key and answers every sign request with fixed bytes of the right
   shape;
4. it gives no such answer for a made-up key that is not staged (the test can fail).

What it does **not** prove without a private key: that the owner holds the private half of the staged key and
can use it (lost file, forgotten passphrase), and that a true signature verifies. With
`--login-identity FILE` (the private key file, read by `ssh` alone, never by a script; a passphrase is asked by
`ssh` on the terminal) a real login as root is made into the image's dropbear and proves both.
Never proven on the PC: anything of the device (kernel, flash, switch ports, procd starting dropbear, the address).
The owner still proves the login on the device in stage 1 of the flash.

Why step 2 alone is not enough, measured with the 22.03.7 dropbear: for a hand-built RSA blob of 16384 bits it
answers `PK_OK` (step 2 passes) and never reaches the signature check (step 3 fails). A blob of 8200 bits is
still loaded; a real ssh-keygen key of 8192 bits logs in (`--identity`). The limit of `ipktool pubkey` is 8192.

### 2 `--out`: one complete set or nothing

The choice made: `--out` must be **empty, or hold exactly one complete set of an earlier run**; beside it only the
`build-failed.log` of a failed run is tolerated. Anything else (a file of the owner, a set without `COMPLETE`, a
left `.incoming.*` folder, a link) is refused with exit 2 before anything is built, and nothing in it is touched.
A complete set is: the files its `SHA256SUMS` lists (two images, the manifest, `build.log`), `SHA256SUMS`, and
`COMPLETE`, which names the SHA-256 of `SHA256SUMS`.

Publishing, after every check: copy into `--out/.incoming.<pid>/`, sync the files and the folder, compare each
size and SHA-256 with the staging folder; only then remove the old set as a whole (`COMPLETE` first), rename
each new file into place and `COMPLETE` last. A full disk therefore fails during the copy, with the old set
untouched. On a failure or signal the run removes `.incoming.<pid>` and every file it had already renamed. A
SIGKILL in the middle leaves a folder without `COMPLETE` (or with `.incoming.*`): the next run refuses it and
the owner empties it. A set without `COMPLETE` must never be flashed.

### 3 The package set is pinned: `tools/router/image-packages.lock`

A feed list is signed with the release key, and so is every older list of the same release; the signature alone
let a replayed older list bring an older dropbear into the image. The lock names every package of the image
with its exact version and the SHA-256 of the `.ipk` it is installed from (`nmbd * *`: nmbd changes with every
build and is tied to NMB's signature on its manifest). After the build the recipe hashes each `.ipk` it used
(the cached files of the feed packages; `libc` and `kernel` from the unpacked archive, hashed before `make`
runs), joins them with the image manifest one to one and compares the result with the lock; any difference
fails, with the first names. The earlier checks stay (signed lists, list hash of each cached file).

The lock changes only by `imagebuilder.sh ... --update-lock --out EMPTYDIR`: the build and all checks run, no
image set is written, the new lock goes to `--out/image-packages.lock` with its origin in comments (archive
SHA-256, SHA-256 of each unpacked feed list) and the differences to the committed lock are printed. The owner
reviews it, copies it over `tools/router/image-packages.lock` and commits. A normal run never writes a lock.

### 4 Stale staging folders

A staging folder is locked on **the folder itself** (`flock` on a descriptor of the directory), not on a file in
it that could be unlinked while held. At its creation, after the lock is taken, the recipe writes the marker
file `.nmb-image-recipe-staging` with a fixed text; nothing else is put into a folder before it carries the
marker. The next run removes a folder only when all of this holds, each rule a line of `own_stage`: the name is
`nmb-ib-stage.` plus the eight characters `mktemp` gives; it is a folder and not a link; it belongs to this user;
it holds the marker with the right text; nobody holds its lock; and the folder that was locked is still the one
under that name. A folder without the marker is never removed (a run killed between `mktemp` and the marker
leaves an empty folder, which the recipe reports and leaves).

### 5, 6 The data stick: late mounts, and the lines of a removed stick

- **Stop note.** The hook's remove first writes `/var/run/nmb-data.<dev>.stop`, then sends TERM. The worker
  treats the note like the TERM. It reaches a worker the hook could not signal (no pid file yet) and a worker
  whose mount returns after the hook has ended. The hook's next add of that name removes the note.
- **The worker is never killed.** The hook waited 5 s and then killed the worker; a mount that completed after
  that stayed, with no status line, and every later stick was refused until a reboot. Now the hook only waits
  (5 s) and goes on; the worker waits for its mount child however long it takes and then undoes a mount that
  came through (one place: `give_up`) and gives the place back.
- **Stale mount at the next add.** Under the claim lock the worker looks at the mount table: a mount on
  `/mnt/nmb-data` that nobody holds the place for (no `storage.dev`, another device than the owner's, or the
  worker's own device before it has mounted) is unmounted, `storage.present` removed, and the claim goes on.
  This covers a worker that was killed by something else.
- **Lines of a removed stick.** The remove hook clears `storage.dirty` and `storage.refused` when they begin
  with the removed device, and `storage.repaired` when it names it, whether or not that stick held the place.
- The mount time limit now has a case (`mount-time-limit`); the plant "mount in the foreground" is caught by
  it. With the worker no longer killed, a foreground mount is undone correctly after a removal, so the old
  case could not see that plant any more.

### 7, 9 Texts and the identity script

- `banner.failsafe`: `scp -O` (the image has no sftp server); "no password works: root has none" instead of
  "password login is off"; failsafe ssh is on LAN ports 1-4, not the WAN port; no bootloader recovery is named
  anywhere in the image. For this unit the ways back are failsafe with the built-in key and a serial console
  (owner's probe of 2026-11-20: three tries, the bootloader sent no TFTP request). The same in the comment of
  `90-nmb-identity`, and in the table "How the owner reaches the probe" above.
- `90-nmb-identity` has two parts with a marker each. The identity part (hostname, LAN as DHCP client, `mob`,
  `wwan`) sets `system.nmb.identity`. The fixed address sets `system.nmb.lanfix` only when `lanfix` was really
  set; when the bridge's name is missing the script ends with a failure, so `uci_apply_defaults` keeps the file
  and the next boot tries again. **Differs from the finding's wording** ("must not set its once-marker"): one
  shared marker left unset would make the next boot redo the identity part and overwrite what the owner had
  set in between; with two markers the retry touches `lanfix` only (case `lanfix-retried-at-the-next-boot`
  checks the owner's hostname stays).

### Tests of this round, and the plant each one was seen to catch

A scenario of the recipe self-test (`scn_*` in `imagebuilder-cases.sh`) takes the recipe to run: the case runs it
with the recipe, the plant with a copy that has one rule removed and must then fail. The recipe runs from a copy
in the test folder (its lock is made there by `--update-lock`; its login test is a recording stand-in, because
the real one needs the MIPS dropbear and has its own self-test). A plant that no longer parses counts as a failure.

| Finding | Cases | Plant that fails them |
| :--- | :--- | :--- |
| 1 RSA limits | Go `TestPubkeyRSABounds` (hand-built blobs of 1024 to 16384 bits: 3072..8192 accepted; 14 malformed forms); recipe cases with real `ssh-keygen` keys: `rsa-2048-key-refused`, `rsa-3072/4096/8192-key-accepted` | the old `pubkey.go` under the new test: 8193, 8200 and 16384 bits and 11 malformed forms were accepted |
| 1 login test | `key-login-selftest.sh` against the 22.03.7 dropbear (14 cases): ed25519 and RSA 3072 accepted and loaded; real logins with the right private key; refused: another private key, the 16384-bit blob (`rsa-16384-not-loaded`, while `rsa-16384-passes-the-accept-step-only`), a key file others may write, an empty one, one that is no key, password login on. Recipe: `login-test-on-by-default`, `login-test-failure-refused`, `login-identity-passed-on`, `no-login-test-is-said`, `root-holds-another-key`. Go: `TestAgent*` | `plant-no-load-step-lets-rsa-16384-through` (the login test without its step 3 passes the 16384-bit key); recipe plant `no-login-test` |
| 2 publish | `complete-set-in-out`, `older-set-replaced-as-a-whole`, `out-with-other-files-refused` (six kinds), `full-disk-leaves-nothing` (a tmpfs of 8 KiB in the test's own mount namespace), `sigterm-during-copy` (the copy of the second image is stopped half-way; the recipe gets TERM, then the copy is ended), `sigterm-between-renames`, `failed-run-leaves-checked-images`, `failed-make-leaves-its-log-only` | `publish-straight-into-out`, `incoming-left-on-signal`, `half-set-left-on-signal`, `old-set-not-removed`, `out-content-not-checked` |
| 3 lock | `lock-missing-refused`, `update-lock-writes-for-review`, `update-lock-needs-empty-out`, `lock-replayed-older-list-refused` (an older dropbear, list signed with the same feed key), `lock-changed-package-file-refused` (same version, other file, list hash right) | `no-lock-check` |
| 4 stale staging | `stale-staging-only-the-recipes-own` (removed: marker and free; kept: held and two days old, no marker, other marker text, a name `mktemp` cannot give, a link to a full folder), `stale-staging-other-user-kept` (uid 372 inside a user namespace where the recipe is root), `stale-staging-held-is-kept`, `stale-staging-sigkill` | `stale-link-followed`, `stale-no-marker-rule`, `stale-lock-ignored`, `stale-any-name`, `stale-any-owner` |
| plants that proved nothing | `feed-list-other-key` now has that key in `IMAGEBUILDER_DIR/keys`; `offline-has-no-network` (the fake make lists the devices of `/proc/net/dev`: `lo` only); `cache-plain-files-only` (a link lies in the cache's `dl/`) | `keys-from-cache-folder`, `offline-ignored`, `cache-any-file-type` |
| 10 ib-clean | what a run left or changed outside `--out` is found by comparing two listings (type, path, SHA-256 of every file), taken before and after; no file time is read, no `sleep` | `write-outside-out` (as before) |

Data stick and first boot (`hotplug-selftest.sh`):

| Finding | Cases | Plant that fails them |
| :--- | :--- | :--- |
| 5 late mount | `late-mount-undone-by-the-worker` (the mount stub ignores TERM and the worker copy has no KILL: a mount stuck in the kernel; the hook cannot signal the worker and ends; the mount completes 8 s later; the worker undoes it), `stale-mount-undone-at-next-add-other-stick`, `...-same-name`, `mount-time-limit` | `worker-ignores-stop-note`, `hook-writes-no-stop-note`, `stale-mount-kept`, `mount-foreground` |
| 6 lines | `status-lines-cleared-on-removal` (and not on another stick's removal) | `dirty-line-kept`, `repaired-line-kept` |
| 9 identity | `lanfix-retried-at-the-next-boot` | `identity-marked-without-lanfix`; `identity-guard-removed` now fails two cases |
| DEVTYPE | `whole-disk-not-taken` | `devtype-check-removed` |
| pid check | `remove-spares-the-worker-of-another-stick` (a live process whose command line is `/bin/sh /usr/libexec/nmb-data-worker sdb1`, named by the pid file of sda1) | `cmdline-of-any-device` |

The first-boot cases now run the script without `set -e` and `set -u`, as the device's boot script does; with them
the script ended at its first failing `uci get`, and a plant behind that line could not be seen. The bound of
`hook-detached-and-remove` is 10 s instead of 5 s (the stub's repair takes 30 s): the hook's own busybox calls
under emulation took longer than 5 s on a loaded PC.

Counts: recipe self-test 102 cases (25 of them plants), `key-login-selftest.sh` 14 (one plant),
`hotplug-selftest.sh` 45 data stick cases (16 plants) and 6 first-boot cases with 2 plants. New gate step
`router:login` (with `--rootfs`).

### The lock file's origin

`tools/router/image-packages.lock` was written by `imagebuilder.sh --offline --update-lock` on 2026-11-20 from:
the ImageBuilder archive `openwrt-imagebuilder-22.03.7-ath79-generic.Linux-x86_64.tar.xz` (SHA-256
fba44e8d...fc2d, checked by the recipe, unpacked fresh), and the `dl/` cache of the ImageBuilder folder used since
2026-11-19 (130 `.ipk`, six feed lists, each with a signature that verifies under the archive's key
`4d017e6f1ed5d616`). 104 rows: 101 feed packages (each file hashed in that run and equal to its signed list),
`libc` and `kernel` (the two `.ipk` inside the archive), and `nmbd * *`. The SHA-256 of each unpacked feed list
is in the file's comments. The 101 feed hashes are the ones the first fix round's trial had checked against the
signed lists. The lock was not compared with a second download of the feeds: it pins what the trials used.

### Trial build of this round (2026-11-20, test key, not for flashing)

Inputs: the archive as above; the same folder as `dl/` cache; nmbd `.ipk`
`0.0.0~20261120123608.gcf0c3f1fc54b` (683,846 B, sha256 95a90f6a...a14c) from `build.sh --no-test` at `cf0c3f1`,
its manifest signed with a throw-away usign key; a throw-away ed25519 ssh key pair. `--offline
--login-identity <the throw-away private key>`, 77 s. The recipe's own login test passed with a real login.

| Item | Value |
| :--- | ---: |
| sysupgrade | 5,374,781 B, sha256 24bb6de185216524ded941a4c8bdd5f2c1786a576b52a5eb4c14fc06c6aa9904 |
| factory | 8,126,464 B, sha256 f0edcac71defd91f624b7bfb869d3bf7820cc5c1be1e3138ad07bdea0ea6cec5 |
| manifest | 104 packages, sha256 862b16e3f3780acad9a09172ab030e679568d8edc0dead0106881eaee50cc609; equal to the lock |
| set | `SHA256SUMS` (4 files) and `COMPLETE`; all files 0600 in the 0700 folder |
| squashfs | 3,041,045 B at 0x22BE18 (rootfs end 5,317,933) |
| rounded end / fw_length | 0x520000 / 0x7C0000 |
| overlay estimate | 2,752,512 B = 42 erase blocks of 64 KiB (upper bound, JFFS2 overhead not subtracted) |

Checked in the squashfs unpacked from the sysupgrade image: `authorized_keys` is the test key's type and body,
0600 in a 0700 folder; `root:*`; dropbear `PasswordAuth 'off'`, `RootPasswordAuth 'off'`; the new failsafe
banner; the identity script, the worker and the hook equal the tree's; `scp` is there (a link to dropbear), no
sftp server; `usr/sbin/dropbear` has the SHA-256 of the binary inside the locked `dropbear_2022.82-4` package
(and of the 22.03.7 rootfs the gate's `router:login` uses). **By hand, once:** `key-login-test.sh` against that
unpacked squashfs, with the throw-away private key: all five steps passed; with another private key step 5
failed. The key body was not in the kept log, the recipe's output or the worktree; the ImageBuilder folder was
unchanged (stat list before and after); no staging folder was left. flashcheck (pkg/RT-1043f-prep): sysupgrade
ACCEPTED for openwrt-sysupgrade, REFUSED for stock-webui; factory ACCEPTED for stock-webui.

Also by hand, once, against the 22.03.7 dropbear: a real `ssh-keygen` RSA key of 8192 bits logs in; a hand-built
RSA blob of 8200 bits is still loaded; one of 16384 bits is answered with `PK_OK` and never loaded.

### Open after this round

- The login test runs on the root file system folder the build made (`build_dir/.../root-ath79`), from which the
  ImageBuilder then makes the squashfs. The recipe does not unpack the finished image to run the test on it (no
  `unsquashfs` requirement on the owner's PC so far); the trial did that by hand. Worth adding with RT-1043f.
- Without `--login-identity` nothing shows that the owner holds a usable private key. The orchestrator's plan
  (the owner proves the login in stage 1 of the flash) stays necessary; `--login-identity` on the owner's PC
  proves it before the flash.
- The test agent and the login test read the debug lines of OpenSSH 9.6 (`Server accepts key:`, `Authentications
  that can continue:`) and the log line of dropbear 2022.82 (`Pubkey auth bad signature for 'root' with key`).
  Another wording fails the test (closed), it never passes it.
- A worker whose mount hangs in the kernel keeps its pid file and its per-device lock: a stick plugged under the
  same name meanwhile starts no worker and must be plugged again after the hang ended. A remove and add of the
  same name within the moment before a worker has written its pid file lets that worker go on with the new
  stick as identified from the old one. Neither can be tried without the device.
- The real command line of the worker under procd (`/bin/sh /usr/libexec/nmb-data-worker sda1`) is the form
  busybox `start-stop-daemon -x /bin/sh -- WORKER DEV` gives; the cases write it into a fake `/proc`, the
  kernel's own `/proc/<pid>/cmdline` is first read on the device (RT-1043f).
- A SIGKILL while publishing leaves `--out` without `COMPLETE`; the owner must empty it. The recipe refuses it.
- Brief RT-1043a3 6.1 and 9.4 still name the bootloader's TFTP recovery as a way back and failsafe as a way in
  without the key; K4 still lists ECDSA. The brief is the analyst's file; this file says what the image does.
- No boot: `lanfix` beside `lan` under netifd, failsafe with the key, the stop note under procd's hotplug, are
  not run on a device (RT-1043f).

## Part RT-1043a3-3, narrow round of 2026-11-20 (after the third independent check)

Nothing was flashed; no router was touched. Only the findings of the third check were changed (M1, M2, M3 and
the minor ones named below). The reason for every rule here is the same: this unit has no recovery way, and its
owner logs in by ssh key over the LAN ports only.

### M3 The first boot: a fixed address on the LAN at every moment

`90-nmb-identity` is turned round. One rule orders it: the stock address (192.168.1.1 on `lan`) is taken away
only after `lanfix` (192.168.243.1/24 on the LAN bridge) is in flash, read back from flash and let in by the
firewall, in the same run.

1. **Markers, one read.** `uci -q show system` once; it must succeed and show a `system` section, otherwise
   the script ends with 1 and changes nothing (m4: a marker that cannot be read is not "not set"; an
   unparsable `/etc/config/system` therefore changes nothing and keeps the script). With both markers set the
   script ends there: that one read is its only uci call, so the owner's later settings (hostname, metric,
   another `lanfix` address, `lan`) are never written again.
2. **`lanfix` first.** One batch sets the interface and commits `network`; it is read back, value by value,
   and only when no change of that file still waits in `/tmp/.uci` (so what is read is what the file in flash
   holds; `uci batch` itself reports no failing line: measured, exit 0 with a line that failed). Then the entry
   in the firewall's `lan` zone, one batch with its commit, read back. Only after both the marker
   `system.nmb.lanfix` is written (m5), committed and read back.
3. **Identity second, the stock address last.** Before anything: `lanfix` is read again from flash (static,
   an address, a device) and must be in the `lan` zone. Then `mob` and `wwan` (added, nothing removed), the
   `wan` zone entries, each read back; then the one batch that makes `lan` a DHCP client and deletes the stock
   address, read back; last the hostname and the marker `system.nmb.identity` in one commit of `system`, read
   back (m6: the marker is written only after every step before it was read back).
4. **Nothing is deleted but the stock address**, and no step is undone: every state a failure can leave is a
   state in which the next boot can simply go on (each batch sets whole values again). `uci revert` is not
   used: it would throw away what other first-boot scripts of the same boot left waiting.
5. **Any failure ends the script with status 1**; `/etc/uci-defaults` keeps a failed script and the next boot
   runs it again.

The bridge's name, in this order: `network.lan.device`; a device section named `br-lan` (the stock bridge);
the `lan` device of `/etc/board.json` (`eth0.1` on this board). With one of the last two (a guessed name)
`lanfix` is set on it and let in, but nothing is marked, `lan` is **not** switched to DHCP and the script stays:
the stock address is left in place and the next boot tries again. Without any name nothing is changed at all.

The finding's fallback order is read strictly here: a guessed name is good enough to add an address, not good
enough to take one away or to call the job done.

Measured with the uci of the 22.03.7 rootfs (under qemu-mips), before the script was written:
`uci batch` ends with 0 though a line in it failed (so every batch is read back); `uci show`, `get`, `set` and
`commit` all fail on a file with a parse error (so the first read tells "cannot be read" from "not set");
`uci set system.nmb=nmb` on an existing section keeps its options; `uci -P <other folder>` does **not** hide
the changes that wait in `/tmp/.uci` (so "read back from flash" is: the file `/tmp/.uci/<config>` is empty,
then `uci show`).

`/etc/board.json` in the self-test is no longer a hand-written fixture: it is written by the image's own
`/bin/board_detect` and `/etc/board.d/02_network` (22.03.7 ath79 rootfs, under qemu-mips) for the board name
`tplink,tl-wr1043nd-v1`, which the test gives it in `/tmp/sysinfo/board_name` (on the device the kernel's device
tree gives that name). It has `switch0` with ports 1-4 `lan`, 0 `wan`, 5 the CPU, and
`network.lan.device = eth0.1`, `network.wan.device = eth0.2`. No flash here, so it carries no MAC addresses; the
real file was never read from a device.

### M1 The login test asks the image's own init script

`key-login-test.sh` no longer reads three options with `sed`. It sources the image's `/etc/init.d/dropbear` in
the image's shell (the file only defines functions), replaces procd's calls by ones that print what they are
given, and runs the script's own `dropbear_instance` for each section through the script's own
`validate_section_dropbear` (the image's `validate_data`), with `BOOT=1` as at boot. What comes out is the
argument list the device would start dropbear with. For the NMB config:
`/usr/sbin/dropbear -F -P /var/run/dropbear.1.pid -s -g -b /etc/banner.ssh -p 22 -K 300 -T 3`.
Every argument is either passed on to the test's dropbear (`-F -s -g -a -b -I -K -T -W`), checked and replaced
by the test's own (`-p`: must be `22`; `-P`, `-r`), or fails the test (`-w`, and any argument the test does
not know). Step 0 of the test fails, each with its own line, on: `enable '0'`, `RootLogin '0'`, a `Port` other
than 22, any `Interface`, a config the init script's validation refuses (a value of the wrong type, a
`BannerFile` that does not exist: the device would then start no dropbear), more or less than one section, and
no instance at boot.

Choice to be confirmed: **every `Interface` is refused.** The image sets none. With `Interface` the init script
starts nothing at boot and waits for that interface's trigger, and dropbear answers on that interface's
addresses alone (`lan` on DHCP without a server would mean no ssh by cable). Whether that comes up right can
only be seen on a device, so the test does not pass what it cannot show.

Not taken from the init script: its `start_service` wrapper (two lines: host key generation, then
`config_foreach validate_section_dropbear dropbear dropbear_instance`); the test calls that last line itself
with a callback that prints the validated options first. procd itself (that it starts the instance) stays
unproven on the PC, as before.

m9: the work folder `nmb-login.XXXXXXXX` is locked on the folder itself for the whole run (everything the test
starts inherits the lock) and carries the marker `.nmb-login-test-folder`. The outer part runs the inner part
in the background and waits, so a signal is seen at once: it sends TERM to the inner part (which stops its
client, agent and dropbear), waits for its end, and removes the folder only when its lock is free. A later run
removes folders that killed runs left, by the rules of the recipe's staging folders (exact name, a folder and
no link, this user, the marker text, nobody holds the lock).

### M2 Publishing

- **m1 lock.** `--out` is locked for the whole run (`flock` on the folder itself: no lock file lies in it, so
  the content check needs no exception). A second run into the same folder ends with exit 2 before it builds.
- **m2 a finished set stays.** Once `COMPLETE` is renamed into place the set is finished: a signal after that
  removes nothing of it (the run still ends with 143). Before that point the run takes back what it renamed,
  `COMPLETE` first. Found while testing: the clean-up runs twice after a signal (signal trap, then EXIT trap),
  and the second pass no longer has the staged `COMPLETE` to compare with; it decides once now.
- **m3 SIGTERM during the removal of the old set.** Chosen: the run finishes the removal, so the folder ends
  **empty** and the next run takes it. Why this and not a next run that cleans a set without `COMPLETE` by
  the names of its files: the run that removes the rest has itself checked, under the lock, that the folder
  held exactly one complete set of the recipe and which files that were; a later run would have to trust file
  names in a folder that anybody may have used in between. The earlier notes said that only a SIGKILL needs the
  owner to empty the folder: that is true now (it was not for a SIGTERM in that window). After a SIGKILL the
  folder is refused as before.
- **m7 the set says what the login test showed.** New file `LOGIN-TEST` in the set, listed in `SHA256SUMS`
  (five files now): one line, `LOGIN-TEST: passed (steps 1-4)`, `LOGIN-TEST: passed (real login)` or
  `LOGIN-TEST: skipped`. With `--no-login-test` the WARNING is the last line of the run. **For flashcheck
  (another package, not changed here): it should read this line and refuse or warn on `skipped`.**
- The rule the new cases check at every step: whenever `COMPLETE` lies in `--out`, `SHA256SUMS` is beside it,
  `COMPLETE` names it, and every listed file is there and equal.

### Tests of this round, and the plant each one was seen to catch

"Plant" is a copy of the script with one rule changed, made by the self-test itself in its temporary folder at
every run; the case named beside it must fail with the plant (a plant that changes nothing or no longer parses
fails the self-test). Scenarios of the recipe (`scn_*`) and of the login test take the script to run.

First boot (`firstboot-cases.sh`, run by `hotplug-selftest.sh` under the image's own uci):

| Finding | Case | Plant | What the case shows with the plant |
| :--- | :--- | :--- | :--- |
| M3 order | `no-lan-device-stock-bridge`, `no-lan-device-board-json`, `no-lan-device-no-name-changes-nothing` (three boots without `network.lan.device`; then with it); `walk-first-boot-half` | `stock-address-first` (the stock address is removed before `lanfix`, the old order) | all four fail: no fixed address is left |
| M3 guessed name | the same `no-lan-device-*` cases | `guessed-name-marked` | the two fallback cases fail: `lan` went to DHCP on a guess |
| M3 gate | `stock-address-kept-without-lanfix` (`lanfix` gone, without an address, or outside the `lan` zone while the identity part is still to do) | `no-gate` | fails: the stock address is removed |
| M3 walk | `walk-first-boot-fail`, `-silent` (every uci call of a first boot, by number), `-half`, `-nocommit` (every batch); `walk-identity-marker-only`; after each failing boot: a fixed address on the LAN, the script kept unless all is done; the next boot converges | `stock-address-first` (above) | `walk-first-boot-half` fails |
| M3 owner | `walk-owner-settings-fail`, `-silent` (both markers set, the owner's `lan`, metric, `lanfix` address and hostname), `second-run-changes-nothing` (and exactly one uci call) | `guard-removed` | `second-run-changes-nothing` and `walk-owner-settings-fail` fail |
| m4 | `unparsable-system-first-boot-changes-nothing`, `unparsable-system-owner-settings-kept` | `unreadable-is-unset` | both fail, and `walk-owner-settings-silent` |
| m5 | `lanfix-not-marked-without-zone-entry` (the firewall batch fails) | `zone-not-checked` | fails: the marker is set |
| m6 | `identity-not-marked-when-its-batch-fails` (the `lan` batch does nothing and reports success) | `lan-batch-not-checked` | fails: the marker is set, `lan` is still static |
| m10c | `lanfix-half-written-not-accepted` (the first half of the `lanfix` batch only: no address, no commit) | `no-read-back` | fails: `lanfix` is marked without an address |

Each plant must fail exactly the cases named for it, no other (`planted_firstboot`).

Login test (`key-login-selftest.sh`, `key-login-cases.sh`, against the 22.03.7 dropbear and init script):

| Finding | Case | Plant | What the case shows with the plant |
| :--- | :--- | :--- | :--- |
| M1 | `dropbear-disabled-refused`, `root-login-off-refused`, `other-port-refused`, `interface-set-refused` | `fixed-flags` (the old fixed arguments `-F -E -s -g -b`) | the plant passes each of the four images (`plant-fixed-flags-passes-*`: exit 0) |
| M1 | `banner-file-missing-refused`, `option-value-not-valid-refused`, `second-section-refused`, `init-script-arguments-passed-on` | the same route | (no plant of their own) |
| m10a | `control-step-sees-an-accepted-key` (the made-up key of step 4 is made the staged key) | `control-step-blind` | the plant passes (exit 0) |
| m10b | `fingerprint-compared-in-step-2` (the fingerprint asked for is another key's) | `no-fingerprint-compare` | step 2 passes with the plant; the run then fails in step 3, the second guard |
| m9 | `stale-work-folders-only-the-tests-own`, `stale-work-folder-other-user-kept` | `work-lock-ignored`, `work-no-marker-rule`, `work-any-name`, `work-any-owner` | the held, unmarked, misnamed or foreign folder is removed |
| m9 | `sigterm-ends-the-inner-part-then-removes-the-folder` (the client is held; the processes inside the copy are found by their root folder) | `term-leaves-inner` | the inner part lives on, the folder stays |
| m9 | `stale-work-folder-after-sigkill` (kept while the inner part lives, removed by the first run after) | covered by `work-lock-ignored` | |

Recipe (`imagebuilder-selftest.sh`, `imagebuilder-publish-cases.sh`):

| Finding | Case | Plant | What the case shows with the plant |
| :--- | :--- | :--- | :--- |
| M2 a | `copy-into-incoming-verified-by-size-and-sha256` (a fake `cp` writes 100 bytes, or changes one byte, and reports success) | `copy-size-not-checked`, `copy-hash-not-checked` | without the size rule the short copy is stopped by the hash rule only (another message); without the hash rule the changed image is published, exit 0 |
| M2 b, c | `sigkill-at-each-publish-step-complete-never-over-a-broken-set` (13 steps: before and after the removal of the old `COMPLETE`, after each other removal, after each rename, before the last; SIGKILL at each) | `complete-renamed-first`, `old-complete-removed-last` | `COMPLETE` over a set with one image only; the old `COMPLETE` alone over nothing |
| m2 | `sigterm-after-the-last-rename-keeps-the-set` | `finished-set-removed-on-signal` | the folder is empty |
| m2 | `cleanup-removes-complete-first` (only reachable with a fake `cmp` that calls the finished set unfinished: then SIGTERM, the run stopped after its first removal, SIGKILL) | `cleanup-complete-not-first` | `COMPLETE` stands over a set without the sysupgrade image |
| m3 | `sigterm-during-old-set-removal-ends-empty` (and the next run succeeds) | `old-rest-left-on-signal` | `older.manifest` is left without `COMPLETE` |
| m1 | `second-run-into-the-same-out-refused` (run A stopped before it makes `.incoming`; run B: exit 2, no build; A finishes) | `out-not-locked` | B builds and publishes, exit 0 |
| m7 | `login-test-recorded-in-the-set` (three runs: the three texts; the file is in `SHA256SUMS`; WARNING last) | `login-result-always-passed`, `no-login-warning-not-last`, `login-line-outside-the-sums` | `skipped` is not written; the WARNING is not the last line; the file is missing |

Two plants of the earlier rounds no longer matched a line and were repaired (`out-content-not-checked`,
`half-set-left-on-signal`); the self-test had reported both as failures, as it must.


### Where each check ran

All on the PC (x86-64, WSL2 kernel 6.18, 4 cores), 2026-11-20; MIPS code of the 22.03.7 ath79 root file system
through the PC's qemu-mips binfmt entry, in a chroot inside a user namespace. Nothing ran on a router.

| Check | Cases | Runs and result |
| :--- | :--- | :--- |
| `imagebuilder-selftest.sh` (fake ImageBuilder and make) | 120 lines: 84 cases, 36 plants (11 new) | twice, both exit 0: 7 min 15 s and 6 min 26 s, each time beside the two other self-tests and the other agents' builds (load average 4 to 6) |
| `key-login-selftest.sh` (the rootfs's dropbear and init script) | 39 lines: 27 cases, 12 plants (was 14 and 1) | twice, both exit 0: 2 min 44 s and 2 min 14 s, under the same load |
| `hotplug-selftest.sh` (data stick, then first boot) | 74 lines: 45 data stick (unchanged), 21 first-boot cases, 8 first-boot plants (was 6 and 2) | twice, both exit 0: 18 min 16 s beside the two other self-tests, and 23 min 2 s without them but with the other agents' builds (load average 3 to 7; no run on a quiet PC). An earlier run of this round failed, rightly, at the plant `guessed-name-marked`: the third sub-case of `no-lan-device` started from what the second had left and failed with it; it now starts from the stock configuration |
| real offline build with a real login | see the trial build below | exit 0, 74 s |
| the full gate | | run once after the commits of this round; its result is in the round's report, not here |

The first boot makes 23 uci calls (7 of them batches); with both markers set it makes 1. The walks boot the
script about 170 times, and every tool the cases start is a MIPS program under emulation: the first-boot part
with its plants took 10 to 15 minutes on the loaded PC.

### Trial build of this round (2026-11-20, throw-away key, not for flashing)

Inputs: the ImageBuilder archive (SHA-256 fba44e8d...fc2d) and the same folder as `dl/` cache as before; the
nmbd `.ipk` `0.0.0~20261120130302.g054c46d2a521` (683,837 B, sha256 abaa7a5d...c331: the package the third check
had built at `054c46d` with `build.sh --no-test`, its manifest signed with a throw-away usign key; nmbd itself is
not changed by this round); a throw-away Ed25519 ssh key pair made for this build in the scratch folder.
`--offline --login-identity <the throw-away private key>`, 74 s, exit 0. The run replaced the set of a first
trial (the same inputs, before the last change of the identity script) as a whole.

| Item | Value |
| :--- | ---: |
| sysupgrade | 5,374,781 B, sha256 3ec320b7491364cbd189dd606a3a0507400c5cfdd3be3cd48a5d889171af3bdf |
| factory | 8,126,464 B, sha256 6ccdd3de94985da9216ed5383143c63df66eaa00692c9a92ee0319be1bf304b0 |
| manifest | 104 packages, sha256 7423ffa9370275db8b6f2f261d720b72e3a179372a207278ffbc8cea9027ea45; equal to the lock (the recipe's line `lock: 104 packages, each with the version and the SHA-256 of image-packages.lock`; names and versions compared once more by hand) |
| `LOGIN-TEST` | `LOGIN-TEST: passed (real login)`, 32 B, listed in `SHA256SUMS` |
| set | `SHA256SUMS` (5 files, sha256 4cb38dd7...18cb, `sha256sum -c`: all OK) and `COMPLETE`; all files 0600 in the 0700 folder |
| squashfs | 3,042,185 B at 0x22BE18 (rootfs end 5,319,073; it was 5,317,933 in the last round: the identity script grew) |
| rounded end / fw_length | 0x520000 / 0x7C0000 |
| overlay estimate | 2,752,512 B = 42 erase blocks of 64 KiB, unchanged (upper bound) |

The login test's lines in that run: step 0 (`the image's init script starts one dropbear at boot: port 22, every
address, root allowed`: the init script and `validate_data` of the root file system the ImageBuilder had just
made), steps 1 to 4, and 5 (`a real login as root with the private key of --identity succeeded`).
Checked in the squashfs unpacked from the sysupgrade image (`unsquashfs`, nothing of it run): the identity
script equals the tree's; `authorized_keys` is the throw-away key's type and body, 0600 in a 0700 folder; the
dropbear config equals the tree's. The key body was not in the run's output, `build.log`, the other files of
the set, or any command line or environment of a process while the build ran (`/proc` read every 20 ms, 2,536
rounds, 0 hits), and not in `tools/` or `docs/`. The ImageBuilder folder was unchanged (path, size, time and
mode of every entry, before and after). No staging folder and no `nmb-login.*` folder was left.
Not done in this round: flashcheck on the new images (another package; the images' structure is as before).

### Known limits, not changed in this round

- m8: `--out link/` (a link with a trailing slash) is followed; the folder it points to is what is checked
  (mode, owner, outside the worktree) and written.
- `NMB_BUILD_TIME` in `/etc/nmb_release` is the build's clock: two builds of the same inputs differ in it.
- `uci` commits by writing a new file and renaming it; a power cut inside one commit is the kernel's and the
  flash file system's matter and is not walked here. The walks fail whole uci calls (and halves of batches),
  not single lines inside libuci.
- The identity part is not started when `lanfix` is marked but no longer there (the owner removed it before the
  identity part ever ran): the script then stays and tries at every boot. Only a failed first boot followed by
  that removal gets there.
- A passphrase for `--login-identity` is asked by `ssh` on the terminal; `ssh` runs under `timeout`, which the
  test starts without `--foreground` (as before this round). Not tried with a passphrase-protected key here.
- Everything only a device can show: `lanfix` beside `lan` under netifd, the `eth0.1` fallback, procd starting
  dropbear, failsafe with the key (RT-1043f).

## Part RT-1043a3-3, narrow round of 2026-11-21 (after the fourth independent check)

Nothing was flashed; no router was touched. The fourth check found no blocker and three majors; only those
were changed, and two small things of its minors. Every new case was seen failing once without its fix
(below, "Seen failing"); the plants repeat that at every run.

### M1 The login test wants the start link

Step 0 of `key-login-test.sh` now starts with `boot_link`: the image root must hold at least one
`/etc/rc.d/S??dropbear`, and each one must be a link whose text is exactly `../init.d/dropbear`. No such
entry (also when only `K50dropbear` is there), a link to another file, or a regular file in its place: exit 1
before anything is asked of the dropbear. Before this, an image with `S19dropbear` removed passed with exit 0,
though its dropbear would never be started.
Not checked (left as it was): that `/etc/init.d/dropbear` is executable; `rcS` runs only executable entries.

### M2 The first boot repairs a lost `lanfix`, and says why it did not finish

- **Repair.** With `system.nmb.lanfix=1`, the identity marker not set, and no section `network.lanfix` in
  flash, `90-nmb-identity` makes `lanfix` again by the same lines as on a clean boot (192.168.243.1/24 on the
  bridge, read back, the entry in the firewall's `lan` zone read back, the marker written again) and goes on
  with the identity part. Before this it ended with 1 at its gate at every boot; with `lan` already a DHCP
  client the unit then had no fixed address at all. "Missing" is decided on one `uci show network` read from
  flash that must succeed; a network file that cannot be read ends the script as before.
- **The exception stays.** With both markers set the script still ends after its one read: an owner who removed
  `lanfix` on a probe that is set up keeps it removed.
- **Not changed in this round:** `lanfix` that is there but has no address, or is not in the `lan` zone, was
  still not repaired. (The first half changed in the micro-round below: a `lanfix` that is not complete is
  written again. The zone entry alone is still not repaired.)
- **A choice (accepted; its order changed in the micro-round below): the repair on a guessed bridge name
  takes the marker back.** If
  `network.lan.device` is missing while the repair runs, `lanfix` is made on the guessed name (never weaker),
  and `system.nmb.lanfix` is deleted, so that the unit is in the known "guessed name" state: the stock address
  stays, nothing is marked, the next boot tries again. Without this the next boot would find the marker and a
  `lanfix`, and take the stock address away on a guess, which the third check's rule forbids. It is the one new
  delete in the script; if that delete fails, the rule is not held on the next boot (not walked).
- **One line in the system log.** Every end without both parts done goes through `nmb_end`:
  `logger -t nmb-identity "not finished, the next boot tries again: <why>"`, then status 1. 24 places, each
  with its own text. Not asked for, added in the same function: when `/dev/log` is no socket and `/dev/kmsg` is
  a character device, the same line is written to `/dev/kmsg`. Reason: `/etc/uci-defaults` runs from
  `S10boot`, the log service starts at `S12log` (both read in the rootfs's `/etc/rc.d`), so at boot `logger`
  has nobody to talk to; `logd` of the rootfs reads `/proc/kmsg` (string in the binary). **That the line then
  shows in `logread` was not seen on a device**, and that branch has no case (the test root has no `/dev/kmsg`).
- `c_gate` lost its kind `gone` (the marker set, `lanfix` deleted, `lan` set back to the stock address): it
  asserted the behaviour this round removes. That state is now case `lanfix-remade-after-network-file-made-anew`.
  The kinds `no-address` and `not-in-zone` are as they were, and the plant `no-gate` still fails the case.
- Six plants of the earlier rounds matched lines that now end in `nmb_end ...` and not in `exit 1`; their sed
  texts were adapted (`guessed-name-marked`, `no-read-back`, `zone-not-checked`, `lan-batch-not-checked`,
  `unreadable-is-unset`: the same rule dropped as before; each still fails exactly its cases).

### M3 Three rules of `init_flags` that no case could fail

No change to `key-login-test.sh` for this; cases only (`case_init_rules` in `key-login-cases.sh`).

### Cases of this round, the plant of each, and the run without the fix

Login test (`key-login-selftest.sh`: 55 lines now, was 39):

| Finding | Case | Plant (a copy of the test without the rule) | With the plant |
| :--- | :--- | :--- | :--- |
| M1 | `start-link-missing-refused` (no `S19dropbear`, no `K50dropbear`), `only-the-stop-link-refused`, `start-link-to-another-file-refused` (`S19dropbear -> ../init.d/cron`), `start-link-a-copy-refused` (the init script copied in its place) | `no-boot-link-rule` | passes each of the four images, exit 0 (`plant-no-boot-link-rule-passes-*`) |
| M3 i | `init-script-arguments-accepted-by-the-dropbear` (GatewayPorts 1, IdleTimeout 600, RecvWindowSize 65536: exit 0), `init-script-arguments-in-the-argv-of-the-dropbear`: the test is held at its first client and the command line of the dropbear it started (the process whose root is the work folder's copy, `/proc/PID/cmdline`) must end in exactly `-E -F -s -a -g -b /etc/banner.ssh -I 600 -K 300 -T 3 -W 65536 -r /tmp/hostkey -P /tmp/dropbear.pid -p 127.0.0.1:22022` | `arguments-not-passed-on` (the check's change) | the argv case fails (`-E -F -s -g -r ...`), while the plant still ends with exit 0 (`plant-arguments-not-passed-on-passes-by-exit-status`: why exit 0 alone proved nothing) |
| M3 ii | `unknown-argument-refused` (the image's init script gives `-j` more) | `unknown-argument-ignored` | passes, exit 0 |
| M3 iii | `root-password-login-on-refused` (`RootPasswordAuth 'on'`) | `root-password-rule-dropped` | passes, exit 0 |

First boot (`firstboot-cases.sh` through `hotplug-selftest.sh`; `logger` is a recording function there):

| Finding | Case | Plant | With the plant |
| :--- | :--- | :--- | :--- |
| M2 state 1 | `lanfix-remade-after-network-file-lost-its-tail`: a boot whose last batch fails (lan is DHCP, no identity marker), then the file is cut from the `lanfix` section on (`lanfix`, `mob`, `wwan` gone); the state before the boot is checked (no fixed address); one boot converges | `no-repair` | fails |
| M2 state 2 | `lanfix-remade-after-network-file-made-anew`: the same boot, the file emptied and made again by the image's `config_generate` (equal to the stock file), marker set; one boot converges | `no-repair` | fails |
| M2 state 3 | `lanfix-remade-after-removal-with-the-identity-marker`: converged, then `lanfix` and the identity marker deleted, the script brought again; one boot converges | `no-repair` | fails |
| M2 exception | `lanfix-removed-by-owner-stays-removed`: both markers, `lanfix` and its zone entry deleted: nothing changes, one uci call | `guard-removed` (earlier round; this case added to its list) | fails |
| M2 guessed name | `lanfix-remade-on-a-guessed-name-not-marked`: marker set, the stock file without `network.lan.device`: two boots keep the stock address, set `lanfix`, mark nothing, keep the script; with the name the next boot converges | `no-repair`, `guessed-keeps-marker` | fails with each |
| M2 log | `ends-unfinished-with-one-log-line`: no bridge name, unparsable `system`, the identity batch failing, `lanfix` without address: exactly one line each, with the tag and the reason; a boot that converges and a boot with both markers: none | `no-log-line` | fails |

Seen failing without the fix (2026-11-21, logs in the round's scratch folder `a3-3fix5/logs`, not kept in the tree):

- M2: the six new first-boot cases against the identity script of `8a64efd` (`M2-without-fix.log`):
  `FAIL lanfix-remade-after-network-file-lost-its-tail: the state before the boot was right; after it: lan
  dhcp/@br-lan lanfix /@ ... markers id= lanfix=1 kept=yes` (no fixed address, as the check found); the same
  for `-made-anew` (lan static 192.168.1.1, no lanfix) and `-removal-with-the-identity-marker` (lan dhcp, no
  lanfix); `FAIL lanfix-remade-on-a-guessed-name-not-marked`; `FAIL ends-unfinished-with-one-log-line` (no line
  in any of the four); `PASS lanfix-removed-by-owner-stays-removed` (the exception held before too). Exit 1.
- M1: the whole login self-test from a copy in which `boot_link` returns at once (`login-removed-M1-boot-link.log`):
  the four cases `FAIL ...: rc 0`, the run ends `key-login-selftest: FAILED`, exit 1.
- M3: the same with each of the check's three changes made in the copy: (i) `FAIL
  init-script-arguments-in-the-argv-of-the-dropbear: argv of the started dropbear:
  /usr/libexec/qemu-binfmt/mips-binfmt-P /usr/sbin/dropbear /usr/sbin/dropbear -E -F -s -g -r /tmp/hostkey -P
  /tmp/dropbear.pid -p 127.0.0.1:22022`; (ii) `FAIL unknown-argument-refused: rc 0`; (iii) `FAIL
  root-password-login-on-refused: rc 0`. Each of the three runs then stops with exit 2 at the plant of the same
  rule, which finds nothing left to change in the copy.

### Two small ones from the minors

- `out_folder` asks for `flock` by name before it locks `--out` (`flock is needed on the PC`, exit 2); without
  it the missing tool read as "in use by another run". The recipe has no list of required tools; this is the
  one place where a missing tool gave a wrong message. No case.
- The "in use by another run of the recipe" message now adds that a dropbear or an ipktool agent a killed run
  left behind can hold the lock too.

### Where each check ran

All on the PC (x86-64, WSL2, 4 cores), 2026-11-21, one self-test at a time with `nice -n 10`, beside other
agents' work (load average 4.5 to 5.6); MIPS code of the 22.03.7 ath79 root file system through the PC's
qemu-mips binfmt entry. Nothing ran on a router. `tools/gate.sh` was not run in this round (the orchestrator
runs it).

| Check | Lines | Result |
| :--- | :--- | :--- |
| `key-login-selftest.sh` | 55 PASS (35 cases, 20 plants; was 39) | exit 0, 169 s |
| `imagebuilder-selftest.sh` | 120 PASS (84 cases, 36 plants; unchanged) | exit 0, 288 s |
| `hotplug-selftest.sh` | 83 PASS: 45 data stick (unchanged), 27 first-boot cases, 11 first-boot plants (was 21 and 8) | exit 0 at the first run, 1537 s (25 min 37 s); `repair-fast-no-wait` passed |
| `shellcheck -x --severity=style` on the changed `.sh` files | | no finding |
| trial build, `--offline --login-identity` with a throw-away key made for it | step 0 to 5 of the login test on the root file system the ImageBuilder made (it holds the start link) | exit 0, 117 s; 104 packages equal to the lock; sysupgrade 5,374,781 B (sha256 f42bb3f1...62d9), `LOGIN-TEST: passed (real login)`; not for flashing |

### Open after this round

- The log line at boot time on a device (above); the `/dev/kmsg` branch is unverified.
- The repair's delete of the marker on a guessed name is not walked through failing uci calls.
- `firstboot-cases.sh` is 555 lines (the plan's "about 500").
- `/etc/init.d/dropbear` executable: not a rule of step 0.
- The earlier section's limit "the identity part is not started when `lanfix` is marked but no longer there" is
  no longer true: that state is repaired.

## Part RT-1043a3-3, micro-round of 2026-11-21 (after the fifth independent check)

Nothing was flashed; no router was touched. The fifth check passed M1 and M3 and found M2 repaired only when
the `lanfix` section is gone altogether. Three points of `90-nmb-identity` were changed; nothing else of the
script, and no other tool.

### 1 One test for "lanfix is complete", asked in both places

`nmb_lanfix_ok`: read from flash (nothing of `network` waiting in `/tmp/.uci`), `network.lanfix` is an
interface with `proto` static, `device` equal to the LAN device in use, `ipaddr` 192.168.243.1 and `netmask`
255.255.255.0.

- **The values are the fixed ones**, not "any valid IPv4 address with a netmask". No existing case has an
  owner's `lanfix` address in a state other than both markers set (there the script still ends after its one
  read and touches nothing), so nothing had to be kept. Consequence, to be known: with the identity marker
  deleted by hand, an owner's own `lanfix` address is written back to 192.168.243.1 at the next boot.
- **The repair decision:** lanfix marker set, identity marker not, and the test fails (the section is missing,
  or any of its lines is, or it is on another device): the whole section is written again and read back with
  the same test, then the zone entry, as on a first boot.
- **The gate:** the stock address goes, and `lan` becomes a DHCP client, only when the same test holds on what
  is read from flash then. Before, the gate asked for a static `lanfix` with some address and some device, not
  for the netmask: a file cut after the `ipaddr` line ended with both markers and a `lanfix` without netmask.
- **The LAN device in use** is now found before the decision in every state but "both markers" (it was found
  only when `lanfix` was to be written), because the test needs it. One line follows from that and is
  stricter than before: **on a guessed name the script never marks anything and never touches `lan`**, also
  when `lanfix` is complete and marked (case `guessed-name-with-a-complete-lanfix-keeps-the-stock-address`;
  before, the identity part went on there). Without any name nothing is changed in any state.
- A first boot still makes 23 uci calls; with both markers set, 1.

### 2 On a guessed name the marker goes first

When the repair runs on a guessed bridge name, `system.nmb.lanfix` is deleted and committed **before**
`lanfix` is written (it was the last step). The script killed between the two can no longer leave "lanfix on
a guess, and its marker". The delete is not read back: since point 1 a marker that survived would not let the
next boot touch `lan` either.

### 3 The log line says what lan is

No text says "the stock address stays" any more. Every line of `nmb_end` now ends with what uci shows of
`lan` at that moment: `; lan has its static address`, `; lan is static without an address`,
`; lan is a DHCP client`, or `; what lan is cannot be read` (one more uci call, only when the script ends
unfinished). The texts before it say what the script did (`lan was not touched`).

### Cases, plants, and the run without the fix

`firstboot-cases.sh` had grown past the plan's size; the repair and log cases are now in
`tools/router/firstboot-repair-cases.sh` (sourced by it; `hotplug-selftest.sh` copies both). Two fault modes
were added to the recorded uci: `cutK` (a batch ends after its first K lines) and `kill` (the script is killed
with SIGKILL before the call: the boot's subshell, found by its pid; the shell's own notice "Killed" on
stderr is that).

| Point | Case | Plant | With the plant |
| :--- | :--- | :--- | :--- |
| 1 repair | `lanfix-remade-after-network-file-lost-its-tail (6 cuts)`: lan a DHCP client, the file cut before the `lanfix` section and after each of its five lines (header, proto, device, ipaddr, netmask); the state before each boot is checked (no fixed address, but for the whole section); one boot converges | `no-repair` | fails |
| 1 gate | `stock-address-not-removed-while-lanfix-has-no-netmask`: lan has the stock address, `lanfix` is marked and cut after `ipaddr`; after each of two boots a fixed address is on the LAN (the stock one, or a complete `lanfix`) | `no-repair` (the gate alone); `no-repair-loose-gate` | passes with `no-repair` (the gate holds the stock address by itself); fails with `no-repair-loose-gate` |
| 1 cut batch | `lanfix-batch-cut-then-committed-is-remade`: the repair's batch ends after 4 of 6 lines and the boot's `uci commit` writes that half; from the stock file (lan static) and from the file without its tail; the cut boot keeps the script and the stock address, the next boot converges | `no-repair` | fails |
| 1 guessed, complete | `guessed-name-with-a-complete-lanfix-keeps-the-stock-address` | `guessed-name-marked` (earlier round) | fails |
| 2 | `walk-guessed-repair-kill (14 uci calls)`: the script killed before each uci call of the repair on a guessed name; after the kill: the stock address, no identity marker, never both a `lanfix` section and its marker; the next boot: `lanfix` complete on the guess, nothing marked, the stock address; with the name the boot after it converges | `guessed-keeps-marker` | fails (and `lanfix-remade-on-a-guessed-name-not-marked`) |
| 3 | `ends-unfinished-with-one-log-line`: each line must name what lan is (static with its address in two boots, a DHCP client in two) and must not hold "stock address stays" | `no-log-line`, `log-says-static` | fails with each |

`c_gate` (`stock-address-kept-without-lanfix`) lost its kind `no-address`: it asserted that a `lanfix` without
address is left as it is, which point 1 removes. Its kind `not-in-zone` is unchanged and the plant `no-gate`
still fails it. In `c_log` the boot "lanfix without address" (now repaired, so it logs nothing) is replaced
by "lanfix not in the lan zone while lan is a DHCP client". The sed texts of the plants `guessed-name-marked`,
`no-read-back`, `no-repair` and `guessed-keeps-marker` follow the new lines; each drops the same rule.

Seen failing without the fix (the new cases against the identity script of `3bd7b67`, log
`a3-3fix5/logs/r2-without-fix.log`, exit 1):

- `FAIL lanfix-remade-after-network-file-lost-its-tail`: cut1, cut2, cut3 `lan dhcp ... id= lanfix=1 kept=yes`
  (no fixed address, never repaired); cut4 `lanfix static/192.168.243.1@br-lan ... id=1 lanfix=1 kept=no`
  (both markers, no netmask).
- `FAIL stock-address-not-removed-while-lanfix-has-no-netmask`: boot1 `lan dhcp ... netmask ''`.
- `FAIL lanfix-batch-cut-then-committed-is-remade`: both starts end `lan dhcp ... id=1 ... netmask ''`.
- `FAIL guessed-name-with-a-complete-lanfix-keeps-the-stock-address`: boot1 `lan dhcp/@ ... id=1`.
- `FAIL walk-guessed-repair-kill`: from N=8 on `lanfix-on-the-guess-and-its-marker`, and the next boot
  `lan dhcp/@ ... id=1`: the stock address removed on a guess.
- `FAIL ends-unfinished-with-one-log-line`: no line names lan; one says `the stock address stays` with lan a
  DHCP client.

### Where each check ran

On the PC, 2026-11-21, `nice -n 10`, beside other agents' work (load average about 6); nothing on a router.
`key-login-selftest.sh` and `imagebuilder-selftest.sh` were not run again: none of their files changed.
`tools/gate.sh` was not run (the orchestrator runs it). No trial build in this micro-round: the identity script
in an image was last built in the round above, before these three points.

| Check | Lines | Result |
| :--- | :--- | :--- |
| `hotplug-selftest.sh` | 89 PASS: 45 data stick (unchanged), 31 first-boot cases, 13 first-boot plants (was 27 and 11) | exit 0 at the first run, 1799 s (30 min); `repair-fast-no-wait` passed; stderr: 27 times the shell's "Killed" (the kill walk, once with the script and once with its plant) and the two lines of the data stick part that were there before |
| `shellcheck -x --severity=style` on the changed `.sh` files | | no finding |

### Open after the micro-round

- A `lanfix` that is complete but not in the firewall's `lan` zone is still not repaired (the gate holds the
  stock address; with lan already a DHCP client the unit answers on `lanfix` only if the firewall lets it in).
  Not one of the three points; said here so that it is not lost.
- The early delete of the marker is not read back (point 2).
- The log line at boot time on a device, and the `/dev/kmsg` branch: as before, not seen on a device.
- The `kill` walk covers the repair on a guessed name only; the other walks fail or silence calls, as before.

## Part RT-1043a3-2, narrow round after the verify (2026-11-20)

Verifier findings M1, M2, M3, M5 and the owner's decision B. M4 and M6 are not part of it.

### Differences from the brief, section 5

- **5.2 program, default action:** a number the 5.10 o32 table (`sysnum_linux_mips.txt`) does not have gets
  `ENOSYS`, as the kernel itself would answer, so that Go's fallbacks run (for example `epoll_pwait2` 4441, which
  the runtime tries before `epoll_pwait`). A number of the table that is not allowed keeps `EPERM`. `clone3`
  (4435, in the table) gets `ENOSYS` too (`nosys_linux_mips.txt`): its flags are behind a pointer.
- **5.1 arguments:** the filter now reads one argument: the flags of `clone` (first argument on o32), low half at
  offset 20 on big-endian (16 on little-endian; the byte order is taken from the `AUDIT_ARCH` value). Any of
  `CLONE_NEWNS`, `NEWUSER`, `NEWPID`, `NEWNET`, `NEWUTS`, `NEWIPC`, `NEWCGROUP`, `NEWTIME` gives `EPERM`.
- **5.3 reserve:** the file has four columns (name, group, source, reason); `seccompgen justify`, run in
  `router:seccomp-drift`, prints every allowed call with its source (trace, runtime file, syscall file and linked
  symbol, kernel) and fails on one with none. The group `twin` is gone. Thirteen names of the brief's list had no
  source and were removed: `clock_gettime64`, `clock_nanosleep`, `clock_nanosleep_time64`, `fstatat64`,
  `fstatfs64`, `getdents64`, `getegid`, `geteuid`, `getgid`, `getuid`, `getrandom`, `pwrite64`, `readlinkat`
  (no function that issues them is linked into the router `nmbd` or `jailprobe`, and no trace shows them).
  `fstat64` and `_llseek` are linked by `jailprobe` only. A package that starts to use one of them adds the line
  with its source, as RT-1043b must do for the daemon's calls anyway.
- **A3-R08:** the test no longer reads the `Seccomp` and `NoNewPrivs` lines of the thread status files (owner
  decision B); the proof on the real kernel is the `EPERM` seen on two threads that existed before the install.

## Part RT-1043a3-2, second narrow round (2026-11-20)

Five findings of the independent check of the first round. The filter's answers changed in one place
only (clone, finding 3); the rest is the gate's proof.

### What changed

- **Finding 1, justify:** a `syscall` line of `reserve_linux_mips.txt` names `file#function`. The function must
  now issue this very call in the linked code: `seccompgen scan` lists the system call sites of the linked
  linux/mips program with their numbers, and `justify` wants a site of that function with the call's number.
  Before, any linked function justified any call (`socket … #syscall.Close` passed).
- **Finding 2, the reverse check:** `seccompgen linked` (new, in `router:seccomp-drift`) takes the scan of
  `nmbd` and `jailprobe`, each as shipped (`-s -w`) and built without inlining, and fails on a call that is
  linked but not allowed unless the pair call/function is reviewed in
  `internal/sandbox/linked_refused_linux_mips.txt`; a site whose number is not a constant is listed as `?` and
  needs a line too; a line that matches nothing fails as well.
- **Finding 3, clone:** the rule needs `CLONE_THREAD` (0x10000) and no namespace flag. `clone(SIGCHLD)`, a bare
  `clone(0)` and Go's pidfd probe (`CLONE_VFORK|CLONE_VM|CLONE_PIDFD`) get `EPERM`. The rule is seven
  instructions now (`and need; jeq need`).
- **Finding 4:** the fixture of `TestGenerateRanges` has a hole of one number (4005 between 4004 and 4006).
- **Finding 5:** the comment in `consts_linux_mips_test.go` (the go1.27.4 runtime issues `epoll_pwait` 4313 only).

### How the scan works, and what it does not see

`tools/router/seccompgen/mips.go` reads each function in address order and keeps, per straight line of code,
which registers and stack words hold a constant or one of the function's own argument words. A site is a
`syscall` instruction (number in v0) or a call of a stub; a stub is a function that hands one of its own
argument words on as the number (`internal/runtime/syscall/linux.Syscall6`, `syscall.rawVforkSyscall`,
`syscall.rawSyscallNoError` directly; `syscall.RawSyscall6`, `RawSyscall`, `Syscall`, `Syscall6` through them).
The stubs are found by the scan (a fixed point), not listed by hand. Whatever it has no rule for makes it
forget: branch targets, calls, a used delay slot, an unknown instruction, an odd stack pointer, a jump through
a register, an argument word that is stored to or whose address is taken. The function list is Go's own table
(`.gopclntab`, present in the stripped program) or the ELF symbol table; the gate runs both on the builds
without inlining and compares the listings.

Reported as `?`: a number that is not a constant, code outside every function, a jump into the middle of a
function, a stub whose address is a word of the program's data (a function value).

Not seen, by design:

- a stub reached through a function pointer that is computed at run time and stored nowhere in the data;
- a store through a register other than sp into the outgoing argument words of a frame (Go does not take
  their address);
- the flags of a call: `clone` counts as allowed, although the filter refuses it without `CLONE_THREAD`
  (`syscall.doCheckClonePidfd`, linked through `os.checkPidfd`, issues such a clone and gets `EPERM`);
- an allowed call that no linked function issues is listed by nothing (not part of this round). Today:
  `fstat64` and `_llseek` have a site in `jailprobe` only; `pipe2` and `setitimer` have none in either
  program; `rt_sigreturn` and `restart_syscall` have none because the kernel's own signal return code issues
  them.

The scan was compared by hand with `mips-linux-gnu-objdump -d` (binutils, on the PC, not part of the gate):
39 `syscall` instructions in `nmbd` and 39 sites with via `syscall`; 35 `jal` to the seven stubs and 35 sites
or stub lines through a stub.

### What the reverse scan lists today (go1.27.4, 2026-11-20)

49 calls in the four listings, 42 allowed. Refused and reviewed:

| Call | Number | Function(s) | Why it may stay |
| :--- | :--- | :--- | :--- |
| `pidfd_open` | 4434 | `internal/syscall/unix.PidFDOpen` | first call of `os.checkPidfd`; `EPERM` means "no pidfd" |
| `pidfd_send_signal` | 4424 | `internal/syscall/unix.PidFDSendSignal`, `os.checkPidfd` (inlined) | after `pidfd_open`, not reached |
| `waitid` | 4278 | `internal/syscall/unix.Waitid`, `os.checkClonePidfd` | after `pidfd_open`, not reached |
| `wait4` | 4114 | `syscall.wait4` | `syscall.os_checkClonePidfd` after its refused clone |
| `mmap2` | 4210 | `syscall.mmap2` | `syscall.mmap` kept through the variable `syscall.mapper`; `syscall.Mmap` not linked |
| `seccomp` | 4352 | `sandbox.realKernel.setFilter`, `sandbox.(*realKernel).setFilter` | the installation itself |
| `?` | none | `runtime.runPerThreadSyscall` | runs what `syscall.AllThreadsSyscall` stored; nothing that stores one is linked |

`os.checkPidfd` is kept by the linker through the package variable `os.checkPidfdOnce`; `os.StartProcess` and
`os.FindProcess`, which would call it, are not linked.

### Where each check ran

| Finding | Test | Where |
| :--- | :--- | :--- |
| 1 | `TestJustifyNone` (linked, issues another call; a stub; no constant), `TestJustifyPlantedSymbol` | PC, Q |
| 1 | `seccompgen justify` on the scan of the real programs | `router:seccomp-drift` |
| 2 | `TestScanFunc`, `TestScanProgram`, `TestScanUnresolved`, `TestScanRefuses`, `TestParseFinding`, `FuzzScanFunc`, `FuzzParseFinding` | PC, Q (fuzzing PC only) |
| 2 | `TestLinkedCalls`, `TestLinkedProblems`, `TestParseLinked`, `TestLinkedCommand`, `TestCommittedLinkedFile` | PC, Q |
| 2 | `seccompgen scan` and `linked` on the real programs; listings from both function tables compared | `router:seccomp-trace`, `router:seccomp-drift` |
| 3 | `TestCloneRule`, `TestRuleWithoutNeed`, `TestBuildLimits`, `TestMipsCloneNeedsThread` (the router's own program, interpreted) | PC, Q |
| 3 | `TestRealKernel`: `clone(SIGCHLD)` gives `EPERM`, four new threads start after the install | PC's amd64 kernel only |
| 4 | `TestGenerateRanges` | PC, Q |

The filter is **not** active in any qemu-mips-static run: qemu-user answers `seccomp` with `ENOSYS`. That thread
creation works with the new rule is shown on the PC's amd64 kernel (same rule, same builder) and, for MIPS, by
interpreting the router's program over the runtime's clone flags; a MIPS kernel has not run it (the guest
steps are RT-1043c's).

### Planted faults of this round (each seen failing once, 2026-11-20; the tree restored after each)

In the code, with the package's tests on the PC:

| Fault | Caught by |
| :--- | :--- |
| justify accepts any function that issues some call (the state before) | `TestJustifyNone`, `TestJustifyPlantedSymbol` |
| linked skips sites without a constant; takes a review for any function of the call; reports no stale line | `TestLinkedCalls`, `TestLinkedProblems`, `TestLinkedCommand` |
| scan leaves out sites without a constant; code outside functions; function values; jumps into the middle | `TestScanUnresolved` |
| scan does not forget at a branch target, after a call or return, in a used delay slot, at an unknown instruction, with lost argument words, with an odd stack pointer or a jump through a register | `TestScanFunc` |
| the builder ignores the need bits; allows where it must refuse; the test's own spec without need | `TestCloneRule`, `TestRealKernel` (`clone(SIGCHLD)` gave a pid) |
| the router's spec without `need: cloneThread` | `TestMipsCloneNeedsThread` (qemu-mips; the file is not compiled on amd64) |
| ranges merge across a hole of one (`+2`) | `TestGenerateRanges`; with the fixture of the first round the same fault passed |

In the tree, with `tools/router/build.sh --no-test` (`router:seccomp-drift` failed each time, the other steps passed):

| Fault | Message |
| :--- | :--- |
| reserve line `socket syscall syscall/zsyscall_linux_mips.go#syscall.Close planted`, gen run | justify: `syscall.Close is linked but issues 4006, not socket (4183)` |
| the `wait4` line removed from the reviewed file | linked: `wait4 in syscall.wait4 is linked but the filter refuses it` |
| the `?` line removed | linked: `? in runtime.runPerThreadSyscall issues a system call whose number is not a constant` |
| jailprobe links `syscall.Getppid()` behind a condition no run meets (no trace shows it) | linked: `getppid in main.run` (shipped) and `in syscall.Getppid` (no inlining) |
| the same with `syscall.Setuid(0)` | linked: `setuid in syscall.Setuid` |
| the same with `syscall.RawSyscall(uintptr(len(args))+4000, …)` | linked: `? in main.run` |
| the same with `syscall.RawSyscall` or `syscall.Syscall` in a function value, called with 4064 | linked: `? in syscall.RawSyscall`, `? in syscall.Syscall` (address stored in the data) |

A function that nothing reaches is not linked and so not reported: a package variable holding such a function
was removed by the linker, and the step passed, as it should.
