# Notes RT-1043b: the router daemon (TL-WR1043ND v1)

Implementer notes of the sub-packages of brief `docs/briefs/RT-1043b.md` (section 15). **Nothing here has run on a
router, and the seccomp filter has never run on a mips kernel.** Everything below ran on the PC: amd64 natively and
linux/mips big-endian soft-float under `qemu-mips-static` (user mode), with the OpenWrt 22.03.7 rootfs where a step
needs it. The malta guest proof is sub-package b3; the device is RT-1043f.

## RT-1043b1: daemon core (2026-11-20, branch `pkg/RT-1043b1`, on main plus `pkg/RT-1043a3-2s`)

### What was built

| Part | Where |
| :--- | :--- |
| `nmbd --daemon` (router build): `sandbox.Require` first, the exact refusal line, exit code 1; the full build refuses the option with exit code 2 | `cmd/nmbd/main.go`, `profile_router.go` (`startDaemon`, `daemonMode`, `routerFolder`), `profile_full.go` |
| The daemon body: run folder through checked handles, lock, sweep, `run.json`, `starts.json`, one timer loop, signals, clean stop, panic line | `internal/routerd/routerd.go`, `rundir.go`, `markers.go`, `signals.go` |
| The stdout sink of the log line (F-04c 3.6.1) | `internal/routerd/logline.go` |
| Init script: `/tmp/nmb` `root:root 0755`, `/tmp/nmb/nmbd` `nmb:nmb 0750`, the RT-1043a2 refusals at both levels | `tools/router/files/etc/init.d/nmbd`, `qemu-user.init.want`, `qemu-init-shim.sh` |
| The refusal rule of QEMU user mode (`qemu-user.refuse`), fixtures for both folder levels, the text check | `tools/router/qemu-user.sh`, `qemu-selftest.sh` |
| The trace workload, never packaged | `tools/router/daemonprobe/`, `router:seccomp-trace`, `router:probes` in `tools/router/build.sh` |
| Seccomp allow list: eight calls of `internal/statefile` | `internal/sandbox/allow_linux_mips.txt`, `zallow_linux_mips.go` (generated), `consts_linux_mips_test.go` |
| Size budget and the list of router-only packages | `tools/router/build.sh`, `tools/router/router-only-deps.txt` |

### Size (B-R16)

Measured on the PC, go1.27.4, `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0 -tags router -trimpath
-ldflags='-s -w'`:

| | Stripped B | `xz -9e` B |
| :--- | ---: | ---: |
| skeleton before this package (RT-1043a notes) | 1,835,199 | 493,220 |
| `nmbd` with the daemon core | 3,801,279 | 967,052 to 967,096 (it moves with the stamped revision) |
| old budget | 2,097,152 | 524,288 |
| new budget (measured plus about 5 %, rounded up to 64 KiB; orchestrator's rule, which replaces the brief's 10 %) | 3,997,696 | 1,048,576 |

The brief predicted 3,997,887 B / 1,007,596 B for all of b1 and b2 together; b1 does not link `internal/ipc` and
`internal/status` yet, so **b2 will need the budget raised again** from its own measurement. The image rule of brief
RT-1043a3 6.4 (`router:image-size`) is not on this branch (it comes with RT-1043a3-3), so "the image rule holds" is
**not checked here**; by the brief's arithmetic (squashfs of image c 3,066,381 B plus about 474,000 B more xz than the
skeleton) the image stays below 4,801,000 B, which is an estimate and not a measurement. The RAM cost of the larger
text on a 32 MiB device is not known (guest: b3; device: RT-1043f).

`router:deps` no longer demands that the router build links nothing beyond the full build (the router daemon is such
a package by design). It now compares the difference with `tools/router/router-only-deps.txt` (69 packages for
linux/mips), both ways, and still refuses `net/http`, `crypto/tls`, `crypto/x509`.

### Seccomp: what was added, and from where

