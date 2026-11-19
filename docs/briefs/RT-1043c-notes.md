# RT-1043c notes: QEMU test path of the TP-Link TL-WR1043ND v1 port

Implementer step of package RT-1043c (brief `docs/briefs/RT-1043.md` sections 7 and 8, image record
`docs/images/tplink-tl-wr1043nd-v1.md`). Branch `pkg/RT-1043c` from main `a21a6d9`. Written 2026-11-18.

## Files

| File | Job |
| :--- | :--- |
| `tools/router/qemu-user.sh` | user mode: rootfs from the sysupgrade image (or `--rootfs`), `nmbd --version`, every mips test binary under `qemu-mips-static -L <rootfs>`, the init script's `start_service` in the rootfs's own busybox ash |
| `tools/router/qemu-init-shim.sh` | runs inside that ash: recording stubs for `procd_*`, `mkdir`, `chown`, `chmod`; sources the init script and calls `start_service` |
| `tools/router/qemu-user.init.want` | the procd instance the init script must produce (from RT-1043a's script as of its worktree today) |
| `tools/router/qemu-user.notrun` | test binaries user mode cannot run, with the reason (empty today, see below) |
| `tools/router/qemu-init.fixture` | a copy of RT-1043a's `tools/router/files/etc/init.d/nmbd` (read from `~/nmb-work/wt/RT-1043a`, not edited there) for the self-test |
| `tools/router/qemu-system.sh` | system guest runner: image path and SHA-256 as inputs, `-M malta -cpu 24Kc -m 32 -nic none`, one guest at a time under `flock -n ~/nmb-work/qemu.lock`, at most 512 MiB, boot to the console prompt, `free` and `/proc/meminfo`, `poweroff`; on a timeout only its own guest PID is stopped (TERM, then KILL) |
| `tools/router/qemu-fakes/qemu-system-fake`, `qemu-user-fake` | fakes for the self-test |
| `tools/router/qemu-selftest.sh` | 15 hermetic cases against the fakes (no image, no QEMU, no network) |

No Go code, no shared file touched. Shellcheck of all of them: exit 0.

## What ran where (PC, x86-64 WSL2, qemu-mips-static 8.2.2)

1. `tools/router/qemu-selftest.sh`: exit 0, 15 of 15 cases passed.
2. Real user-mode run, exit 0:
   `tools/router/qemu-user.sh --image <firmware set>/openwrt-22.03.7-ath79-generic-tplink_tl-wr1043nd-v1-squashfs-sysupgrade.bin --bin <scratch>/nmbd --tests <scratch>/t --src <worktree> --init tools/router/files/etc/init.d/nmbd`
   - `user:rootfs` ok: squashfs found at byte 2,276,888 (0x22BE18, equals the I-10 record), unpacked without root
     (`unsquashfs` rc 2 only for the device nodes, accepted); the image's busybox runs on its musl loader.
   - `user:version` ok: main's `nmbd` (linux/mips softfloat, `-trimpath -s -w`, built from `a21a6d9`) prints
     `arch: mips`, `gomips: softfloat`.
   - `user:tests` ok: 16 test binaries (every package under `cmd/`, `internal/`, `platform`), each run in its package
     folder: 16 pass, 0 fail. Skips inside binaries (`-test.v`): `ipc` TestPeerCheckWithTwoRealUsers,
     TestImpostorOfAnotherRealUser and `statefile` TestOwnerOfAnotherRealUser (need a second real user; they skip on the
     PC too).
   - `user:init` ok: the recorded procd instance equals `qemu-user.init.want` (respawn, user/group nmb,
     no_new_privs, capabilities, seccomp, jail with log and requirejail, the mounts).
   - Max RSS of the whole run (`/usr/bin/time -f %M`): 46,972 KB (qemu translator included; not a router figure).
3. Planted faults (each in a copy of the runner, the self-test run against it; every one made the named case fail):

| Id | Planted fault | Case that failed |
| :--- | :--- | :--- |
| P1 | rootfs loader check skipped | user-rootfs-needs-loader |
| P2 | `arch: mips` matched as a substring (mipsle passes) | user-version-rejects-mipsle |
| P3 | failing test binaries not counted | user-tests-fail |
| P12 | every test binary labelled pass | user-tests-fail |
| P4 | init diff skipped | user-init-differs |
| P5 | SHA-256 check skipped | system-sha-mismatch-refused |
| P6 | `-m 128` in place of `--ram` | system-ram-32-no-network |
| P7 | `-nic user` (network on) | system-no-network |
| P8 | RAM limit 512 not checked | system-ram-limit |
| P9 | the guest PID not stopped after the timeout | system-hang-stopped-by-pid (first run: the self-test hung, rc 124; the case now runs under `timeout 30`) |
| P10 | lock not taken | system-one-guest-at-a-time |
| P11 | `free`'s Mem line not printed | system-boot-free-stop (first run: not caught, the pattern had an alternation; fixed, then caught) |

## Never ran

- **QEMU system guest with a real image**: the OpenWrt 22.03.7 `malta/be` image is not in the firmware set and was
  not downloaded (brief Q-6 not approved). `qemu-system.sh` ran only against its fake. Boot time, free RAM, `nmbd`
  RSS under procd, opkg install and the firewall include in the guest are **not measured**.
- **opkg install and procd start in the guest**: not written yet; the runner has no way to put the `.ipk` into the
  guest (needs a second drive or 9p, and the real image to try it). Follows the Q-6 answer.
- **procd/ubus in user mode**: procd does not run under qemu-user; only the init script's own logic ran, with stubs.
- **Netlink tests**: no test on main uses netlink today (`grep` of `*.go`: only `tools/hermeticcheck/testdata`), so
  `qemu-user.notrun` is empty. The first netlink package (RT-1043e, N-02) must add its test binaries there with the
  reason "netlink sockets are not emulated by qemu-user".
- **Real router**: nothing was flashed or sent to hardware.

## Findings for other packages

- **RT-1043a: the init script starts `nmbd --daemon`, which main's `nmbd` refuses** (`flag provided but not defined:
  -daemon`, exit 2, seen under `qemu-mips-static -L <rootfs>`). On the router procd would respawn it 5 times and give
  up. Either the skeleton gets `--daemon` (another package) or the init script waits for it.
- `uname -m` in the rootfs's busybox under qemu-mips-static says `x86_64` here; nothing may rely on it in user mode.

## Requests to the orchestrator (shared files)

- `tools/test.sh` (or `tools/gate.sh`): add a step `router:qemu-selftest` running `tools/router/qemu-selftest.sh`
  (hermetic, about 1 minute), and shellcheck of `tools/router/qemu*` if the analysis step does not pick it up.
- Q-6 download request, for the owner: OpenWrt 22.03.7 `targets/malta/be/openwrt-22.03.7-malta-be-vmlinux-initramfs.elf`
  and its line of `sha256sums` from downloads.openwrt.org, checked and recorded like I-10; then
  `qemu-system.sh --image <it> --sha256 <hex>` is the first real guest run.
- CHANGELOG/WORK_STATUS: none written here.

## Gate run

One run, on commit `64e41d9` (tree clean): `GOMAXPROCS=2 NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh`, started
2026-11-18T18:28:48Z, result folder `build/gate/20261118T182848Z-gate-272022`. **Exit code 1** (8 failed entries:
4 steps and the 4 script lines above them). All on the PC (x86-64); tests A, B amd64 offline; C, D under QEMU user
mode arm64; E, F under QEMU user mode arm v7; G compile only (mips, mipsle: compiled, not run, by this gate).

| Failed step | Cause | Whose |
| :--- | :--- | :--- |
| `analyse:scriptrules` | `tools/router/qemu-init-shim.sh` had `set -eu`, not `set -euo pipefail` | **this package**: fixed after the run in the next commit (busybox ash of the 22.03.7 rootfs runs `set -euo pipefail`, checked under qemu; the self-test's fake busybox now uses bash); shellcheck exit 0, self-test 15/15, real `user:init` ok again. **Not re-gated** (one gate run was the budget) |
| `selftest:clean` | the gate self-test's clean copy runs `analyse.sh scriptrules`: the same shim line | this package, the same fix |
| `fuzz:internal/statefile.FuzzStateRead` | the fuzzer passed (`PASS`), then the hermetic wrapper failed it: the fuzz run left `.../FuzzStateRead*/001/{boot,cache,config,log,persist,state/speed/f.json}` behind in its temporary folder | not this package (no Go touched); for the owner of `internal/statefile` / F-06 hermetic wrapper |
| `scan:tree` | privscan: 2 hits in `WORK_STATUS.md` line 110 (an IPv4- and an IPv6-looking value) | not this package: `WORK_STATUS.md` is the orchestrator's file, as on main `a21a6d9` |

Everything else ok: prepare (5), deps (2), build matrix (6; linux-mips stripped 1,835,199 B), analyse (gofmt, vet,
staticcheck, gosec, govulncheck, gocyclo, cleancode, shellcheck, nosec, gosecvet-module), test A-G, 17 of 18 fuzz
targets, register (2), `scan:dist`, 15 of 16 gate self-test cases.

The RT-1043c runners are not part of the gate yet (request above), so the gate ran neither `qemu-selftest.sh` nor
the real `qemu-user.sh` run; those results are the ones in "What ran where".

## Review round 1

Four blocking findings (two were the same signal fault), fixed at the cause:

| Finding | Fix | Test (fails when planted) |
| :--- | :--- | :--- |
| System runner did less than the row: no .ipk, opkg, procd, RSS, firewall | `qemu-system.sh --ipk FILE`: the package goes over the serial console as a base64 here-document to `/tmp/nmb.ipk`, its SHA-256 in the guest is compared with the PC's (`system:ipk`), then `system:opkg` (`opkg install`), `system:procd` (`/etc/init.d/nmbd start`, `pidof nmbd`), `system:rss` (VmRSS, printed `nmbd rss: N kB`), `system:fw` (`fw4 reload` and the ruleset names `nmb`). Every guest command ends with a mark the guest computes from `$?`, so the exit code is read, not guessed. Still no real image (Q-6) | `system-ipk-opkg-procd-rss-fw`, `system-fw-step`, `system-opkg-failure-seen`, `system-fw-failure-seen` (fake answers each command; `FAKE_FAIL=NAME` makes one fail) |
| Not-run path untested | `NMB_QEMU_NOTRUN` overrides the list file | `user-notrun-skipped`, `user-all-notrun-fails`; planted `reason=""`: `user-notrun-skipped` FAIL |
| Guest left running with the lock after SIGTERM/SIGHUP/SIGINT | `cleanup` trap on EXIT, INT, TERM, HUP stops only `$pid` (TERM, 5 s, KILL) and waits; work folder removed after the guest ended; qemu started with `9>&-` | `system-TERM-stops-guest`, `system-HUP-stops-guest` (guest PID gone and `flock -n` free within 15 s); planted kills removed: both FAIL |

Also done from the minors: `test_dir --src` cases (`user-src-missing-folder`, `user-src-folder`); a warning when `--ram`
is above the device's 32 MiB. Self-test: 25 of 25 cases (`tools/router/qemu-selftest.sh`, exit 0), shellcheck exit 0.
SIGINT is not in the self-test: a background job of a script starts with SIGINT ignored and bash cannot trap it, so it
cannot be sent that way; the INT trap is there for an interactive Ctrl-C. While planting, two orphans of my own planted
runner (sleep 3600) were stopped by PID.

Not verified: that the 22.03.7 malta busybox has the `base64` applet and that the console takes a multi-MB here-document
at speed (needs the Q-6 image). `system:fw` will fail honestly on a real guest until RT-1043a ships a firewall include
naming `nmb` (none in its tree today).

Open items (minors, not fixed here):
- `user:init` passes for a command line nmbd refuses (`--daemon`); run the recorded flags against the binary later.
- `qemu-init.fixture` is a copy of RT-1043a's script; switch to the package file or add a drift check when RT-1043a merges.
- `qemu-user.notrun` is empty; RT-1043e/N-02 must add their netlink entries (request: put this in the brief/WORK_STATUS).
- `qemu-user.sh` has no `--sha256` for the rootfs image; the firmware busybox runs unsandboxed as the PC user under
  qemu-user, trusted only by the I-10 checksum. The init shim stubs only mkdir/chown/chmod/procd_*.
- `test_dir` maps every `_` to `/` (fails safe); `squashfs_offset` takes the first `hsqs` (fails safe, loader check after).
- The `user:tests` result does not total not-run binaries.
- Requests (orchestrator): `router:qemu-selftest` and shellcheck of `tools/router/qemu*` in `tools/gate.sh`; Q-6 download
  for the owner (nothing downloaded).

## Review round 2

Three blocking findings, fixed at the cause:

| Finding | Fix | Test (fails when planted) |
| :--- | :--- | :--- |
| `system:procd` could not fail: the fake answered any `/etc/init.d/nmbd*` line | The fake answers only the exact procd command line; any marked command it does not know exits 127, as an unknown command would | `system-procd-failure-seen` (`FAKE_FAIL=procd`); planted `guest procd 'x' \|\| true`: `system-procd-failure-seen` and `system-ipk-opkg-procd-rss-fw` FAIL |
| `system:ipk` SHA-256 comparison could not fail | `FAKE_CORRUPT=1` in the fake drops the last byte of the received package | `system-ipk-corrupt-seen` expects `system:ipk\tFAILED`; planted comparison always true: FAIL |
| Lock did not cover the guest's lifetime (`9>&-`); a SIGKILLed runner left an orphan guest without the lock | qemu is started without `9>&-`, so the guest inherits fd 9 and the lock lasts as long as the runner or its guest; header comment corrected | `system-kill-lock-held-by-guest`: SIGKILL the runner, wait 3 s (its `sleep 1` children also hold fd 9), the lock must still be held while the orphan lives and be free after the test stops that guest by its PID; planted `9>&-` back: FAIL |

Self-test: 28 of 28 cases (`tools/router/qemu-selftest.sh`, exit 0); shellcheck of `tools/router/qemu*` exit 0.

Gate (once, `GOMAXPROCS=2 NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh`): exit 1, 6 failed entries.
- `analyse:scriptrules`: `qemu-system.sh` lines 142, 159, 167 piped to `tail` (from round 1). Fixed after the gate
  run: `sed -n '$p'` instead; the step's own pattern now finds nothing in `tools/router/*.sh` and the self-test still
  passes 28 of 28. Not re-gated (one gate run per round).
- `scan:tree` (and `selftest:clean`, which fails on the same scan in its clean copy): the 2 known hits in
  `WORK_STATUS.md` line 110, the orchestrator's file; not this package.
- The other three entries are the `script:` totals of those steps. Everything else ok (test A-G, fuzz, build matrix).

Open items (minors, not fixed here):
- `system:rss`, free and MemAvailable figures come from fixed fake values; no case for a missing VmRSS line or for
  several nmbd PIDs (`/proc/$(pidof nmbd)/status` breaks on a respawn or with ujail; use `pidof -s` or loop).
- `qemu-user.sh` has no `--sha256` for the sysupgrade image: the firmware busybox and loader run under qemu-mips-static
  as the PC user before anything checks the image; it should check the I-10 checksum before unsquashfs.
- `step_rootfs` accepts unsquashfs exit 2 for any non-fatal error, not only device nodes; a damaged image is caught only
  by the loader check.
- `qemu-init-shim.sh` stubs only mkdir/chown/chmod/procd_*; other commands an init script calls (rm, ln, touch, uci)
  would run on the host. The current fixture calls none.
- Still open from round 1: `user:init` passes the `--daemon` flag main's nmbd refuses (RT-1043a line 15; run the
  recorded flags against the binary); `qemu-init.fixture` has no drift check against RT-1043a's init script (identical
  today); `qemu-user.notrun` is empty (no netlink tests exist yet; RT-1043e/N-02 must add theirs); the `user:tests`
  total does not count not-run binaries or `t.Skip`.
- Not verified on a real guest (needs Q-6): base64 over the console, opkg, procd, RSS, fw.
- Requests (orchestrator), unchanged: a `router:qemu-selftest` step and shellcheck of `tools/router/qemu*` in
  `tools/gate.sh`; the Q-6 download of the OpenWrt 22.03.7 malta/be `vmlinux-initramfs.elf` and its sha256sums line for
  the owner. Nothing was downloaded.
