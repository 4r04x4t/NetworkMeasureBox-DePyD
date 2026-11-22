# Notes RT-1043b4: capped run folder and one-line crashes

Implementer round of `docs/briefs/RT-1043b4.md` (written first, same branch) on `pkg/RT-1043b4` from int/2
`e9097d6`. Nothing ran on the router; `tools/gate.sh` was not run. Guest runs: malta/be 22.03.7 initramfs
(SHA-256 `47a80b28...ac33b7`), `qemu-system.sh --daemon-steps --ram 64`, one guest under
`~/nmb-work/qemu.lock`; outputs and console logs in `~/nmb-work/RT-1043b4/`.

## 1. Decision (brief section 3)

- **/tmp guard:** a tmpfs of its own on `/tmp/nmb` (`size=64k,nr_inodes=32,mode=0755,nosuid,nodev,noexec`),
  mounted by the init script once per boot after the symlink/owner check, never unmounted; a failed or
  foreign mount refuses the start. `fsize` 1,048,576 -> 16,384. No in-daemon byte counter (the kernel caps the
  sum and each file; the markers keep their 1 KiB rule; a counter could not see the runtime's writes).
- **Crashes:** the daemon moves fd 2 onto `RUN/nmbd/crash.txt` right after the folder is locked
  (`fcntl(F_DUPFD_CLOEXEC)` keeps the pipe for its own lines, `dup3(fd, 2, 0)`; the filter allows `dup3` only
  with new descriptor 2). Next start: trace copied to `lastcrash.txt`, `crash.txt` emptied, one
  `crash_trace` line (`crit`, `bytes`, scrubbed first line <= 160 B). `GOTRACEBACK`/`SetTraceback` rejected:
  a runtime throw forces level 2, and the observed crash is before `parsedebugvars`.
- **Residual:** a crash in the runtime's start-up (before `main`) still writes the runtime's text to the
  log; measured by `system:crashloop-early`.

## 2. Guest evidence (run 1, `151b943` package, guest half of `151b943`)

| Step | Seen | Result |
| :--- | :--- | :--- |
| `system:limits` | `Max file size 16384 16384 bytes` | ok |
| `system:respawn`, `-counts` | 7 kills, `starts: 8`, `unclean: 7`, run folder 6 entries / 184 B before and after (crash.txt is the new 0-byte entry) | ok |
| `system:rss` | VmRSS 5,240 kB, VmData 5,720 kB, go_sys_kb 5,515, MemAvailable 9,172 kB | ok |
| `system:tmp-full` | run root `tmpfs ... size=64k,nr_inodes=32,mode=755`, 64 kB; root's fill stopped at 57,344 B, 0 kB free; start exit 0, one process, `daemon: degraded`, `errors: 1 run_write_failed`; run root bytes 57,571 -> 57,450 (the old `run.json` removed, b1 rule); `/tmp` filled by 1,436 kB under the daemon, `--status` ok | FAILED on the runner rule (equality); fixed to "not more", re-judged on the record: ok |
| `system:crashloop` (SIGABRT, 300 s) | 7 aborts, 8 starts, **46 log lines** (6 per start: ujail's exec and exit, `crash_trace`, `component_start`, `sandbox_state`, `status_listen_ok`), 7 `crash_trace` lines, no runtime text in the log, `lastcrash.txt` 9,724 B starting `SIGABRT: abort` | FAILED on MemAvailable 10,620 -> 9,520 kB: taken with the last daemon alive; rule fixed (taken after the stop). The next step's figure after the stop: 10,536 kB (-84 kB): re-judged ok |
| `system:crashloop-early` (2 MiB data, 120 s) | 4 starts, 156 lines (39 per start: the residual), MemAvailable 10,536 -> 10,508 kB, no file changed | ok |
| `system:fw` | no fw4 include shipped (known since RT-1043c2) | FAILED (known) |
| all other steps | daemon-start, status, stop, writes (6 names, all under `/tmp/nmb`), etc-ro, etc-full, ssh (5 states), boot-order, log (88 lines, all whole), user-clash | ok |

Exit code 1 (fw, tmp-full, crashloop). Run 2 with the two corrected rules: section 3.

## 3. Run 2 (same package, guest half and rules of `6144e82`)

Exit code 1, **only `system:fw`** failed (known). Every other step ok, among them:

- `system:limits`: fsize 16384; `system:rss`: VmRSS 5,236 kB, VmData 5,720 kB, MemAvailable 8,820 kB.
- `system:respawn`: `starts: 8`, `unclean: 7`, run folder 6 entries / 184 B unchanged.
- `system:tmp-full`: run root `tmpfs ... size=64k,nr_inodes=32,mode=755`, 64 kB; fill stopped at 57,344 B;
  start exit 0, one process, `degraded` + `run_write_failed`, bytes 57,571 -> 57,450; `/tmp` filled by
  1,160 kB under the daemon, `--status` ok.
- `system:crashloop`: 8 aborts, 8 starts, **47 log lines (about 6 per start, of them 2 for the crash:
  `crash_trace` and ujail's exit line; before: about 37)**, 7 `crash_trace` lines, none of the runtime's
  text in the log, `lastcrash.txt` 9,898 B, first line `SIGABRT: abort`, MemAvailable 10,332 -> 10,300 kB.
- `system:crashloop-early` (the residual): 4 starts in 120 s, 157 lines (about 39 per start), MemAvailable
  10,300 -> 10,260 kB, no file changed.
- ssh (5 states), boot-order, log (88 lines, all whole), user-clash, writes, etc-ro, etc-full: ok.

## 4. PC runs (commit `151b943` unless named)

| What | Result |
| :--- | :--- |
| `go test -p 1 ./...` (amd64) | exit 0 |
| `go vet ./...` linux amd64, arm64, arm, mips, mipsle, default and `-tags router` | exit 0 all ten |
| `go test -exec qemu-mips-static -run Mips ./internal/sandbox` | exit 0 (TestMipsDup3Rule seen failing with the rule removed) |
| planted faults, unit | redirect removed, own-line writer not replaced, scrub removed: the tests fail |
| `tools/analyse.sh` | exit 1: staticcheck ST1008 and hermeticcheck bareskip in `internal/statefile/folder_test.go` (not touched here; present at `e9097d6`); every other step ok after `8885d37` |
| `tools/router/build.sh --no-test --rootfs` (at the uncommitted tree = `151b943`) | exit 0, all 18 steps (seccomp-trace and -drift with `dup3`, user:init with the mount cases, hotplug 1,493 s) |
| `tools/router/build.sh --no-test` at `151b943` | exit 0; stripped 4,194,495 B (base `e9097d6` the same: page padding), xz 1,050,244 B |
| `tools/router/qemu-selftest.sh` at `6144e82` | 199 cases passed (one run under load before had a `system-place-opkg-rc-ignored` flake on the fake fw step; passed again unloaded) |

## 5. Not done, open

- Nothing on the router. The device must re-check: tmpfs mount at boot, fsize 16 KiB with the real
  workload, the crash file on the 4.x/5.10 device kernel (RT-1043f checklist).
- The residual: a crash before `main` (data limit too small, broken binary) still logs ~39 lines per start.
- Restart reason stays `clean`/`unknown`; a `crash` reason from `crash.txt` is possible now in the same boot
  but needs B-R11 changed (C-03c / owner).
- `--status` does not show the last crash (B-R21 member list); `cat /tmp/nmb/nmbd/lastcrash.txt` as root.
- `spec/`: no vector changed (no spec covers routerd's log events or the init script yet).
- Proposed CHANGELOG line: "RT-1043b4: nmbd's run folder is its own 64 KiB tmpfs and fsize 16 KiB; a crash
  of the running daemon is one `crash_trace` line, the trace in RAM in /tmp/nmb/nmbd/lastcrash.txt (QEMU
  only, not run on the router)."

## 6. Round 2 (independent check of `d1a9ae9`: 1 major, 5 minors), commit `75e24c2`

| # | Finding | Fix | Shown by |
| :--- | :--- | :--- | :--- |
| 1 (major) | nothing pinned "mount only after the root's checks" for an existing root | `user:init`: the planted symlink, the root fixtures (`rootlink`, `rootowner`, `rootfile`) and the symlink-after-mkdir case fail when a `mount` was recorded; `init_symlink_refused` moved to `qemu-user-mounts.sh` | plant `[ ! -e "$RUNROOT" ] \|\| runroot_capped \|\| return 1` before the root's `folder_ready`: real rootfs `user:init` FAILED (4 cases name the mount), the real script ok; self-test case `user-init-mount-first-fails` |
| 2 | `crash_trace` named lastcrash.txt when the copy failed | text and `values.file` say `crash.txt` then; the older lastcrash.txt is removed before the copy (room for one trace, not two); while the folder stays full the line comes once per start, as `run_write_failed` does | `TestFullFolderKeepsTheTrace`, `TestCrashTraceOneLine` (fail with the text check reverted) |
| 3 | a stale `.lastcrash.txt.*.tmp` blocked the next copy | `Sweep` runs before the crash file is handled (moved out of `count`) | `TestStaleCopySweptBeforeTheCopy` (a folder full while the stale file exists; fails without the sweep) |
| 4 | stacked mounts | the last table line decides (it did: awk keeps the last); fixtures `under` (refused) and `over` (accepted) | `user:init` |
| 5 | `d.Stderr = dm.stderr` untested | `TestEarlyEndLinesGoToTheKeptStderr`: panic before the logger and scrubber refusal after the redirect go to the kept stderr | fails with the line deleted |
| 6 | tmp-full could fill /tmp without its mount; "/tmp keeps its room" unasserted | the guest half stops before the fill when the run root's top mount is not a tmpfs; `/tmp` free before/after the fill, at most 16 kB less | fakes `tmp-nomount`, `tmp-room` |

Round 2 runs (commit `75e24c2`): `go test -p 1 ./...` exit 0; analyse gofmt, vet, gocyclo, cleancode,
shellcheck, scriptrules ok, hermeticcheck only the known `internal/statefile/folder_test.go` bareskip;
real-rootfs `qemu-user.sh` user:init exit 0 (all mount cases incl. `under`/`over`), the same with the
mount-first plant exit 1; `qemu-selftest.sh` 201 cases passed; `build.sh --no-test` exit 0.

- **Guest run 3: void.** The host was loaded (load average 5.8 on 4 cores from other agents) and the
  guest's clock ran far fast (a 70 s daemon start in guest time, `mono` 40.8 M ms after 40 min). Every
  `--status` timed out (`status_unreachable`: connect bound 1 s in guest time), 10 steps failed. No RCU
  stall line on the console; the rule "rerun once" was applied.
- **Guest run 4:** exit 1, **only `system:fw`** (known). tmp-full: run root its own 64k tmpfs, fill 57,344 B,
  `/tmp` free 25,808 -> 25,808 kB during the fill, start degraded + `run_write_failed`, bytes 57,573 ->
  57,451. crashloop: 8 aborts, 8 starts, 48 lines, 7 `crash_trace` lines with `"file":"lastcrash.txt"`,
  lastcrash.txt 9,887 B `SIGABRT: abort`, MemAvailable 10,668 -> 10,624 kB. crashloop-early: 4 starts, 157
  lines. Everything else ok.
