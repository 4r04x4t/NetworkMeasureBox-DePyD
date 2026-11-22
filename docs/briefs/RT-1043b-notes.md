# Notes RT-1043b: the router daemon (TL-WR1043ND v1)

Implementer notes of the sub-packages of brief `docs/briefs/RT-1043b.md` (section 15). **Nothing here has run on a
router, and the seccomp filter has never run on a mips kernel.** Everything below ran on the PC: amd64 natively and
linux/mips big-endian soft-float under `qemu-mips-static` (user mode), with the OpenWrt 22.03.7 rootfs where a step
needs it. The malta guest proof is sub-package b3; the device is RT-1043f.

**Later round RT-1043b2a** (`docs/briefs/RT-1043b2a-notes.md`): the `nmbd` of b1 and b2 did not start on the device
(a 33 MB writable segment from `crypto/rand`). Where this file names `crypto/rand`, `internal/syscall/unix.GetRandom`
or the random device as statefile's source, the source is now `internal/statefile/kernrand` (getrandom(2) itself, no
fallback); the sizes of b2 are replaced by that file's section 4.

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

### Second fix round, after the second independent check (2026-11-20)

The second check found one major and six minor points (no blocker). The major one: three planted ways around
`sandbox.Require` (a hidden flag, an environment switch, a new package behind an `init()`) passed every test of
`cmd/nmbd`, because the tests pinned a few function bodies and tried one argument list. The orchestrator's
direction was to stop listing bypasses in tests and to make one impossible to write outside one small package.
That is what was built; the tests that remain hold the shape and show the behaviour of the real program.

#### Finding 1 (B-R02, B-R03): the daemon body takes a proof only `internal/sandbox` can make

| | Before | Now |
| :--- | :--- | :--- |
| `sandbox.Install` | returned a `State` (an exported `int`) | returns an `Outcome`: a struct with one unexported field and no constructor. Another package can write down only its zero value, which says `disabled` |
| `sandbox.Require` | took a `State`, returned an error; any caller could write `Require(sandbox.Installed)` | takes the `Outcome`, returns `(Proof, error)`. `Proof` is again a struct with one unexported field; only `Require` builds one with a state, and only for an `Outcome` that says `installed` |
| `routerd.Run` | `Run(Deps)`: anyone who could name it could run the daemon | `Run(sandbox.Proof, Deps)`. Its first statement is `p.Check()`; anything but a proof of an installed filter is the refusal line and exit code 1, before a dependency is looked at. The body is the unexported `runBody` |
| `cmd/nmbd` (router) | `daemonMode(state, stderr, body)` with the body as a closure | `startDaemon` is three statements: `Require`, the refusal, `routerd.Run(proof, ...)`. `daemonMode` is gone |
| `daemonprobe` | called `routerd.Run` without `Require` | calls `routerd.RunUnfiltered`, which exists only in a build with the tag `nmbprobe` (`internal/routerd/probe.go`); built without the tag the helper has no daemon body and says so (exit code 3) |

**The holes that were looked at, each with what closes it:**

- *The zero value* (`sandbox.Proof{}`, `var p sandbox.Proof`, `*new(sandbox.Proof)`, the proof returned next to
  `Require`'s error): refused by `Check` (`TestRunRefusesTheZeroProof`, `TestProofCheck`).
- *A nil pointer:* `Run` takes the proof by value; there is no pointer to be nil.
- *A value of a look-alike type converted to `Proof`:* does not compile (a struct with an unexported field of
  another package is never convertible). A struct literal with the field does not compile either.
- *A copy of a genuine proof:* is as good as the original, by design. The filter belongs to the process and
  cannot be taken off again, so within one process a copy says nothing untrue; a proof cannot travel to
  another process (it is not serialised anywhere, and the type has no encoding).
- *`reflect`, `unsafe`, cgo, `go:linkname`:* `unsafe` could overwrite the field and `go:linkname` could name
  `runBody`. No product file of `cmd/nmbd` or `internal/routerd` may import `reflect` or `unsafe` or carry the
  directive (`TestProductFilesAreTheReviewedOnes`, `TestNoBackDoorImports`), and `router:deps` now holds a reviewed
  list of the module's packages in the router build that import either (`sandbox`: `unsafe`, for the kernel's
  pointer; `statefile` and `statefile/strictjson`: `reflect`) and refuses `go:linkname` in all of their files
  (`tools/router/deps.sh`). Planted: `unsafe` in `cmd/nmbd` forging the proof. The tests fail, `router:deps`
  fails, **and the forged binary still refused**: see the kernel check below.
- *A constructor for tests leaking into the product:* there is none. The tests of `internal/sandbox` build the
  values with the unexported field (same package); the tests of `internal/routerd` call `runBody` directly (same
  package); the tests of `cmd/nmbd` cannot build either value and do not need to. **Consequence, stated
  plainly:** no test of `cmd/nmbd` can show `startDaemon` *entering* the daemon with a valid proof. That
  one line (`return routerd.Run(proof, ...)`) is held by its text and proven only by the guest step
  `system:daemon-start` of b3. If it were wrong the daemon would refuse to start (it fails closed).
- *A file chosen by a build tag:* `probe.go` is the one such file; a test holds that it and no other file of
  `internal/routerd` has a constraint and that the constraint is `nmbprobe`; `router:build` checks that the built
  `nmbd` records `-tags=router` as the whole line; `router:probes` checks that the built `nmbd` does not hold the
  name `nmb/internal/routerd.RunUnfiltered` (Go keeps function names in a stripped binary; the built
  `daemonprobe` is shown to hold it first).

**The kernel is asked once.** `Proof.Check` also issues `execve(NULL, NULL, NULL)`. `execve` is in the
never-allowed list, so with the filter on the kernel answers `EPERM` before it looks at the path; without any
filter it answers `EFAULT` and starts nothing (seen natively on amd64 and under `qemu-mips-static`,
`TestSelfCheckWithoutAFilter`). Any answer but `EPERM` is `nmbd: sandbox installed: seccomp filter not
enforced; refusing to start`, exit code 1. No system call was added to the allow list for this (the call is one
the filter must refuse); `allow_linux_mips.txt` and the generated file are unchanged. The call is a new *linked*
call the filter refuses, so `seccompgen linked` asked for it to be reviewed: **two lines were added to
`internal/sandbox/linked_refused_linux_mips.txt`** (the function with and without inlining), with the reason.
What the check is and is not:

- It is a cross-check of `Install`'s own answer on the calling thread, and it stopped two plants that got past
  the types: `Require` giving a proof for `unsupported`, and a proof forged with `unsafe`. Both binaries refused
  with "not enforced" on the PC.
- It is **not** the proof that every thread is filtered or that the list is the right one. On a real kernel it
  ran only on amd64 with a test filter (`TestRealKernel`: refused before the install, passed after). The
  router's own program answers it with `EPERM` in the interpreter (`TestMipsSelfCheckCallRefused`). **It has
  never run on a mips kernel.**
- It depends on the default action being an errno. If brief RT-1043a3 5.4 switches the default to a kill, this
  call would end the daemon at every start: `TestSelfCheckExpectsTheDefaultAction` fails then and says that
  `Check` must change in the same commit (give `execve` its own errno rule, or drop the question).

