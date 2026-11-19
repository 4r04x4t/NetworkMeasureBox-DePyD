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

- Root's shadow entry is `root:*:...`, not `!`: dropbear 2022.82 takes the shadow hash for its account check and
  refuses every login, key login too, when it starts with `!` (`svr-auth.c` checkusername; read from memory of
  the source, not re-read here: U-24). `*` is no usable password and does not lock the account.
- The worker's status files are in the root-owned `/var/run/nmb-data/` (checked root 0755, not a link), not in
  `/tmp/nmb/`: that folder belongs to uid 372, and root writing named files there would follow a link nmbd
  planted. nmbd (RT-1043b or later) reads them there.
- The worker writes its own pid file after it holds its `flock` and the hook starts it with `start-stop-daemon -S
  -b -p` without `-m`: with `-m`, a second start whose worker then lost the lock overwrote the pid file, and
  `remove` stopped the wrong process (found by `one-worker` + `hook-detached-and-remove`).
- The ImageBuilder's own `packages/` folder held an older `nmbd_0.0.0~git8755a5c03d82` from RT-1043g; the
  ImageBuilder chose it over the new one, and its `Depends` pulled `procd-seccomp` back. The recipe now empties
  `packages/` of `.ipk` and index files in the throw-away copy before adding the verified package, and checks
  after the build that the manifest names `nmbd <version>` and none of the removed packages (selftest
  `removed-package-in-image`). The original ImageBuilder was not changed.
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
- U-24 (dropbear `!` rule) not re-read from the source.
- The data stick cases run with stub `mount`/`fsck.fat`; the real vfat mount and fsck.fat exit codes are U-18,
  U-23 (guest or device).
