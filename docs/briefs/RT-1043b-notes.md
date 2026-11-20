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
| The stdout sink of the log line (F-04c 3.6.1): the lines, and the bounded queue with its one writer goroutine (fix round) | `internal/routerd/logline.go`, `sink.go` |
| The check that no test helper is in a package, by name and content (fix round) | `tools/router/probes.sh` |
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
   the restart reason is always `unknown`, and **`starts` and `unclean` are left out** of the `component_start` line
   and of `starts.json` (which then holds its format only). The first version wrote `"starts":1,"unclean":0` on
   every start, which is wrong in a crash loop (verify finding 3). Counting across starts without a boot id was
   considered and **not done**: "the run folder is RAM, so a marker that is there was written in this boot" holds
   for `/tmp` on this router, but the daemon cannot see that its folder is RAM without a call it does not have
   (`statfs`), the brief says an unknown boot stays unknown (3.4, B-R20), and b2 brings the boot id anyway. The
   logic for a known boot is tested with the fake clock (`TestMarkerTable`, `TestStartsAcrossRuns`,
   `TestThreeKilledStarts`). An unknown boot is never "the same boot".
3. **`clock: "unsynced"` on every line** of the shipped b1 binary: the `adjtimex` reader is b2's; the state "cannot
   be read" gives the key (brief 3.7).
4. **No stack in the `panic` line**: it does not fit the 512-byte line bound of the router (brief 3.2, U-B4). The
   line carries the scrubbed panic value, cut to 160 bytes.
5. **`starts` does not count a start whose `starts.json` could not be written** (nothing else remembers it).
   `write_failures` is in the `component_stop` line when a marker write failed. "Degraded" as a status is b2's.
6. **Stop**: the stop path writes the clean run marker first and then waits for one thing only, the stop line,
   for 500 ms at most on the monotonic clock (`flushBound`); after that the process exits whatever stdout does. The
   2 s bound of the brief is tested in real time on the PC and under qemu-mips with a real pipe nobody reads
   (fix round below); it is not timed on a device.