**Wording for b3, step `system:daemon-start`** (to be added to the step as written in brief section 9): *"The
daemon has started, so `Proof.Check` got `EPERM` for its `execve` from the mips kernel. `Seccomp: 2` and
`NoNewPrivs: 1` in `/proc/<pid>/status` and in every `/proc/<pid>/task/*/status`. Control with a start in
which the filter cannot be installed (how the guest or its fake arranges that is b3's choice): the service's
log has the line `sandbox unsupported: seccomp filter not installed; refusing to start`, no `component_start`
line, and no file below `/tmp/nmb/nmbd`."* That step is where "the filter is truly on" is proven; nothing on the PC proves it.

**Tests of the behaviour, on the real program.** `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter` runs
`entry(machine(), ...)` (which is `main` without `os.Exit`: the real `sandbox.Install`, the real environment,
the real `startDaemon`) in a child process, once per row: every documented option, unknown options alone and
beside `--daemon` (`--lab`, `--no-sandbox`, `--sandbox=off`, `--debug`, `--unsafe`, `--status`, `--json`, `-x`, an
argument), and `--daemon` in six environments (switch-like names set to the values such switches take, valid
and invalid values of the three variables the profile reads). On the PC and under `qemu-mips-static` the
filter is `unsupported`, so no row may start the daemon: the exact refusal line and exit code 1, or the usage
and exit code 2; no log line; no other refusal code; and the run folder (`/tmp/nmb`, its folder and the two
markers) is the same before and after (absent, on the PC). `TestEveryFlagIsListed` and
`TestEveryEnvironmentNameIsListed` hold the reviewed lists (four flags; three names, read only through the
`getenv` handed to `applyProfile`); `TestTheBodyReadsNoEnvironment` holds that `internal/routerd` reads no
variable and no argument, and `TestOnlyRequireMakesAProof` the same for `internal/sandbox`.
`TestProductFilesAreTheReviewedOnes` holds the three product files of `cmd/nmbd` with their build constraints and
import lists and refuses a `func init`, a package-level variable, `go:linkname` and `go:embed`.

**What tests still cannot catch, and what stands in for them:**

| Not caught by a test of this package | What stands there instead |
| :--- | :--- |
| a change inside `internal/sandbox` (it is the one place that can make a proof) | its own tests: `TestRequire` (planted: a proof for `unsupported`), `TestProofCheck` (planted: `Check` without the state, without the kernel), `TestOnlyRequireMakesAProof`; and `Run`'s question to the kernel |
| a change of `runBody`'s callers inside `internal/routerd` | `TestTheBodyIsReachedThroughRunOnly` (planted: an exported function that calls it; the constraint of `probe.go` removed), `TestRunChecksTheProofFirst` |
| the product built with the tag `nmbprobe` (a change of the build command) | `router:build` (the recorded tags, whole line), `router:probes` (the function's name in the binary). A build made by hand outside `tools/router/build.sh` is checked by nothing |
| `unsafe` or `go:linkname` in one of the other packages the router build links (`statefile`, `clock`, `redact`, ...) | `router:deps` (reviewed list, both ways). The Go standard library and the toolchain are trusted |
| a new file in `cmd/nmbd` chosen by a build tag | caught: every product file and its constraint is listed |
| `startDaemon` entering the daemon with a valid proof | not testable on the PC (above); b3 |
| the filter itself being on, on every thread, on the device's kernel | b3 (`system:daemon-start`), RT-1043f |

**Seen on the way, not this package's:** the Go runtime itself ends a program whose `GOMEMLIMIT` is malformed,
before `main` runs (`fatal error: malformed GOMEMLIMIT`, exit code 2, with a stack on stderr). `applyProfile`'s
warning for an invalid `GOMEMLIMIT` (RT-1043a2) is therefore never reached with a value the runtime refuses.
Under ujail only named variables reach the program, so the init script decides; it sets none. Reported to the
orchestrator; no code was changed for it.

#### Findings 2 to 6

| Finding | Was | Now | Where |
| :--- | :--- | :--- | :--- |
| 2 writes to stderr had no deadline | `stderr.Write` in the calling goroutine: with stderr stalled `Run` never returned | every line to stderr goes through `say`: a goroutine (through `spawn`) does the write, the caller waits for it on the monotonic clock for `stderrBound` (500 ms) at most and then goes on to its exit. Used by the refused-start lines (`RefuseStart`, also for `cmd/nmbd`'s line), `refuse`, the fixed panic line, and the loop's "writer gone" case. A missing clock or one whose timer panics is replaced by the machine's clock, so a broken dependency cannot take the bound away. Worst end: 500 ms for the last log line plus 500 ms for the stderr line. No new system call | `internal/routerd/lastline.go`, `routerd.go`, `cmd/nmbd/profile_router.go` |
| 3 the panic text was scrubbed whole | `fmt.Sprint(v)`, then the scrubber over all of it (16.9 MB for 1 MiB) | the text is taken without a copy (a string as it is, an error or `Stringer` by its method, numbers printed, of anything else only the type name), at most its first 4,096 bytes are scrubbed, and of a text that had to be cut **everything after the last line feed of the scrubbed result is thrown away** (below). The line names the length (`values.text_bytes`) when the text was cut | `internal/routerd/panictext.go`, `logline.go` |
| 5 the drop count overstated, repeat counts were lost | `emit` asked for room before it looked for a repeat | a repeat is folded first and needs no room; a line that finds no room is dropped and **not** noted as written, so later lines are not folded onto a line nobody saw and the kind's count is kept for its next written line; the report of dropped lines and the line after it are written together or not at all (two places) | `logline.go` |
| 4 the 30-a-minute cap was a fixed window | counter reset every 60 s: 59 lines within 0.6 s across the edge | a ring of the times of the last 30 lines; a line is written only when the oldest of them is **more than** 60 s ago, so no closed span of 60 s holds more than 30. No timer, no goroutine: the clock value of the `emit` is all it reads | `logline.go` |
| 6 `router:probes` matched text only | a name match and a marker match | **the guard is now a list**: `tools/router/package-files.txt` names every entry of the package with type and mode; `tools/router/files` and the `.ipk`'s data archive must hold exactly these (a link, a pipe, a set-id bit, a new file, another owner than 0/0: refused, each shown planted first); the files below `tools/router/files` must be text of at most 64 KiB and be in the `.ipk` byte for byte; `usr/sbin/nmbd` must be the built binary. `ipktool` refuses a link in the place of the binary, of the files folder and of the control folder (links below them were refused already; now tested) | `tools/router/probes.sh`, `package-files.txt`, `ipktool/main.go` |

**Finding 3, the cut.** The scrubber's cost grows with its input, so the input is cut at 4,096 bytes first. A cut
can end inside a secret, whose first half no longer has a shape the scrubber knows. A "margin longer than the
longest thing the scrubber masks" was not used: the scrubber has no such length (a URL's user part or a pair's
value can be as long as the line), and the output's bytes do not map back to input positions once a mask has
changed a length. Instead the rule rests on a property of `internal/redact` that a test holds
(`TestScrubberWorksLineByLine`): it finds every secret within one line (only a key block runs over lines, and
a block without its end withholds the rest). So nothing before the last line feed of the scrubbed text can
depend on what the cut removed, and the line the cut ended in is dropped whole. **The price:** a panic text of
one line longer than 4,096 bytes gives no text, only `panic text withheld: its first line is longer than the
bound` and its length. Panic texts of the Go runtime and of this code base are far shorter.
Measured (`TestPanicPathMemoryIsBounded`, 1 MiB and 4 MiB values as string, error and `Stringer`, of plain text
and of secrets): 9 to 55 KiB allocated on amd64 whatever the size, against the stated bound of 256 KiB in the
test (before: 16.9 MB and 66 MB). **What is not bounded:** the memory the value's own `Error` or `String` method
takes to make its text; that happens inside the value's code, before any bound can apply.
`fmt.Sprint` is no longer used on a value of unknown size (planted: 2.1 MB for a 1 MiB string). A panic value
that is neither a string, an error, a `Stringer`, a number nor a truth value now gives its type name only.

**Finding 5 and 4, decisions.** (1) The key that makes two lines "the same" is now made from the event and
values **as given**, before scrubbing, so that a repeat and a dropped line cost a map lookup and no scrub (with
the fold moved before the room check, every line of a flood would otherwise have been scrubbed). The key stays
in memory and is never written. Two lines that differ only in a value the scrubber masks are now two lines,
each written masked; before they were one line and a count. (2) The repeat memory went from 16 to 32 keys,
above the cap of 30: with 16, the second check's own reproduction (one line, 29 others, 100 repeats) had the
first line forgotten before its repeats came, and they were dropped. Now every line written within the last
60 s is still known. (3) "More than 60 s", not "at least": with "at least", 31 lines fit a closed span of 60 s
to the millisecond (planted; `TestNoSpanHoldsMoreThanTheCap`).

**Finding 6, what the marker match cannot do.** A text match cannot find a transformed copy of a helper: a
compressed one, or one with a byte of its marker changed (both planted: the name and marker checks alone pass
them). The list is the real guard: such a file is a new path, or sits at a listed path and is then no text
file, or differs from the reviewed source. The marker match stays as a second line of defence. What the list
does not judge is the *content* of the three text files below `tools/router/files`: that is review, and
`router:init` for the init script.

#### Finding 7, recorded for b2 (no change in b1)

A start that is killed before its first marker write leaves no trace. b1 has no boot id, so the reason is
always `unknown` and nothing is counted, and no wrong claim follows. **With a boot id (b2) it would:** the next
start reads the older marker of a run that did stop cleanly, in the same boot, and says `clean` although a
start in between died. Today the first marker write (`starts.json`) comes after the scrubber is built (the
slow part of a start: hundreds of milliseconds under qemu, unknown on the device), the folder is opened and
locked, and the sweep. **Requirement for b2:** a start must be counted before anything that can take long or be
killed for memory: either the start count is written first (before the scrubber is built, right after the
lock), or the previous run marker is marked as "superseded" before the heavy prepare, so that a later start can
never read `clean` across a start that left nothing. b2 must add the test: a start killed at every point
before its first write, then a start that must not say `clean`.

#### Planted faults of this round, each seen failing once

| Finding | Planted | Result |
| :--- | :--- | :--- |
| 1 (a) | hidden flag `--lab` sets a package variable; `startDaemon` goes on to `routerd.Run` when it is set | compiles only with the zero proof. The binary with `--daemon --lab`: refusal line, exit code 1, the body not entered. Fail: `TestStartDaemonIsRequireThenRun`, `TestProductFilesAreTheReviewedOnes`, `TestEveryFlagIsListed`, `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter` |
| 1 (a) | the same, handing `Run` a `sandbox.Proof{state: ...}` or `pick(state)` | does not compile (`cannot refer to unexported field state`; `cannot use pick(state) (value of int type sandbox.State) as sandbox.Proof`) |
| 1 (b) | `NMB_LAB=yes` read through the `getenv` handed to `applyProfile` | the binary with `NMB_LAB=yes --daemon`: refusal line, exit code 1. Fail: `TestStartDaemonIsRequireThenRun`, `TestProductFilesAreTheReviewedOnes`, `TestEveryEnvironmentNameIsListed`, `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter` |
| 1 (c) | new package `internal/lab` wrapping `routerd.Run`, called from `run` behind `--lab`, wired by an `init()` in a new file | the binary with `--lab`: refusal line, exit code 1. Fail: `TestProductFilesAreTheReviewedOnes`, `TestEveryFlagIsListed`, `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter`; **`router:deps` fails** (`> nmb/internal/lab`). The package calling `routerd.runBody`: does not compile |
| 1 | `cmd/nmbd` calls `routerd.RunUnfiltered` in the router build | does not compile (`undefined: routerd.RunUnfiltered`) |
| 1 | `unsafe` in `cmd/nmbd` overwrites the proof's field | the binary: `sandbox installed: seccomp filter not enforced; refusing to start`, exit code 1 (the kernel check). Fail: five tests of `cmd/nmbd`; the reviewed import list of `router:deps` (shown with `unsafe` in `internal/routerd`: `TestNoBackDoorImports` and the list) |
| 1 | `Require` gives a proof although `Install` said `unsupported` | `TestRequire` fails; the binary refuses with "not enforced"; `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter` fails |
| 1 | `Check` without the state; `Check` without the kernel | `TestRequire`, `TestProofCheck`; `TestRealKernel`, `TestProofCheck`, `TestSelfCheckWithoutAFilter` |
| 1 | `Run` without its check | `TestRunRefusesTheZeroProof` (the daemon runs; stopped by the test after 30 s), `TestRunRefusesTheZeroProofWithNoDeps` |
| 1 | an exported function of `routerd` that calls `runBody`; the constraint of `probe.go` removed | `TestTheBodyIsReachedThroughRunOnly` |
| 2 | `say` writes in the calling goroutine | `TestRefusedStartWithStalledStderr` ("did not return at all"), `TestSayWaitsForItsBoundOnly` |
| 2 | `cmd/nmbd` writes its refusal line itself | `TestRealBinaryRefusalWithStalledStderr` (the child gives up after 10 s), `TestStartDaemonIsRequireThenRun` |
| 3 | the cut text scrubbed and kept whole | `TestNoHalfSecretAtAnyCut` |
| 3 | no bound before the scrub; `fmt.Sprint` of the value | `TestPanicPathMemoryIsBounded` (5.4 to 41.7 MB; 2.1 to 8.4 MB) |
| 5 | room asked before the fold | `TestRepeatsAreFoldedBeforeTheCap`, `TestRepeatsAreFoldedWhileStdoutIsStalled`, `TestADroppedLineIsNoRepeatAnchor` |
| 5 | a dropped line noted as written | `TestRepeatsAreFoldedWhileStdoutIsStalled`, `TestADroppedLineIsNoRepeatAnchor` |
| 4 | the fixed window again | `TestRateCapAtTheWindowEdge`, `TestNoSpanHoldsMoreThanTheCap`, `TestLineRateCap`, `TestADroppedLineIsNoRepeatAnchor` |
| 4 | "at least 60 s" instead of "more than" | `TestNoSpanHoldsMoreThanTheCap` |
| 4 | the ring of times read from its next place instead of from its oldest line (my own first version; found on re-reading, not by a test: with fewer than 30 lines written the cap did not open again, and with 29 written and lines dropped nothing more would have been logged) | `TestRateCapBeforeTheRingIsFull` (added with the fix) |
| 4, 5 | the repeat memory at 16 keys again | `TestRepeatsAreFoldedBeforeTheCap`, `TestRepeatMemoryCoversTheCap`, `TestADroppedLineIsNoRepeatAnchor` |
| 6 | a link below `tools/router/files`; a link in the place of a listed file; a gzip copy of `daemonprobe`; `daemonprobe` with one byte of its marker changed as a new file, and in the place of the init script | `router:probes` exits 1 for each (list; list; list; list; "is not a text file") |
| 6 | the `.ipk` repacked with a link, a gzip copy, a set-id `nmbd`, `nmbd` replaced by the changed helper, another init script | `router:probes` exits 1 for each; the `.ipk` repacked unchanged passes |
| 6 | `probes.sh`'s own list ignoring links | its self-check: "the list check does not refuse a link ... it proves nothing" |
| 6 | `ipktool` without the entry-type check; without the two `Lstat` checks | `TestBuildRefusesLinks` (links below the folders packed; a link as the binary, the files folder, the control folder packed) |

The tests `TestDaemonModeIsRequireThenBody`, `TestRouterdRunOnlyBehindRequire`, `TestDaemonModeRequiresTheFilter`
and `TestNoSandboxStateIsNamed` named in the tables above no longer exist; `TestStartDaemonIsRequireThenRun`,
`TestRouterdNamesAreTheReviewedOnes`, `TestStartDaemonRefusesWithoutFilter` and `TestSandboxNamesAreTheReviewedOnes`
stand in their places. The state table (`unsupported`, `failed`, an unknown state, and their exact refusal texts)
moved to `internal/sandbox` (`TestRequire`), because no other package can make those states any more.

#### What ran where in this round, sizes, limits

**Size** (`router:size`, same build settings as above): 3,866,815 B stripped (before the round: 3,866,815; the
same to the byte, the new code fits the padding of the last section) and 973,948 B `xz -9e` on the working
tree, 974,772 B on the committed tree `a71896c` in the gate (before: 970,960; about +3,800; it moves with the
stamped revision, here by 824 B). The budget is unchanged (3,997,696 / 1,048,576); 130,881 B and 73,804 B are
left below it.

**System calls: none added to the allow list.** `allow_linux_mips.txt` and `zallow_linux_mips.go` are unchanged;
`router:seccomp-trace` and `router:seccomp-drift` (`check`, `runtime`, `justify`, `linked`) pass. The bounded
stderr write needs a goroutine and a timer, which the runtime had; the trace of `daemonprobe` holds no new call.
The only list that changed is `linked_refused_linux_mips.txt` (the self-check's `execve`, two lines, above).

| What | Where | Result |
| :--- | :--- | :--- |
| unit tests of `cmd/nmbd` (both tags), `internal/routerd`, `internal/sandbox`, `tools/router/...`; the tests of the `nmbprobe` build of `daemonprobe` and `internal/routerd` | PC amd64, plain and `-race` | pass |
| the same, built for linux/mips soft-float with `-tags router` | `qemu-mips-static`, user mode | pass. There the real program's table (28 child processes, and one more with stderr stalled) and the stalled-pipe tests run with real pipes nobody reads: refused start with stderr stalled 503 to 612 ms; panic with both pipes stalled 1.006 s from the panic to the return; stop with both stalled 559 ms; panic path with a 1 MiB and a 4 MiB value 16 to 44 KiB allocated |
| `router:deps`, `router:build`, `router:size`, `router:seccomp-trace`, `router:seccomp-drift`, `router:rootfs`, `router:ipk`, `router:probes`, `router:docs`, `router:version`, `router:opkg`, `router:user`, `router:init` (`tools/router/build.sh --no-test --rootfs`) | PC, `qemu-mips-static`, the 22.03.7 rootfs | all ok |
| `tools/router/qemu-selftest.sh` | PC, fakes only | 107 cases passed |
| `tools/analyse.sh` | PC | all 12 steps ok after the tests were cut to the clean-code limits |
| the full gate | PC | run after this text was written; its result is in the hand-over of the round, not here |

**Never run, as before:** the daemon with the filter installed; the self-check against a mips kernel; procd,
ujail, the real `/tmp/nmb`, uid 372; any guest step; the device. In this round in particular: the stderr bound
was never seen with procd's own pipe (the tests use a pipe of their own that nobody reads), and the proof was
never accepted by `routerd.Run` outside the tests of `internal/sandbox` (amd64, a test filter).

**Limits of this round, each a decision:**

- *A stderr line that is not written within 500 ms is lost,* and the goroutine that writes it stays in the
  `write` until the process ends, which is at once (every such line is the last thing a run does). The
  warnings of `applyProfile` (an invalid Go variable, a failed `oom_score_adj` write) are written before the
  daemon exists and are **not** bounded: they are RT-1043a's lines in `entry`, whose three statements are
  pinned. At that point no signal is taken over yet, so SIGTERM ends the process whatever it waits for.
- *A long panic text of one line gives no text* (finding 3 above).
- *The real program's table cannot name every hidden flag or variable;* it shows a sample. What makes the
  sample enough is the type: there is nothing a hidden path could hand to `Run`.
- *`router:deps` now also fails for a new `reflect` import in the router build,* although `reflect` alone cannot
  forge a proof. It is on the list because it is cheap to review and often comes with `unsafe`.
- `tools/router/build.sh` passed the 500-line limit with this round; its dependency step moved to
  `tools/router/deps.sh` unchanged (plus the import list).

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
- No test names the real run root as a text: a test file may not hold a path below the machine's temporary
  folder (hermeticcheck, rule abspath), and `tools/hermeticcheck/allowed.go` was not touched. The value of the
  constant `routerRunRoot` is therefore checked only through the init script's record (`qemu-user.init.want`,
  which is no Go test file) and by reading; `TestRouterFolderRules` checks owner, modes and name. Since the second
  fix round one test reads the constant: `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter` looks (`Lstat`
  only) whether anything is at that path before and after the real program ran, and writes nothing there.
- `CHANGELOG.md`, `WORK_STATUS.md`, brief RT-1043 row b (B-R44, b3) and the file register were not touched
  (orchestrator's).

## RT-1043b2: status path (2026-11-21, branch `pkg/RT-1043b2`, on `int/2` at `80af6d2`)

Sub-package b2 of brief section 15: boot source, publisher, server, resolver, `--status`, `--json`, the socket
and `unshare` rules, the client in the trace, the command reference; B-R20 to B-R26 and the rest of B-R15.
**Nothing here has run on a router, in a guest or on any mips kernel.** Everything ran on the PC: amd64 natively
(the seccomp mechanism on the PC's own kernel, with a test filter) and linux/mips big-endian soft-float under
`qemu-mips-static` (user mode), where the filter cannot be installed. The guest proof is b3.

### What was built

| Part | Where |
| :--- | :--- |
| Boot source: the kernel's boot id file and the first field of its uptime file | `internal/routerd/bootsrc.go` (`NewBootSource`) |
| Clock-sync reader: `adjtimex` with no mode bit | `internal/routerd/clocksync.go` (`ClockSynced`) |
| The daemon's own memory figures and the three runtime limits | `internal/routerd/memory.go` (`ReadMemory`) |
| Status record, publisher, server on `ctl.sock`, retry, the stop | `internal/routerd/status.go`, `routerd.go` |
| The fixed uid table (resolver) | `internal/routerd/peers.go` (`PeerTable`), `cmd/nmbd/profile_router.go` (`routerPeers`) |
| The server's notices, counted by kind | `internal/routerd/notices.go` |
| The socket's mode without a chmod by path | `internal/routerd/sockops.go` |
| The client behind `--status` and its printer | `internal/routerd/statuscli.go` (`Status`), `statusprint.go` |
| Options `--status`, `--json`; `startStatus`; the full build's refusal | `cmd/nmbd/main.go`, `profile_router.go`, `profile_full.go` |
| Allow list (13 names), two argument rules, the reviewed linked-but-refused calls | `internal/sandbox/allow_linux_mips.txt`, `seccomp_linux_mips.go`, `bpf.go` (`exactRule`), `zallow_linux_mips.go` (generated), `linked_refused_linux_mips.txt` |
| The client in the trace; the trace and drift steps in a script of their own | `tools/router/daemonprobe/` (`--status`), `tools/router/seccomp.sh`, `tools/router/build.sh` |
| `nmbd --status` must refuse under QEMU user mode | `tools/router/qemu-user.refuse`, `qemu-user.sh` (`init_other_refusals`), `qemu-selftest.sh` |
| Command reference | `docs/cli/nmbd.md` |

### Where the brief and the base disagree, and what was chosen

1. **`Boottime` is read from the kernel's uptime file, not with `clock_gettime(CLOCK_BOOTTIME)`** (brief section 4:
   "through the `syscall` package"). Go's `syscall` package has no such function for Linux; the raw call needs a
   pointer made with `unsafe`, and since the second check of b1 no file of `internal/routerd` or `cmd/nmbd` may
   import `unsafe` (it could forge the proof; `TestNoBackDoorImports`, the reviewed list of `router:deps`). The
   first field of `/proc/uptime` is the same clock (it goes on while the machine sleeps) in steps of 10 ms,
   read with `openat`, `read`, `close`, which the filter allowed already: no new system call, no `unsafe`, no
   new entry in the reviewed list. Both ends of the status path read it the same way. Price: the stamp is
   up to 10 ms coarse; a later component that stamps with the real call (N-17/P-10) could see a record of this
   daemon as up to 10 ms older than it is, never as "ahead". When N-17 lands, this stand-in goes.
2. **The control socket gets its mode through the thread's umask, not through chmod by path.** `statefile`
   sets a socket's mode by name (`syscall.Chmod`, which Go issues as `fchmodat`), because a socket's inode
   cannot be reached through a descriptor. Brief 5.4 keeps every path form of chmod refused, with a test.
   Both cannot hold with `statefile` as it is. Chosen: the brief's rule. `internal/routerd` wraps the folder's
   `Ops` (`sockops.go`): `Bind` sets the umask to `0117` on statefile's folder thread, whose file-system state
   is its own after `unshare(CLONE_FS)`, binds, and puts the mask back; `Chmod` for the socket's mode has
   nothing left to do and does not pass the call on; any other mode and every `Lchown` are refused.
   `statefile`'s own `lstat` check of the new socket (type and mode) is unchanged, so a umask that did not work
   fails closed (`bad_mode`, `status_listen_failed`). The filter allows `umask` and not `fchmodat`. `umask`
   gives uid 372 nothing it did not have: it only shapes the modes of files the process itself creates, and
   `fchmod` (b1) sets any mode on those already. The other way (allow `fchmodat`, no wrapper) is one line
   in the allow list and one in the test; it is the orchestrator's choice.
3. **Two calls the brief predicted are not needed and stay refused: `setsockopt`, `shutdown`.** Two it did not
   name are needed: `lstat64` (statefile checks the socket by name before the rename and before a connect) and
   `umask` (point 2). The list is the trace's, as brief 5.4 says.
4. **The status client lives in `internal/routerd` (`Status`), not in `cmd/nmbd`** (brief 5.2 lists only the
   options there). It is entered with the proof exactly as `Run` is: `Status(sandbox.Proof, StatusDeps)` checks
   the proof first, `cmd/nmbd`'s `startStatus` is the same three statements as `startDaemon`, and the trace
   helper reaches it through `StatusUnfiltered`, which exists only with the tag `nmbprobe`. So B-R25 is held
   by the type, not by a test alone, and `cmd/nmbd` still imports neither `internal/ipc` nor `internal/status`.
5. **The start is counted right after the lock** (finding 7 of the second check of b1): the order of a start is
   now folder and lock, the two markers (`starts.json`, then `run.json`), the sweep, and only then the scrubber
   (the slow step), the logger and the lines. A marker write that fails before there is a logger is logged once
   the logger is there. Stop order: state `stopping`, the clean run marker, the server closed (waited for for
   500 ms at most), the notices not yet written, the stop line (500 ms at most). The brief's 3.1 point 6 names
   the server before the marker; the marker stays first, as b1 decided.
6. **`Deps.Clock` may be nil**: the body then makes the machine's clock on `Deps.Boot`. `cmd/nmbd` hands in the
   boot source only, so the boot id file is read behind `Proof.Check`, not while the arguments of `Run` are made.
7. **`seccomp_default: errno` is evidence, not a constant of the profile:** `Run` sets it after `Proof.Check` saw
   the kernel answer `EPERM` to a call outside the list. The trace helper, which has no proof, shows no such member.
8. **`details` are as of the last publish**, so `uptime_s` moves in steps of 15 s; `age_ms` of the client says how
   old the record is. For b3's `system:status` ("`uptime_s` growing between two calls"): the calls must be
   more than 15 s apart.
9. **`mem_limit_bytes` and `gc_percent` are left out when the limit is switched off** (the runtime then reports
   its largest number, which no strict JSON reader takes); `clock_synced` is left out when the kernel cannot be
   asked; `revision` and `commit_time` when the build did not record them. Never 0, never a placeholder.
10. **`--status` exits 70 after a panic** (stderr `nmbd: panic`), as the daemon does. Brief 3.5 lists 0, 1 and 2;
    70 is nmbd's existing panic code, not a new one.
11. **One stderr line with a code when the daemon could not be asked** (`run_dir_refused: ...`,
    `status_unreachable: ...`), beside the brief's stdout answer (`daemon: unknown`, `reason: no_answer`).
12. **The JSON answer has one member more than the brief's three, `details_dropped`, only when the client left
    members of `details` out** (a hostile or foreign daemon; this daemon's 18 members never are).
13. **`tools/router/build.sh` was over the 500-line limit on the base** (521 lines after the merge of b1 and the
    image recipe; `analyse:cleancode` fails on `int/2` for it). The trace and drift steps moved, unchanged
    but for the new run, to `tools/router/seccomp.sh`; `build.sh` is 443 lines.
14. **Brief B-6, hermeticcheck entries:** none was needed and `tools/hermeticcheck/allowed.go` was not touched.
    The kernel's paths are constants of product files (the rule is about test files); the tests give the boot
    source fixture files, the memory reader a fake, and name no machine path. The line that would be needed
    to test the real paths in a Go test is `{"internal/routerd", KindTest, []string{RuleAbsPath}, "..."}`; it is
    not asked for. The real paths run in `router:seccomp-trace` (`daemonprobe --status`), which fails without
    a boot stamp in the lines.

### The log path and the EndRecord rule (brief 3.6, section 8)

`internal/redact` on this base has `Writer.EndRecord`. The daemon's log path does not use a `redact.Writer`
(b1, decision 1: the mask of a pair at the end of an encoded JSON string takes the closing quote with it).
It asks the scrubber once per text (`Scrubber.Scrub`), which keeps nothing between calls, so every line is a
record of its own. `TestEveryLineIsItsOwnRecord` holds both: a key block that begins in one line and never ends
does not swallow the next line, and for each text one call gives what a `Writer` gives for that line followed
by `EndRecord`. (Seen on the way, not this package's: two records written to a `redact.Writer` with no line
feed between them are scrubbed as one text, although `EndRecord` stands between them; the comparison above
therefore uses whole lines.)

### What a client can and cannot do to the daemon

- The loop never touches a connection. The server's goroutines (the accept loop, one per connection, 32 at
  most and 8 per uid, `internal/ipc`'s caps) read the record through an atomic pointer; the loop publishes with
  a pointer swap behind a short lock.
- The server's notices (`ipc_refused` and the others) are only counted by kind; the loop writes one line per
  kind at its next tick (and at the stop). A flood of refused frames is one line per kind and tick, with the
  count, the uid, the verb (a name of the daemon's own table) and the code of the last one, never the
  client's text. The cap of 30 lines a minute still stands above that.
- The stop closes the server on a goroutine of its own and waits 500 ms at most. Worst end: 500 ms for the
  server, 500 ms for the stop line, 500 ms for a stderr line: 1.5 s, inside the 2 s of the brief.
- Not closed by this package: a panic inside `internal/ipc`'s own connection goroutines (they are started with a
  bare `go` there, outside this package's wrapper) would reach the runtime's printer. The handler and the
  accept loop are wrapped (`guarded`, `spawn`): a panic there is an internal error for the client and the fixed
  panic line and exit code 70 for the daemon. A failed thread creation for the socket's folder thread is a
  fatal error of the Go runtime (exit code 2, its own text), as every failed thread creation is.

### Stand-ins (brief 13, B-4), to be replaced by their owners, not extended

| Stand-in | Owner | Where |
| :--- | :--- | :--- |
| boot source (`BootID`, `Boottime`) | N-17/P-10 | `internal/routerd/bootsrc.go` |
| `ClockSync` through `adjtimex` | N-17/P-10 | `internal/routerd/clocksync.go` |
| the two-row resolver (`372: nmbd`, `0: priv`) | P-10 | `internal/routerd/peers.go`, `cmd/nmbd/profile_router.go` |
| the `details` schema (`spec/status/nmbd.schema.json` does not exist): the 18 members are held by `TestStatusRecordGolden` and `TestStatusMembersAndNothingElse` | P-10 | `internal/routerd/status.go` |
| the level of the record is the constant `info` (no run-time level) | C-03b | `internal/routerd/status.go` (`logLevel`) |
| no `version` member (C-05's function is not on this base) | C-05 | |
| the stdout sink and the panic wrapper, as in b1 | C-03b, C-03 | |

For the orchestrator's register (brief 13, B-3): `RUN/nmbd/ctl.sock`, a socket, mode 0660, owner and group of
the daemon, made by `ipc.Listen` at every start (the name stays after a stop, as `internal/ipc` documents).

### Seccomp: what was added, and from where

Added to `allow_linux_mips.txt` (the traced list; `seccompgen gen` re-run): **`accept4`, `adjtimex`, `bind`,
`connect`, `fchdir`, `getpeername`, `getsockname`, `getsockopt`, `listen`, `lstat64`, `socket`, `umask`,
`unshare`**. Every one was seen after the first `seccomp` call in the trace of `daemonprobe --status` (the daemon
serving and the client asking, in one process), and `seccompgen justify` and `linked` pass on the scan of the
linked `nmbd`.

| Call | Issued by | For |
| :--- | :--- | :--- |
| `unshare` | `syscall.Unshare` in `statefile.(*Dir).inFolder` | **only `unshare(CLONE_FS)`** (argument rule): the folder thread's own working folder |
| `fchdir` | `syscall.Fchdir`, the same function | the thread enters the checked folder descriptor |
| `socket` | `syscall.Socket` in `statefile.bindSocket` and `connectSocket` | **only the domain `AF_UNIX`** (argument rule) |
| `umask` | `syscall.Umask` in `routerd.socketOps.Bind` | the socket's mode 0660 at bind (decision 2) |
| `bind`, `listen` | `statefile.systemOps.Bind`, `syscall.Listen` in `bindSocket` | the listening socket under its temporary name |
| `lstat64` | `syscall.Lstat` in `statefile.systemOps.Lstat` | type and mode of the new socket; owner and type before a connect |
| `connect` | `statefile.systemOps.Connect` | `nmbd --status` |
| `accept4` | `internal/poll.accept` | `internal/ipc`'s `Serve` |
| `getsockopt` | `syscall.GetsockoptUcred` (`SO_PEERCRED`, `internal/ipc`), `syscall.GetsockoptInt` (`SO_TYPE`, `net.FileListener`, `net.FileConn`) | the peer's uid; the socket's kind |
| `getsockname`, `getpeername` | `net`'s `newFileFD` and accept | the addresses of the wrapped socket |
| `adjtimex` | `syscall.Adjtimex` in `routerd.clockSynced` | the clock state, read only |

The two argument rules use the mechanism of the a3-2 narrow round (`flagRule`): `exactRule(nr, arg, value)` denies
every bit outside the value and needs every bit of it, on the low word of the argument (offset `16+8n+4` on
big-endian). `TestExactRule` interprets both byte orders; `TestMipsStatusRules` runs the router's own generated
program; `TestRealKernel` (amd64, the PC's kernel, a test filter with the same two rules) sees
`unshare(CLONE_NEWUSER)`, `unshare(CLONE_FS|CLONE_NEWUSER)`, `socket(AF_INET, ...)` and `socket(AF_NETLINK, ...)`
answered `EPERM` and `unshare(CLONE_FS)` and `socket(AF_UNIX, ...)` working.

Left the never-allowed list (`consts_linux_mips_test.go`): the 13 names. **Still on it**, with what was added in
this round: every path form of chmod and chown, `socketpair`, `accept`, `sendto`, `recvfrom`, `sendmsg`,
`recvmsg`, `sendmmsg`, `recvmmsg`, `setsockopt`, `shutdown`, `chdir`, `rename`, `unlink`, `truncate`, `ftruncate`,
`settimeofday`, `clock_settime`, `clock_adjtime`, and the multiplexers.

**Linked but refused** (`linked_refused_linux_mips.txt`, ten new lines, each with what its caller does with the
refusal): `fchmodat` and `4452` (`fchmodat2`; behind `statefile`'s `Chmod`, which the wrapper never calls),
`lchown` (the same, for a client group this build never gives), `dup` (the fallback of the descriptor copy for
kernels before 2.6.24), `recvfrom`, `sendto`, `setsockopt` (methods of `net`'s connection types that `internal/ipc`
does not call), `fchownat`, `fstatat64`, `readlinkat` (`os.Root`, which only the clock's zone loader opens, and the
daemon has no zone source).

**By hand** (what the scan does not see: calls through the `Ops` interface, method values and `net`'s
interfaces), read from the sources of the status path:

| Code | Calls | In the filter |
| :--- | :--- | :--- |
| `statefile.(*Dir).ListenUnix` on the folder thread | `clone` (a thread), `unshare(CLONE_FS)`, `fchdir`, `getrandom`, `socket(AF_UNIX)`, `umask`, `bind`, `umask`, `listen`, `lstat64`, `renameat` (with `AT_FDCWD`), on a failed step `close` and `unlinkat`; `exit` of the thread | all allowed, traced |
| `net.FileListener`, `net.FileConn` | `fcntl` (`F_DUPFD_CLOEXEC`, `F_GETFL`/`F_SETFL`), `getsockopt(SO_TYPE)`, `getsockname`, `getpeername`, `epoll_ctl`, `close` | allowed, traced |
| `internal/ipc` server | `accept4`, `getsockopt(SO_PEERCRED)`, `read`, `write`, `close`, `epoll_pwait`, timers | allowed, traced |
| `internal/ipc` client (`Dial`, `Call`) through `statefile.(*Dir).DialUnix` | the folder thread as above, `lstat64`, `socket(AF_UNIX)`, `connect`, `getsockopt(SO_PEERCRED)`, `write`, `read`, `close` | allowed, traced |
| boot source, memory reader | `openat`, `fstat64`, `read`, `close` of four `/proc` files | allowed (b1's calls) |
| `routerd.ClockSynced` | `adjtimex` | allowed, traced |
| not used, refused: `statefile`'s `Chmod` and `Lchown` by name, datagram and message calls, socket options, `accept` without flags (Go falls back to it only on `ENOSYS`, which the 5.10 kernel does not answer for `accept4`) | | `EPERM` |

**What the 13 calls give a compromised nmbd beyond finding 13 of b1** (for the security review): Unix sockets
of any type (`SOCK_STREAM`, `SOCK_DGRAM`, `SOCK_SEQPACKET`), named, unnamed or abstract, so it can listen on and
connect to any Unix socket the file modes let uid 372 reach (on this image: `ubus`'s socket is root-only; the
abstract namespace is shared with every process of the router, there being no network namespace); it cannot
send a descriptor or credentials (`sendmsg` and `recvmsg` stay refused), nor make any network, netlink or packet
socket, so CAP_NET_RAW stays out of reach. `unshare(CLONE_FS)` and `fchdir` let one thread have another working
folder, which changes nothing it may open. `lstat64` reads the type, owner, mode and size of any path it may
search. `adjtimex` without a mode bit reads the clock state; with one it needs CAP_SYS_TIME, which is not held
(the filter does not look at the mode: a later round could add a rule for "no mode bit" if the capability set
ever grows). `umask` shapes only its own files' modes. `getsockopt`, `getsockname`, `getpeername`, `accept4`,
`bind`, `listen`, `connect` work on sockets it could make.

### U-B8, answered on the first run

Under `qemu-mips-static`: `adjtimex` in read mode answers `TIME_OK` (the PC's own state, passed through); the
uptime file and the boot id file are the PC's, passed through; `/proc/self/statm` and `/proc/self/status` are
those of the QEMU process. `unshare(CLONE_FS)`, `fchdir`, `umask` and `SO_PEERCRED` behave as on the PC.

### Requirement to test

| Id | Where | Tests |
| :--- | :--- | :--- |
| B-R20 | `bootsrc.go` | `TestBootSourceReadsItsFiles`, `TestBootIDUnknownStaysUnknown`, `TestUptimeUnknownStaysUnknown`, `TestNewBootSourceIsLazy`, `TestReadBounded`; `TestClockSynced` (the sync reader); the real files: `router:seccomp-trace` |
| B-R21 | `status.go`, `memory.go` | `TestStatusRecordGolden`, `TestStatusMembersAndNothingElse`, `TestStatusTouchedEveryTickPublishedEveryThird`, `TestMemoryFigures`, `TestRuntimeFigures`, `TestStatusWithUnknownBoot` |
| B-R22 | `status.go`, `peers.go`, `sockops.go`, `cmd/nmbd` | `TestStatusVerbTable`, `TestStatusUIDTable`, `TestPeerTable`, `TestRouterPeers`, `TestOnlyTheTwoMarkers` (the socket, 0660); two real users (PC, namespace tier): `TestStatusPathWithTwoRealUsers` |
| B-R23 | `statuscli.go` | `TestStatusNeverShowsAStaleRecordAsCurrent`, `TestStatusClientRefusals`, `TestStatusClientChecksTheSocketsUser`, `TestStatusClientIsReadOnly`, `TestStatusClientOnItsOwnClockAndScrubber`, `TestStatusStoppingThenNoAnswer`; the impostor with two real users: `TestStatusPathWithTwoRealUsers` |
| B-R24 | `statusprint.go`, `cmd/nmbd/main.go` | `TestStatusPlainGolden`, `TestStatusRecordGolden`, `TestStatusExitCodeByState`, `TestStatusHostileAnswer`, `TestStatusRecordTextsAreCleaned`, `TestCleanerText`, `TestStatusOutputError`, `TestStatusClientPanic`, `FuzzStatusAnswer`, `FuzzCleaner`, `TestStatusOptionOnTheLine`, `TestOnlyTheClientWritesItsAnswer` |
| B-R25 | `statuscli.go` (`Status`), `cmd/nmbd` (`startStatus`) | `TestStatusRefusesTheZeroProof`, `TestStartStatusRefusesWithoutFilter`, `TestEntryRefusesTheDaemonWithoutTheFilter`, `TestEntryHandsTheInstalledStateToTheStatus`, `TestStartDaemonIsRequireThenRun` (both bodies), `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter` (rows for `--status`), `TestRealBinaryRefusalWithStalledStderr`; `router:init` with `qemu-user.refuse` (the shipped mips binary); self-test cases `user-init-status-*`; full build: `TestEntryRefusesTheDaemonInTheFullBuild` |
| B-R26 | `docs/cli/nmbd.md` | `TestHelpMatchesReference`, `TestHelpNamesDaemon` (the changelog entry is the orchestrator's) |
| B-R15 (rest) | `internal/sandbox`, `tools/router/seccomp.sh` | `router:seccomp-trace`, `router:seccomp-drift` (`check`, `runtime`, `justify`, `linked`); `TestExactRule` (both byte orders), `TestMipsStatusRules`, `TestMipsStatefileCallsAllowed`, `TestMipsFilter` (never-allowed list), `TestRealKernel` (amd64); `TestSocketModeWithoutChmodByPath`, `TestSocketOpsRefuseOtherChanges` |
| B-R12 (the part b1 left) | `status.go` | `TestSocketRetriedEvery60s`, `TestWriteFailureIsDegraded` |
| B-R11 with a boot id (finding 7) | `routerd.go` (`count`) | `TestStartIsCountedBeforeTheSlowStep`, `TestScrubberNotBuilt`, `TestStartKilledAtEveryPoint` |
| B-R05, B-R06 with clients | `status.go`, `notices.go` | `TestHostileClientsCannotBlockTheLoopOrTheStop`, `TestStopWithHostileClientsInRealTime`, `TestServerPanicEndsTheDaemonWithTheFixedLine`, `TestNoticesAreCountedByKind`, `TestEveryLineIsItsOwnRecord` |
| B-R14 | | `TestNoNetworkAndNoProcess` (now: `internal/ipc` only in the files of the status path), `TestMipsStatusRules` |

**Finding 7, what the test shows and what it cannot.** `TestStartKilledAtEveryPoint` kills a start at every
system call on its folder, after a clean run, and looks at the start after it. From the call after the first
rename on (the count is then in place) the next start says `unknown` and counts an unclean run. A kill before
that rename leaves both markers as they were, and the next start says `clean`: nothing on this machine remembers
that start, as nothing remembers a start killed before it reached the folder at all. That window is the folder
opened, checked and locked, the two old markers read, and one file of a few bytes written (the test holds it at
32 calls at most); the scrubber, the sweep and everything slow come after it.

### Size (B-R16)

Measured on the PC, go1.27.4, `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0 -tags router -trimpath
-ldflags='-s -w'` (`router:size`):

| | Stripped B | `xz -9e` B |
| :--- | ---: | ---: |
| `nmbd` after b1 (its second fix round) | 3,866,815 | 974,772 |
| `nmbd` with the status path (`router:size` of the full run, commit `166286e`) | 4,325,567 | 1,077,300 |
| old budget (b1) | 3,997,696 | 1,048,576 |
| new budget (measured plus 10 %, rounded up to 64 KiB) | 4,784,128 | 1,245,184 |

The status path costs 458,752 B stripped and about 102,000 B `xz` (`internal/ipc`, `internal/status`, the socket
half of `net`, `runtime/metrics`); it passed the b1 budget on both figures, as the b1 notes expected. The `xz`
figure moves by a few hundred bytes with the stamped revision (1,076,820 on the working tree before the commit,
1,076,980 on the first commit). The brief predicted 3,997,887 / 1,007,596 for b1 and b2 together; the real
figure is 8 % (stripped) and 7 % (`xz`) above that.

**The image rule** (`ipktool imagesize`, which `tools/router/imagebuilder.sh` runs on every image; it is the hard
limit and was not touched): no image was built in this round. On a synthetic TP-Link v1 header (`fw_length`
0x7C0000; the squashfs of image c, 3,066,381 B, plus what `nmbd` grew by against the skeleton in `xz`; the
largest squashfs offset that image c's 82 used blocks allow) `ipktool imagesize -overlay-min 1048576` passes: 33
erase blocks free with the measured size, 30 with `nmbd` at its new budget. This is an estimate (squashfs
compresses in blocks, not as one `xz` stream); the measurement is the next ImageBuilder run. The RAM cost of a
4.3 MB text on a 32 MiB device is not known (guest: b3; device: RT-1043f).

`router:deps`: three packages more only in the router build (`nmb/internal/ipc`, `nmb/internal/status`,
`runtime/metrics`; 72 in all), listed in `router-only-deps.txt`. The reviewed list of `unsafe` and `reflect`
imports is unchanged.

### What ran where

| What | Where | Result |
| :--- | :--- | :--- |
| unit tests of `internal/routerd`, `cmd/nmbd` (both tags), `internal/sandbox` (both tags), `tools/router/daemonprobe` | PC amd64, `-race` | pass: 123 (one more not run: the namespace-tier test), 36 and 27, 18 and 18, 5; no failure |
| the tests of the `nmbprobe` build (`daemonprobe`, `internal/routerd`) | PC amd64, `-race` | 8 pass |
| `TestStatusPathWithTwoRealUsers` | PC amd64, namespace tier (`NMB_TESTBED_TIERS=netns`): user, network and mount namespaces of its own, the bed's uid 0 and uid 1; also in box mode | pass |
| the same four packages for linux/mips soft-float, `-tags router` | `qemu-mips-static`, user mode | pass: 123 (the namespace-tier test not run there), 36, 25, 5. `internal/routerd` takes 172 s there on a quiet PC and 360 s on a loaded one |
| every package of the tree (`router:test` of `tools/router/build.sh --rootfs`, commit `166286e`) | `qemu-mips-static`, user mode | 54 ok lines (52 packages and the two of the `nmbprobe` build), no failure, 805 s |
| `router:deps`, `router:build`, `router:size`, `router:seccomp-trace`, `router:seccomp-drift`, `router:rootfs`, `router:ipk`, `router:probes`, `router:docs`, `router:recipe`, `router:nokey`, `router:version`, `router:opkg`, `router:user`, `router:init` (the same run) | PC, `qemu-mips-static`, the 22.03.7 rootfs | all ok |
| `router:hotplug`, `router:login` (the same run) | | **not finished**: stopped by the implementer after 50 minutes in the hotplug self-test, which had printed PASS lines only. Both are RT-1043a3-3's, and nothing they run was changed here |
| the shipped mips `nmbd` with `--status` and with `--status --json` | `qemu-mips-static` with the rootfs (`router:init`, `qemu-user.refuse`) | **refuses**, exit code 1, the exact line: the positive test |
| the daemon serving and the status client asking, on mips | `daemonprobe --status` under `qemu-mips-static -strace`; the filter is **not** installed there | the client prints `daemon: ok`, `starts: 3`, `last_restart: clean`; the socket has mode 660; clean stop |
| `tools/router/qemu-selftest.sh` | PC, fakes only | 111 cases passed (four new) |
| `FuzzStatusAnswer`, `FuzzCleaner`, `FuzzRun` (`cmd/nmbd`) | PC, by hand | 40 s, 29,143 inputs; 45 s, 34,015 inputs; 15 s, 15,574 inputs; no finding. Most mutations of a record are refused by the strict decoder, so `FuzzStatusAnswer` reaches the printer mainly through its seeds; `FuzzCleaner` feeds the printer's own two readers directly |
| the new tests eight times over, `TestSocketRetriedEvery60s` sixty times | PC amd64, `-race` | pass (after the fix of a race in the test itself: it asked for the record before the tick that made the socket had published it) |
| `tools/analyse.sh` | PC | all 12 steps ok |

**Never run:** the daemon or the status client with the filter installed (no mips kernel has seen this filter;
the amd64 kernel test covers the mechanism and the two argument rules, with a test filter, not the mips list);
`nmbd --status` as root against a daemon of uid 372 (the namespace tier stands in with uid 0 and uid 1 of a user
namespace); procd, ujail, the real `/tmp/nmb`; any guest step of brief section 9; anything on the device.

**Only the guest (b3) can show:** that `unshare(CLONE_FS)`, `fchdir`, `umask`, `socket(AF_UNIX)`, `bind`,
`listen`, `lstat64`, `accept4`, `connect`, `getsockopt(SO_PEERCRED)`, `getsockname`, `getpeername` and `adjtimex`
work under the filter on the 5.10 mips kernel, on every thread, in the jail (U-B2: `system:status`); that the
two argument rules read the right word on a real big-endian kernel; that `/proc/sys/kernel/random/boot_id`,
`/proc/uptime`, `/proc/self/statm` and `/proc/self/status` can be read inside the jail (if not: no boot stamp,
`daemon: unknown`, `reason: boot_unknown`, and the step fails); that root in the console reaches the socket of
uid 372 and passes `SO_PEERCRED`; that a root process can install the filter (`--status` in the ssh session);
RSS and `VmData` with the status path. **Only the device can show:** how long building the scrubber takes on the
400 MHz CPU, at each start and at each `nmbd --status` (it is built once per call, after the answer is in);
whether busybox `ntpd` clears the kernel's unsynchronised flag (U-B5); the rest of brief section 9's last
paragraph.

### Planted faults, each seen caught once

On the PC (amd64) unless named. "mips": the test binary under `qemu-mips-static`. "two users": the namespace tier.

| Requirement | Fault | Caught by |
| :--- | :--- | :--- |
| B-R20 | a zero boot time when the uptime file is missing; a zero boot id when its file is missing | `TestUptimeUnknownStaysUnknown`; `TestBootIDUnknownStaysUnknown` |
| B-R21 | a member `host` added to `details`; `max_age_ms` 30,000; the record published on every tick | `TestStatusMembersAndNothingElse`, `TestStatusRecordGolden`, `TestStatusPlainGolden`; `TestStatusRecordGolden`, `TestStatusTouchedEveryTickPublishedEveryThird`; the same |
| B-R22 | a resolver that answers every uid; `status.watch` served; a third row in the profile's table | `TestStatusUIDTable`, `TestPeerTable`, two users; `TestStatusVerbTable`; `TestRouterPeers`, `TestRouterdNamesAreTheReviewedOnes` |
| B-R22, B-R15 | the socket made with the process's own mask (no `umask` call); the socket readable by others | `TestSocketModeWithoutChmodByPath`, `TestOnlyTheTwoMarkers`, `TestSocketOpsBindSetsAndRestoresTheMask`; two users |
| B-R23 | the record printed without the judgement; the folder's mode not checked by the client; the client expecting uid 0 instead of the folder's owner; (`internal/ipc`, restored) the server's uid not compared | `TestStatusNeverShowsAStaleRecordAsCurrent`; `TestStatusClientRefusals`; two users; two users (the impostor read the client's request) |
| B-R24 | what is not printable passed through; the scrubber skipped; no bound on a value; exit code 0 for a degraded daemon; `--json` without `--status` accepted; `--status` with `--help` accepted; `--json` not handed on | `TestStatusHostileAnswer`, `TestCleanerText`, `FuzzStatusAnswer` (its seeds), `TestStatusRecordTextsAreCleaned`; `TestStatusExitCodeByState`, `TestWriteFailureIsDegraded`; `TestStatusOptionOnTheLine`, `TestEntryHandsTheInstalledStateToTheStatus` |
| B-R25 | `Status` without its check; the refusal of `--status` on stdout; an environment switch in `startStatus`; `entry` handing the status a constant state; the full build answering `--status` | `TestStatusRefusesTheZeroProof`; `TestStartStatusRefusesWithoutFilter`, `TestStartDaemonIsRequireThenRun`, `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter`; `TestEveryEnvironmentNameIsListed`, `TestEveryUseOfTheProcessIsListed`; `TestMainAndEntryAreExactlyTheHandOff`; `TestEntryRefusesTheDaemonInTheFullBuild` |
| B-R25 | fake `nmbd` whose status client runs under QEMU user mode, with and without `--json` | self-test cases `user-init-status-runs-fails`, `user-init-status-json-runs-fails` |
| B-R26 | the option taken out of the reference | `TestHelpMatchesReference` (it also failed by itself before the reference was written) |
| B-R15 | the low word read at the little-endian offset on big-endian; `exactRule` letting one more bit through; `exactRule` needing nothing | `TestExactRule`, `TestArgLow`, `TestCloneRule`; `TestExactRule`, `TestRealKernel` |
| B-R15 | (mips) `unshare` unfiltered; `socket` unfiltered; the socket rule on the type argument | `TestMipsStatusRules` |
| B-R15 | (amd64 kernel) the test filter without the `unshare` rule; without the `socket` rule | `TestRealKernel` (`unshare(CLONE_NEWUSER)` worked; `socket(AF_INET)` worked) |
| B-R15 | the socket's `Ops` not wrapped (statefile's chmod by name); the mask not put back | `TestSocketModeWithoutChmodByPath`; `TestSocketOpsBindSetsAndRestoresTheMask` (the first form of the test looked at the process's mask only and missed it: the thread's file-system state is its own) |
| B-R15 | `lstat64` deleted from the allow list; `umask` deleted without regenerating; `fchmodat` added to it; the reviewed line of `setsockopt` taken out of `linked_refused_linux_mips.txt` | `seccompgen check` ("traced call ... would be denied"; "stale ... entry fchmodat: not traced"), with `fchmodat` also `TestMipsFilter` and `TestMipsStatefileCallsAllowed` (mips); `seccompgen linked` |
| B-R25 | the runner without the rows of `qemu-user.refuse` that are not the init script's | the four self-test cases `user-init-status-*` fail |
| B-R12 | the socket tried again on every tick; never tried again; the retry on the wall clock; a panic when the socket cannot be made; a write failure not shown as degraded | `TestSocketRetriedEvery60s`; `TestWriteFailureIsDegraded` |
| B-R11 (finding 7) | the start counted after the scrubber is built; four sweeps before the count | `TestStartIsCountedBeforeTheSlowStep`, `TestScrubberNotBuilt`; `TestStartKilledAtEveryPoint` (the window grew) |
| B-R05, B-R06 | one line per refused frame; the stop waiting for the server without its bound; a handler's panic not guarded; the loop ignoring a broken status path | `TestHostileClientsCannotBlockTheLoopOrTheStop`, `TestNoticesAreCountedByKind`; `TestStopWithHostileClientsInRealTime`; `TestServerPanicEndsTheDaemonWithTheFixedLine` |

Found by the tests or the tools on the way, not planted: the race detector saw the trace helper's daemon and
client write one `bytes.Buffer` from two goroutines (the helper's stdout is now behind a lock; `nmbd` has no such
path); `strictjson` refuses a `details` object with a name given twice or a number outside JSON's whole
numbers, so such an answer is `invalid` before the printer sees it; the scrubber answers a control character
with a three-byte replacement character, so the printer replaces by character, not by byte.

### Not done in b2, and why

- **`CHANGELOG.md`, `WORK_STATUS.md`, the file register** (B-R26 names the changelog): the orchestrator's. The
  entry must say "QEMU only, not run on the router", as the command reference does.
- **Guest steps, `data=` limit, brief RT-1043 row b, the pre-flash table** (B-R30 to B-R44): b3.
- **A hermeticcheck entry** (brief 13, B-6): not needed (decision 14).
- **The owner check and the peer check of the client cannot be told apart from outside** when the socket's
  owner and its server are the same wrong user (`TestStatusClientChecksTheSocketsUser`, and the first half of
  the two-user test): both answer `refused peer_mismatch`. The peer check alone is shown by the impostor of the
  two-user test (a socket owned by the expected user, served by another); the owner check alone (a socket of
  another owner served by the expected user) needs a socket handed from one user to another and is
  `internal/ipc`'s own test (`TestClientChecksTheServersUser`).
- **`uptime_s` every 5 s**: the brief publishes figures every third tick (decision 8).
- **A rule for `adjtimex` "no mode bit"**: not needed while CAP_SYS_TIME is not held; noted for the security review.

### Tests of b1 that changed, and why

| Test | Change |
| :--- | :--- |
| `TestStartGoldenLinesAndMarkers`, `TestIgnoredSignals`, `TestPanicIsOneScrubbedLineAndExit70`, `TestClosedStdoutDoesNotEndTheDaemon`, `TestHeapFlatAndLimitsUntouched` | a start writes a third line (`status_listen_ok`) |
| `TestOnlyTheTwoMarkers`, `TestEveryNameIsBelowTheRunFolder` (`allowedName`), `TestThousandStartsDoNotGrow`, `TestWriteFailuresDegradeWithoutALoop` | the folder holds `ctl.sock` too (and, for a moment, its temporary name) |
| `TestMissingDependencyRefused` | no clock is no missing dependency any more (decision 6); no stdout, no stop channel and no pid are |
| `TestThousandStartsDoNotGrow` | a start costs more with the socket (a thread, a socket, a server): a thousand of them take 64 s under `qemu-mips-static` on a loaded PC, past the 60 s that one wait of the test bed may last. The runs no longer wait for a line (`quickRun`: the stop signal is in the channel before the start) and the test has its own hang limit. It was seen failing for that reason once, under load, before the change |
| `TestNoNetworkAndNoProcess` | `internal/ipc` may be imported, by the four files of the status path only; `net` and `os/exec` by none |
| `TestTheBodyIsReachedThroughRunOnly`, `TestRunChecksTheProofFirst` | the exported functions now include `Status`, `StatusUnfiltered`, `NewBootSource`, `ClockSynced`, `ReadMemory`; `Run` also notes the default action its check saw |
| `cmd/nmbd`: `TestStartDaemonIsRequireThenRun`, `TestSandboxNamesAreTheReviewedOnes`, `TestRouterdNamesAreTheReviewedOnes`, `TestEveryFlagIsListed`, `TestMainAndEntryAreExactlyTheHandOff`, `TestProductFilesAreTheReviewedOnes`, `TestRealBinaryNeverStartsTheDaemonWithoutTheFilter`, `TestRealBinaryRefusalWithStalledStderr`, `TestHelpNamesDaemon` | `startStatus` beside `startDaemon` (`sandbox.Require` named twice, both bodies pinned), the flags `status` and `json`, the status closure in `entry`, `runtime/debug` in the router profile's imports, rows for `--status` in the table of the real program |
| `internal/sandbox`: `neverAllowed`, `TestMipsStatefileCallsAllowed`, `TestRealKernel` | the 13 names left the never-allowed list and entered the reviewed list; the kernel test's filter has the two new rules |

A rule of the test bed met on the way: `tier.RealDeadline(t, d)` fails the test when the *test* still runs `d`
after the call, not when one wait lasts `d`. A test of this package that calls `waitCount`, `eventually` or the
status client must therefore end within 60 s of its first such call, also under `qemu-mips-static` on a loaded
PC. The slowest of the new tests there: `TestHostileClientsCannotBlockTheLoopOrTheStop` 4.6 s,
`TestStatusMembersAndNothingElse` 4.8 s, `TestStartKilledAtEveryPoint` 6.5 s (it waits for no line).