Added to `allow_linux_mips.txt` (the traced list; `seccompgen gen` re-run; `router:seccomp-drift` passes `check`,
`runtime`, `justify`, `linked`): **`fchmod`, `fchown`, `flock`, `fsync`, `getdents64`, `getrandom`, `renameat`,
`unlinkat`**. Source of each: seen after the first `seccomp` call in the trace of `daemonprobe --once` (two runs on one
run root; the second reads the first's markers and sweeps a planted temporary file), and the scan of the linked `nmbd`
shows the issuing function: `syscall.Fchmod`, `syscall.Fchown`, `syscall.Flock`, `syscall.Fsync`, `syscall.Getdents`,
`internal/syscall/unix.GetRandom`, `syscall.Renameat`, `syscall.unlinkat`. All are `internal/statefile` working on
descriptors below the checked run folder. No line was needed in `linked_refused_linux_mips.txt`: the linker drops
statefile's socket helpers from `nmbd` and `daemonprobe` (no `socket`, `bind`, `connect`, `unshare`, `fchdir` site is
linked), so the linked-but-refused set is the seven reviewed pairs it was.

`fchmod` and `fchown` left the never-allowed list of `consts_linux_mips_test.go` (brief 5.4); the path forms `chmod`,
`chown`, `lchown`, `fchmodat`, `fchownat` stay on it, and so do, until b2, the whole socket family, `fchdir`, `chdir`,
`adjtimex`, `rename`, `unlink`, `truncate`, `ftruncate`. Brief RT-1043a3 4.3 was corrected in the same commit.

`daemonprobe` takes the folder owner's uid as `--uid`, so that the trace holds no `getuid`, which `nmbd` never calls.

**By hand** (the scan does not see calls reached through closures, method values or reflection): what the daemon's
code and its imports can issue at run time, read from the sources.

