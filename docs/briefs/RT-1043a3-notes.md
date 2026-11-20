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