7. **The tick does nothing yet** besides counting: the status touch is b2's.
8. `--daemon` with any other option or argument is a usage error (exit code 2); `--daemon=true` is the same as
   `--daemon` (Go's flag syntax).
9. An existing `/tmp/nmb` owned by `nmb` (made by the init script of an earlier package version in the same boot)
   is now refused ("not owned by root") until the next boot. No such system exists; the folder is RAM.

### Stand-ins (brief 13, B-4), to be replaced by their owners, not extended

| Stand-in | Owner | Where |
| :--- | :--- | :--- |
| stdout sink of the log line (no ring, no file, no run-time level, no `src`, no `stack`) | C-03b | `internal/routerd/logline.go` |
| the panic wrapper is `Run`'s own `recover` and `spawn` for the one goroutine of the package, the writer of the lines (`TestNoBareGoStatement` holds that there is no other) | C-03 | `internal/routerd/routerd.go`, `sink.go` |

For the orchestrator's register (brief 13, B-3): `RUN/nmbd/starts.json`, format `nmb-starts/1`
(`{format, boot, starts, unclean, pid, started_ts}`, or `{format}` alone while the boot id is unknown; `pid` and
`started_ts` name the start that counted last, fix round below), owner component `nmbd`, mode 0640, at most 1 KiB,
`absent_normal` true, no reader but the daemon; and `RUN/nmbd/run.json` as F-04c 3.7.4 with `boot` optional, mode 0640, at most 1 KiB.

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

### Fix round after the first verify (2026-11-20)

An independent verifier found three major and ten minor points (no blocker). What changed, by finding:

| Finding | Was | Now | Where |
| :--- | :--- | :--- | :--- |
| 1 (B-R05) SIGTERM did not stop the daemon while stdout was stalled, and could be lost | the loop wrote each line itself with a blocking `write`; one channel of 8 for every signal | **Two signal channels**: SIGTERM, SIGINT and SIGQUIT on their own (room 1; nothing else is ever sent to it, so no flood can fill it), SIGHUP and SIGPIPE on the other (room 8, drops lose nothing). **The loop never writes**: lines go to a bounded queue (32 lines, 16 KiB at most) and one writer goroutine does the blocking `write`; a line the queue cannot take is dropped and counted, and one `log_dropped` line (or the stop line, `log_dropped`) names the count when lines flow again. **Stop**: clean run marker first, then the stop line is waited for 500 ms at most, then exit | `signals.go`, `sink.go`, `logline.go`, `routerd.go` |
| 2 (B-R02/R03) nothing tested how `main` hands the sandbox state on | `main` did it inline | `main` is `os.Exit(entry(machine(), ...))`; `entry` takes the install function, the setters, the daemon function and the streams, and is three statements | `cmd/nmbd/main.go`, `entry_test.go` |
| 3 (B-R11) `"starts":1,"unclean":0` on every start of the shipped binary | counted from 1 without a boot id | absent while the boot is unknown (decision 2) | `markers.go`, `routerd.go` |
| 5, 6 | the tests used the constants under test | 512, 0640 and 1024 as numbers in the tests | `bed_test.go`, `routerd_test.go` |
| 7 | `socketcall`, `ipc` not in the never-allowed test | `socketcall` (4102), `ipc` (4117), `io_uring_setup/enter/register` (4425 to 4427) added; `syscall` (4000) was there; all pinned by number | `internal/sandbox/consts_linux_mips_test.go` |
| 8 | SIGQUIT ended the process with the runtime's goroutine dump | SIGQUIT stops like SIGTERM: stop line, clean marker, exit code 0 | `signals.go` |
| 9 | `recover` was set up after the folder was open; the panic text was cut, then scrubbed; a panic inside the logger panicked again | `recover` is the first statement of `Run`; the text is scrubbed whole, then cut; a panic before there is a logger, inside the logger, or in the writer goroutine gives the fixed stderr line `nmbd: panic` (no part of the value) and exit code 70 | `routerd.go`, `logline.go`, `sink.go` |
| 10 | lines with ever new values passed the repeat counting without limit | at most 30 lines per minute in all; the rest counted and reported in one line | `logline.go` |
| 11 | the init shim ran under `set -e` and with the PC's `ls` and `awk` | no `set -e` (as `rc.common`); `PATH` of the shim is a folder of launchers for the applets of the rootfs's own busybox; new fixtures `rootlink` (only a symlink check refuses it) and the link that appears after `mkdir` | `qemu-init-shim.sh`, `qemu-user.sh`, `qemu-selftest.sh` |
| 12 | `router:probes` matched file names | also by content: a text each helper's program holds, looked for in every file below `tools/router/files` and of the unpacked `.ipk`; shown first on the built helpers under the name `nmbd` | `tools/router/build.sh`, `daemonprobe/main.go` (`marker`) |
| 14 | a start killed between its two marker writes was not counted; a clean marker could stand for a later run; DEL was written raw | `starts.json` is written **before** `run.json` and names the start that counted last (`pid`, `started_ts`); a run marker that is not that start's proves nothing (reason `unknown`, one more unclean run); a start that cannot write `run.json` removes the old one; DEL and C1 (U+007F to U+009F) are escaped | `markers.go`, `routerd.go`, `logline.go` |

**System calls: none added.** The queue and its writer need nothing the blocking `write` did not need: no `fcntl`,
no `poll`/`ppoll`, no `O_NONBLOCK` (the descriptor is shared with whoever started the daemon and stays as it was
given), no new `epoll` use. The writer goroutine blocked in `write` holds one more OS thread while stdout is
stalled (`clone` with the thread flags, already in the runtime group). `allow_linux_mips.txt` is unchanged, and
`router:seccomp-trace` and `router:seccomp-drift` (`check`, `runtime`, `justify`, `linked`) pass on the new traces of
`daemonprobe` and the scan of the new `nmbd`.

**Size after the round** (same build as above): 3,866,815 B stripped (before: 3,801,279; +65,536), 970,960 B `xz -9e`
(before: about 967,100). The budget is unchanged (3,997,696 / 1,048,576); 130,881 B are left below it, which b2
will use up (it links `internal/ipc` and `internal/status`).

**Seen on the way, with the rootfs's own busybox as the init step's only tools:** busybox `ls -ld` prints the
number of an owner who is not in the rootfs's passwd (the PC's `ls` printed the runner's name). The fixtures now
take the owner's name from that `ls`. On the router `root` and `nmb` are in passwd, so the script's comparison by
name holds there; an owner outside passwd is refused (a number is not `root`). Every refusal fixture now also
has to give its own message: with the wrong owner name, all the sub-level fixtures had been "refused" by the
root's owner check.

**What ran where in this round:** unit tests of `cmd/nmbd` (both tags), `internal/routerd`, `internal/sandbox`,
`tools/router/...` on the PC (amd64, plain and `-race`) and built for linux/mips soft-float under
`qemu-mips-static`; there the stall, flood and kill tests run with real signals and a real pipe (the kill tests
start the mips test binary again through the PC's binfmt entry for qemu-mips). `qemu-selftest.sh` (107 cases, fakes
only). `router:init` with the 22.03.7 rootfs: busybox ash and its applets under `qemu-mips-static`. **Never run:**
as before: the daemon under its filter, procd, ujail, a mips kernel, the device. In particular the stop with a
stalled stdout was never seen under procd (whose pipe it is) or in the guest: `system:stop` of b3 should stop
`logd` or fill the pipe once.

**Not this package's, seen in the gate of this round:** the 30 s fuzz run of `internal/redact.FuzzScrub` (package
C-04a, unchanged here) found an input for which the scrubber is "not idempotent" (`stream_test.go:191`): a run of
zeros, a space, a MAC-shaped text and a token-shaped text. The input file the fuzzer wrote was taken out of the
tree (it is not this package's to commit, and it trips the privacy scan) and handed to the orchestrator with the
log. For this package it means: a text scrubbed twice (the panic text is) can differ from the text scrubbed once;
both are masked.

**Limits of this round, each a decision:**

- *One P and the writer.* With `GOMAXPROCS=1` the writer runs when the loop waits. A line is lost for that reason
  only if more than 32 lines are made before the loop waits once; the cap of 30 lines a minute makes that
  impossible on the real clock. (A test that passes a minute of the fake clock in microseconds has to wait for
  the writer; `TestHeapFlatAndLimitsUntouched` waits for each line. Its first form only yielded and lost lines in
  the gate's shuffled run under load.)
- *Stop with stdout stalled:* the stop line and the lines still queued are lost after 500 ms; the clean run marker is
  written. With stdout working, every line is written before the exit.
- *Mixed write failure:* a start whose `starts.json` write fails and whose `run.json` write succeeds is not counted,
  and the start after it counts one unclean run and says `unknown` even if that run stopped cleanly. It errs
  towards `unknown`, never towards `clean`. A start where both writes and the removal fail (a folder that takes
  no change) leaves the old markers as they were; nothing can be recorded there.
- *Identity of a start* is `pid` and `started_ts` (wall clock, ms): equal only for the same pid in the same
  millisecond.
- *Runtime fatal errors* (out of memory, deadlock, a fatal signal such as SIGSEGV sent from outside): the Go runtime
  prints its fixed text and the goroutine stacks (function names, file names without the build path, argument
  words as numbers) to descriptor 2, past the scrubber, and exits with code 2. No log text and no string content
  is printed that way. A panic value would be printed by the runtime only from a goroutine without `recover`:
  this package starts its one goroutine through `spawn` (source test), and `Run` recovers from its first statement.
  The brief accepts this limit (section 7, section 11); SIGQUIT no longer triggers it.
- *The `-L` fixture at the daemon's level* (`/tmp/nmb/nmbd` as a link owned by nmb) cannot be made without
  root on the PC: `rootlink` tests the same function (`folder_ready`) at the root level, where the runner's user
  stands for root.
- *The init step's launchers* are two-line `sh` files run by the PC's `/bin/sh`, because the PC's kernel cannot
  start a mips program by itself; every tool the init script itself calls is the rootfs's busybox under QEMU.

**Finding 13 (recorded, not changed): what the eight statefile calls give a compromised nmbd.** With `openat`
(runtime group) and the eight calls, code running as uid 372 inside the filter can, beyond what the daemon does:
list any folder it may read (`getdents64`); create, rename and remove entries in any folder uid 372 may write
(`renameat`, `unlinkat`): its own run folder, and `/tmp`, where the sticky bit limits it to its own entries, each
file up to `RLIMIT_FSIZE` (1 MiB) and 64 descriptors at a time, so RAM can be used up file by file (brief
section 7 names this); set any mode bits, set-uid included, on files it owns (`fchmod`; `no_new_privs` and the
refused `execve` mean it gains nothing itself, but a set-uid-nmb file in `/tmp` could be run by another local
user, who would then be nmb, outside the filter); change the group of its own files to a group it is in
(`fchown`; it is in `nmb` only); hold a `flock` on any file it can open for reading, which blocks every other
program that locks the same file (for example a lock file of `opkg` or `uci` if it is readable: a local denial
of service against the owner's tools); read kernel random bytes (`getrandom`). It still cannot run a program,
open a socket, change into a namespace, or change files of another user. Narrowing these by argument (for example
`flock` only on the run folder's descriptor) is not possible in a seccomp filter (it sees numbers, not which
file a descriptor is); the limit is the jail's user and the file modes. For the security review of b2.

**Planted faults of this round, each seen caught once** (PC amd64 unless named):

| Finding | Fault | Caught by |
| :--- | :--- | :--- |
| 1 | one channel for all five signals | `TestSignalFloodCannotDropTheStop`, `TestSignalsTakesItsSignals` |
| 1 | the line written by the loop itself (a blocking write) | `TestStopWithStalledStdout`, `TestStopAfterSignalFloodWhileStalled` (the daemon did not stop within the tests' own 60 s), `TestLoopNeverWaitsForStdout`; under qemu-mips `TestStopWithStalledStdout` |
| 1 | the last line waited for without a deadline | `TestCloseWaitsForTheBoundOnly`, `TestStopWithStalledStdout`, `TestStopAfterSignalFloodWhileStalled` |
| 1, 4 | `time.Sleep(3 * time.Second)` in `stop()` | by the measured time, not by a hang limit: `TestStopWithinBoundInRealTime`, `TestStopWithStalledStdout`, `TestStopAfterSignalFloodWhileStalled`; the first two also under qemu-mips |
| 1 | a full queue makes `emit` wait (blocking send, room not asked) | `TestStalledStdoutDropsAndCounts` (its own 30 s) |
| 1 | a queue of 4096 lines; a flush bound of 5 s | `TestStalledStdoutDropsAndCounts`; `TestCloseWaitsForTheBoundOnly`, `TestStopWithStalledStdout` |
| 2 | the daemon given a constant state (`max(state, sandbox.Installed)`) | `TestEntryHandsTheInstalledStateToTheDaemon`, `TestEntryRefusesTheDaemonWithoutTheFilter`, `TestMainAndEntryAreExactlyTheHandOff`, `TestNoSandboxStateIsNamed` |
| 2 | `if os.Getenv("NMB_NO_SANDBOX") != "" { state = sandbox.Installed }` after the install | `TestEntryHandsTheInstalledStateToTheDaemon`, `TestEveryUseOfTheProcessIsListed`, `TestMainAndEntryAreExactlyTheHandOff`, `TestNoSandboxStateIsNamed` |
| 2 | `os.Stat` of the run file before the daemon closure | `TestEveryUseOfTheProcessIsListed`, `TestMainAndEntryAreExactlyTheHandOff` (source tests only: an in-process test cannot see a `stat`) |
| 2 | the refusal line on stdout: both streams of the daemon set to stdout; `os.Stdout` twice in `main`; `Fprintf(os.Stdout, ...)` in `daemonMode` | `TestEntryHandsTheInstalledStateToTheDaemon`, `TestEntryRefusesTheDaemonWithoutTheFilter`; `TestMainAndEntryAreExactlyTheHandOff`; `TestDaemonModeRequiresTheFilter`, `TestStartDaemonRefusesWithoutFilter` |
| 2 | `machine()` with an install function that answers `Installed` | `TestMachineIsTheRealSystem`, `TestNoSandboxStateIsNamed` |
| 3 | counting from 1 without a boot id | `TestUnknownBootIsAbsent`, `TestThreeKilledStarts/no_boot_id` |
| 5 | line bound 1024; line bound 400 | `TestLineBound` |
| 6 | marker mode 0600 | `TestOnlyTheTwoMarkers` |
| 7 | `socketcall`, `ipc`, `io_uring_enter` put into the generated allow list | `TestMipsMultiplexersRefused`, `TestMipsFilter` (qemu-mips) |
| 8 | SIGQUIT not notified | `TestSignalsTakesItsSignals` (the test binary ends with the runtime's dump) |
| 9 | `recover` set up after the folder is open; the second `recover` of `lastWords` removed | `TestPanicWithoutAUsableLogger` (the test binary ends in the panic) |
| 9 | the panic text cut before it is scrubbed | `TestPanicTextScrubbedBeforeTheCut` |
| 9 | `spawn` without `recover`; an undelivered panic line with nothing on stderr | `TestNoBareGoStatement`; `TestPanicWhileStdoutTakesNothing` |
| 10 | no line-rate cap | `TestLineRateCap` |
| 11 | init script: `rundir_ready`, `ids_ok` or the root's `folder_ready` without `|| return 1`; the first symlink check removed; the check after `mkdir` removed | self-test cases `user-init-rundir-refusal-ignored-fails`, `user-init-ids-refusal-ignored-fails`, `user-init-root-refusal-ignored-fails`, `user-init-first-symlink-check-removed-fails`, `user-init-recheck-removed-fails` |
| 11 | the shim: `set -e` kept for the init script; `PATH` not set to the launchers; a rootfs without the `awk` applet | `user-init-rundir-refusal-ignored-fails`, `user-init-ids-refusal-ignored-fails` (and `user-init-sleep-fails`); `user-init-applets-were-called`; `user-init-no-awk-applet-fails` (run on copies of `tools/router` with the fault in the shim) |
| 12 | `daemonprobe` copied below `tools/router/files` as `etc/init.d/nmb-helper`; `jailprobe` put into a copy of the `.ipk` as `usr/sbin/nmb-status` (the name check finds neither) | `tools/router/probes.sh`: "a file below tools/router/files is a test helper", "a file of the .ipk is a test helper" |
| 14 | the identity of the counted start not compared | `TestMarkerTable`, `TestStartKilledBetweenTheMarkerWrites` |
| 14 | `run.json` written before `starts.json`; the old `run.json` kept after a failed write | `TestStartKilledBetweenTheMarkerWrites`, `TestCleanMarkerDoesNotSurviveAFailedRunWrite`, `TestWriteFailuresDegradeWithoutALoop`; `TestCleanMarkerDoesNotSurviveAFailedRunWrite` |
| 14 | DEL and C1 not escaped | `TestDeleteAndC1Escaped`, `TestLineBound` |

### Not done in b1, and why

- **B-R15, argument rules** (`unshare` only with `CLONE_FS`, `socket` only `AF_UNIX`), the interpreter table for
  both byte orders and the amd64 kernel test with a denied `unshare(CLONE_NEWUSER)`: b1 allows neither call at all
  (both are refused whole), so there is nothing to restrict yet; the rules come with b2, which needs the calls.
- **B-R16, `router:image-size` with the new size**: the step is not on this branch (above).
- **B-R07 as a child-process test**: the panic test runs in-process (`Run` returns 70; `cmd/nmbd` hands that to
  `os.Exit`). The one other goroutine, the writer of the lines, recovers through `spawn`; its panic is the fixed
  stderr line and exit code 70 (`TestPanicWithoutAUsableLogger`).
- **B-R08 "limits shown"**: the status members are b2's; b1 proves only that the daemon does not change them.
- **B-R12 "socket retried every 60 s"**: b2 (there is no socket).
- **B-R06 `system:log`, B-R05 `system:stop`, B-R10 `system:respawn`**: guest steps, b3.
- No test names the real run root: a test file may not hold a path below the machine's temporary folder
  (hermeticcheck, rule abspath), and `tools/hermeticcheck/allowed.go` was not touched. The constant
  `routerRunRoot` is therefore checked only through the init script's record (`qemu-user.init.want`, which is no Go
  test file) and by reading; `TestRouterFolderRules` checks owner, modes and name.
- `CHANGELOG.md`, `WORK_STATUS.md`, brief RT-1043 row b (B-R44, b3) and the file register were not touched
  (orchestrator's).
