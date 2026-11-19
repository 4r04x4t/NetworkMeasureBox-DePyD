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
