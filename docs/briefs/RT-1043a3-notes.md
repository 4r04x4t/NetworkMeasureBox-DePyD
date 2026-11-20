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
| Serial console, bootloader TFTP recovery | hardware access; no key | not in this package (RT-1043f checklist) |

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
  ways back are the serial console and the bootloader's TFTP recovery. The earlier text ("failsafe is the way in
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
  Open: if the worker does not end within 5 s of the TERM (a mount that hangs in the kernel), the hook kills it,
  and a mount that completes after that is not undone.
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