| Code | Calls | In the filter |
| :--- | :--- | :--- |
| `internal/statefile` as used (`OpenRootWith`, `Sub`, `TryLock`, `Sweep`, `Read`, `WriteAtomic`, `Close`; all through the `Ops` interface, that is method values) | `openat`, `fstat64`, `flock`, `getdents64`, `_llseek`, `read`, `write`, `getrandom`, `fchown`, `fchmod`, `fsync`, `renameat`, `unlinkat`, `close`, `getpid` | all allowed (traced) |
| `crypto/rand` when `getrandom` is not there | `openat` and `read` of the kernel's random device | allowed; not traced, the 5.10 kernel has `getrandom` |
| `os/signal`, the runtime's signal handling | `rt_sigaction`, `rt_sigprocmask`, `sigaltstack`, `rt_sigreturn`, `tgkill`, `getpid`, `kill` | runtime group |
| `internal/clock` real clock: ticker, `Wall`, `Mono` (`Boot` answers unknown, the zone loader is never called) | `clock_gettime`, `futex`/`futex_time64`, `nanosleep`, `epoll_pwait`, `timer_*` | runtime group |
| writes to stdout and stderr (`os.File`) | `write`; `fcntl`, `epoll_ctl` when the descriptor is non-blocking | allowed |
| `encoding/json`, `internal/redact`, `strictjson` | none (memory only: `mmap`, `munmap`, `madvise`, `brk` through the runtime) | runtime group |
| the runtime: threads, GC, fatal error | `clone` (thread flags only), `mmap`, `munmap`, `madvise`, `mprotect`, `exit`, `exit_group`, `write` | runtime group |
| not used by b1, refused: `ftruncate` (statefile's `Appender`), the folder thread of statefile (`unshare`, `fchdir`, `socket`, `bind`, `connect`, path `chmod`/`lchown`/`rename`/`unlink`), `os.StartProcess` (`clone` without `CLONE_THREAD`, `pidfd_*`, `wait*`) | | `EPERM`; b1 calls none of them (source test `TestNoNetworkAndNoProcess`) |

### Decisions and deviations

1. **The log line is scrubbed per text, not through a `redact.Writer` on the encoded line** (brief 3.6 says the
   latter). Seen while testing: the scrubber reads free text, and on an encoded JSON line the mask of a `key=value`
   pair that ends a string takes the closing quote with it (`"err":"… token=[REDACTED_SECRET],"boot":…`), which is no
   JSON any more. So `msg`, `err` and each value (as `key=value`, so the pair rules see the key) go through the
   scrubber of profile `log` before they are escaped and encoded. Test: `TestPlantedSecretNeverWritten`,
   `FuzzLogLine`. C-03b should know this when it builds the real logger.
2. **No boot id in the shipped b1 binary.** The boot source is b2's (B-R20). `cmd/nmbd` builds its clock with no boot
   source, so the real `nmbd` writes lines and markers without `boot` and `mono` (absent, never a made-up value),
   the restart reason is always `unknown` and `starts` is always 1. The logic for a known boot is tested with the
   fake clock (`TestMarkerTable`, `TestStartsAcrossRuns`). An unknown boot is never "the same boot".
3. **`clock: "unsynced"` on every line** of the shipped b1 binary: the `adjtimex` reader is b2's; the state "cannot
   be read" gives the key (brief 3.7).
4. **No stack in the `panic` line**: it does not fit the 512-byte line bound of the router (brief 3.2, U-B4). The
   line carries the scrubbed panic value, cut to 160 bytes.
5. **`starts` does not count a start whose `starts.json` could not be written** (nothing else remembers it).
   `write_failures` is in the `component_stop` line when a marker write failed. "Degraded" as a status is b2's.
6. **Stop**: the stop path waits for nothing; the test does not move the fake clock after the signal, so any wait in
   it hangs the test. The 2 s bound of the brief is therefore met by construction; it is not timed on a device.
7. **The tick does nothing yet** besides counting: the status touch is b2's.
8. `--daemon` with any other option or argument is a usage error (exit code 2); `--daemon=true` is the same as
   `--daemon` (Go's flag syntax).
9. An existing `/tmp/nmb` owned by `nmb` (made by the init script of an earlier package version in the same boot)
   is now refused ("not owned by root") until the next boot. No such system exists; the folder is RAM.

### Stand-ins (brief 13, B-4), to be replaced by their owners, not extended

| Stand-in | Owner | Where |
| :--- | :--- | :--- |
| stdout sink of the log line (no ring, no file, no run-time level, no `src`, no `stack`) | C-03b | `internal/routerd/logline.go` |
| the panic wrapper is `Run`'s own `recover` (this package starts no goroutine; `TestNoBareGoStatement` holds that) | C-03 | `internal/routerd/routerd.go` |

For the orchestrator's register (brief 13, B-3): `RUN/nmbd/starts.json`, format `nmb-starts/1`
(`{format, boot?, starts, unclean}`), owner component `nmbd`, mode 0640, at most 1 KiB, `absent_normal` true, no
reader but the daemon; and `RUN/nmbd/run.json` as F-04c 3.7.4 with `boot` optional, mode 0640, at most 1 KiB.

### What ran where

| What | Where | Result |
| :--- | :--- | :--- |
| unit tests of `cmd/nmbd` (both tags), `internal/routerd`, `internal/sandbox`, `tools/router/...` | PC amd64, also with `-race` | pass |
| the same packages built for linux/mips soft-float | `qemu-mips-static`, user mode | pass |
| `nmbd --daemon`, the shipped mips binary | `qemu-mips-static` with the 22.03.7 rootfs (`router:init`) | **refuses**, exit code 1, the exact line: this is the positive test |
| the daemon body on mips | `daemonprobe` under `qemu-mips-static -strace` (`router:seccomp-trace`); the filter is **not** installed there (`sandbox_state` says `unsupported`) | starts, logs, stops cleanly, twice |
| the init script's `start_service` | busybox ash of the 22.03.7 rootfs under `qemu-mips-static`, with recording stubs for `mkdir`, `chown`, `chmod` and procd | record equals `qemu-user.init.want`; fixtures refused |
| `FuzzLogLine` | PC, 40 s by hand (about 100,000 inputs) | no finding after the event code check was added |

**Never run:** the daemon with the filter installed (no mips kernel has seen this filter; the amd64 kernel test of
RT-1043a3-2 covers the mechanism, not this list); procd, ujail, the real `/tmp/nmb`, uid 372; any guest step of
brief section 9 (b3); anything on the device. Whether `fchown` to the own ids, `flock` on a folder descriptor and
`getrandom` behave under the filter on the 5.10 mips kernel is U-B2 of the brief and stays open until the guest.

### Planted faults, each seen caught once

| Requirement | Fault | Caught by |
| :--- | :--- | :--- |
| B-R01 | option removed from the command reference | `TestHelpMatchesReference` |
| B-R02 | body run before `Require`; `Unsupported` let through; another refusal text | `TestDaemonModeRequiresTheFilter`, `TestStartDaemonRefusesWithoutFilter`, `TestDaemonModeIsRequireThenBody` |
| B-R03 | an environment switch in `daemonMode`; a second call of `routerd.Run`; `daemonprobe` put below `tools/router/files` | `TestDaemonModeIsRequireThenBody`, `TestRouterdRunOnlyBehindRequire`, `router:probes` |
| B-R04 | `--daemon` answered with exit code 0 in the full build | `TestFullProfileRefusesDaemon` |
| B-R05 | a 10 s timer in the stop path; `Notify` without SIGPIPE; a line for SIGPIPE | `TestCleanStopWithinBound` (hung), `TestSignalsTakesSIGPIPE`, `TestIgnoredSignals` |
| B-R06 | `Fprintf` to stdout; scrubber skipped; values not scrubbed; local time; no line bound; repeats not counted | `TestOnlyTheSinkWritesStdout`, `TestPlantedSecretNeverWritten`, `TestLineTimeIsUTC`, `TestLineBound`, `TestRepeatsCounted` |
| B-R07 | a bare `go` statement; `recover` removed; another exit code | `TestNoBareGoStatement`, `TestPanicIsOneScrubbedLineAndExit70`, `TestExitCodes` |
| B-R08 | 16 bytes kept per tick; GC percent changed by the daemon | `TestHeapFlatAndLimitsUntouched` |
| B-R09 | mode check dropped; fallback to a temporary folder; lock not taken | `TestRunFolderRefusals`, `TestSecondInstanceRefused` |
| B-R10 | a file name that changes per start; sweep removed | `TestEveryNameIsBelowTheRunFolder`, `TestOnlyTheTwoMarkers`, `TestThousandStartsDoNotGrow` |
| B-R11 | `first_start` claimed; `clean` across boots; a marker of another format accepted | `TestMarkerTable`, `TestStartsAcrossRuns`, `TestUnknownBootIsAbsent` |
| B-R12 | panic on a failed write; five tries without a timer | `TestWriteFailuresDegradeWithoutALoop` |
| B-R13 | uptime from the wall clock; `clock` key dropped when the state is unknown | `TestWallClockStepChangesNoSpan`, `TestClockUnsyncedKey` |
| B-R14 | a socket call in the daemon body; `socket` added to the allow list | `TestNoNetworkAndNoProcess`, `TestMipsFilter` (mips) |
| B-R15 | `flock` deleted from the allow list; `fchmodat` put into the generated file by hand; a name added without review | `TestMipsStatefileCallsAllowed` (mips), `seccompgen check` (drift), `TestMipsFilter` |
| B-R16 | the old budget; a package missing from the router-only list | `router:size`, `router:deps` |
| B-R17 | fake `nmbd` that starts, exits 0, prints another line, an extra line, another code, a usage error; the runner comparing the exit code only | seven `user-init-daemon-*` cases of `qemu-selftest.sh` |
| B-R18 | `mkdir -p`; `chown -R`; the daemon's folder made without the checks; the root owned by nmb; `sleep`; a loop | six `user-init-*` cases of `qemu-selftest.sh` |

### Not done in b1, and why

- **B-R15, argument rules** (`unshare` only with `CLONE_FS`, `socket` only `AF_UNIX`), the interpreter table for
  both byte orders and the amd64 kernel test with a denied `unshare(CLONE_NEWUSER)`: b1 allows neither call at all
  (both are refused whole), so there is nothing to restrict yet; the rules come with b2, which needs the calls.
- **B-R16, `router:image-size` with the new size**: the step is not on this branch (above).
- **B-R07 as a child-process test**: the panic test runs in-process (`Run` returns 70; `cmd/nmbd` hands that to
  `os.Exit`). A panic on another goroutine cannot happen in b1, because there is none.
- **B-R08 "limits shown"**: the status members are b2's; b1 proves only that the daemon does not change them.
- **B-R12 "socket retried every 60 s"**: b2 (there is no socket).
- **B-R06 `system:log`, B-R05 `system:stop`, B-R10 `system:respawn`**: guest steps, b3.
- No test names the real run root: a test file may not hold a path below the machine's temporary folder
  (hermeticcheck, rule abspath), and `tools/hermeticcheck/allowed.go` was not touched. The constant
  `routerRunRoot` is therefore checked only through the init script's record (`qemu-user.init.want`, which is no Go
  test file) and by reading; `TestRouterFolderRules` checks owner, modes and name.
- `CHANGELOG.md`, `WORK_STATUS.md`, brief RT-1043 row b (B-R44, b3) and the file register were not touched
  (orchestrator's).
