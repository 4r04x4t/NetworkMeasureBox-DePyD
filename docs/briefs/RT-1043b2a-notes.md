# Notes RT-1043b2a: nmbd did not start on the device (the 32 MiB DRBG memory)

Narrow fix round on RT-1043b2 (2026-11-21, branch `pkg/RT-1043b2a`, on `pkg/RT-1043b2` at `595a17f`). The brief is
the orchestrator's order for this round plus `docs/briefs/RT-1043b.md`; these notes add to
`docs/briefs/RT-1043b-notes.md` and replace what that file says about `crypto/rand` (its Seccomp table, row
"`crypto/rand` when `getrandom` is not there": that path no longer exists).

## 1. The fault, as the device showed it

Evidence of the orchestrator's device test (`WORK_STATUS.md`, commit `726d2b2`; nothing of it was run in this
round, nothing here touched the router):

| Fact | Value |
| :--- | :--- |
| device | TP-Link TL-WR1043ND v1, 24.9 MB of RAM for Linux, kernel 5.10.221, `vm.overcommit_memory=0` |
| program | the router build of `nmbd` of RT-1043b2 (`GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0`, `-tags router`) |
| symptom | SIGSEGV at exec, before the first instruction, also for `nmbd --version` |
| cause | the writable LOAD segment has MemSiz 0x2034a50 (33,770,064 B): `crypto/internal/fips140/drbg.memory` of go1.27.4 is a zero-filled array of 32 MiB, linked through `crypto/rand` |
| only importer in the router build | `internal/statefile/sys.go`, `systemOps.Random` (`rand.Read` for 8 bytes of a temporary file's name) |
| a program that only prints a line | starts on the device; RW segment MemSiz 0x309f4 (199,156 B) |
| the same `nmbd` with `vm.overcommit_memory=1` | starts; the daemon ran under its seccomp filter, RSS about 4.8 MB |

Reproduced on the PC in this round, without the device: `nmbd` built from `595a17f` has the LOAD lines
`0x231840` (R E), `0x1b4340` (R), FileSiz `0x137a0` / MemSiz `0x2034a50` (RW); the largest zero-filled symbol of
the unstripped build is `crypto/internal/fips140/drbg.memory`, 33,554,432 B, and the next is
`runtime.cgroupScratch` with 69,632 B.

Why no earlier check saw it: `router:size` measures the file, and a zero-filled array is no byte of the file (the
writable segment was 79,776 B there). qemu-user and the PC map 33 MB without a word, so every test under
`qemu-mips-static` passed. With `vm.overcommit_memory=0` the kernel refuses a single mapping it cannot back with
RAM and swap, and the board has less RAM than the array is long.

## 2. What was changed

| File | Change |
| :--- | :--- |
| `internal/statefile/kernrand/` (new) | `Read(p)`: getrandom(2) issued directly with `syscall.Syscall`, flags 0. `kernrand.go` (the loop), `getrandom_linux.go` (the call, the package's only `unsafe`), `getrandom_other.go` (any other target: ENOSYS), `sysnum_linux_{amd64,arm64,arm,mipsx}.go` (318, 278, 384, 4353) |
| `internal/statefile/sys.go` | `systemOps.Random` calls `kernrand.Read`; `crypto/rand` is no longer imported |
| `tools/router/ipktool/memsize.go` (new), `main.go` | `ipktool memsize -in ELF -max-writable B -max-load B -max-sum B`: the PT_LOAD lines (`debug/elf`), each printed, the rule applied |
| `tools/router/memory.sh` (new) | `deps` (the two packages are not linked) and `size NMBD` (the budgets), each with its plants |
| `tools/router/build.sh` | `router:deps` also runs `memory.sh deps`; new step `router:mem` after `router:size` (455 lines) |
| `tools/router/deps.sh` | the reviewed `unsafe` list has one line more: `nmb/internal/statefile/kernrand unsafe` |
| `tools/router/router-only-deps.txt` | 32 lines gone (every `crypto` package, `hash`, `math/big`, `math/rand`, `math/rand/v2`), one new (`nmb/internal/statefile/kernrand`): 41 packages |
| `internal/sandbox/allow_linux_mips.txt` | the comment of `getrandom` names the new caller; the list itself is unchanged |

### 2.1 The random source

- One implementation for every Linux target of the build matrix (amd64, arm64, arm, mips, mipsle); only the call
  number differs, in one constant per architecture, as `internal/sandbox` does it for `seccomp`. Go's frozen
  `syscall` package has `SYS_GETRANDOM` for arm64 only of these, so the number is written out for all of them
  with its kernel source.
- `getrandom(buf, len, 0)`: the kernel's urandom pool, blocking until it was seeded once. This is the call
  `crypto/rand` made (`crypto/internal/sysrand`, `unix.GetRandom(b, 0)`), so the kernel sees the same request as
  before. Never `GRND_NONBLOCK`, never `GRND_INSECURE`.
- EINTR is repeated; a short answer is continued with what is still missing; every other error ends the read with
  that error; an answer of zero, of a negative count or of more bytes than asked is an error (no endless loop, no
  buffer taken as filled).
- **No fallback.** `crypto/rand` read the random device file when the kernel had no `getrandom` (before 3.17);
  `kernrand` returns the error. The router's kernel is 5.10. statefile's callers (`WriteAtomic`, `bindSocket`,
  the folder's temporary names) already return the error of `Ops.Random` and write nothing.
- Why a package of its own and not a function of statefile: the call needs `unsafe`, and `router:deps` reviews
  every package of the router build that imports it (a package with `unsafe` could forge the proof of the seccomp
  filter). `kernrand` is a few small files, imports only `errors`, `fmt`, `syscall`, `unsafe`, and nothing of the
  module; statefile itself stays without `unsafe`.
- The Go runtime takes its own seed from the 16 bytes of `AT_RANDOM` the kernel passes at exec; the traces show
  no `getrandom` but statefile's. `math/big` and `math/rand` left the router build with `crypto/rand`.

### 2.2 Seccomp

In the first round nothing in the filter changed: `getrandom` (4353) is in `allow_linux_mips.txt` since RT-1043b1
and was allowed whatever its arguments were. **Since the round after the independent check (section 8) it has an
argument rule: flags 0 only.** The generated `zallow_linux_mips.go` is unchanged in both rounds. `router:seccomp-trace` and
`router:seccomp-drift` of this round:

- trace: `getrandom(ptr, 8, 0) = 8` after the first seccomp call in the daemon runs, as before;
- scan: the only site with 4353 is `nmb/internal/statefile/kernrand.getrandom` through `syscall.Syscall`, in the
  shipped build and in the one without inlining (before: `internal/syscall/unix.GetRandom`);
- `check`, `runtime`, `justify` (`getrandom 4353 trace`) and `linked` (`getrandom allowed
  nmb/internal/statefile/kernrand.getrandom`) pass; `linked_refused_linux_mips.txt` needed no change (no reviewed
  line lost its function, no new refused call is linked).

The path `crypto/rand` kept for old kernels (`openat` and `read` of the random device) is no longer linked. Both
calls stay allowed for statefile's own files.

**Not shown by anything on the PC:** that the direct call is answered under the filter on the 5.10 mips kernel.
The device test showed `getrandom` through `crypto/rand` working under the filter (the daemon wrote its run
marker with `vm.overcommit_memory=1`); the kernel cannot tell the two callers apart (same number, same three
arguments), but the new binary itself has not run on a mips kernel.

## 3. The two new rules

### 3.1 `router:mem` (`tools/router/memory.sh size`, `ipktool memsize`)

Fails when a writable LOAD segment of `nmbd` needs more than the writable budget, any LOAD segment more than the
segment budget, or all together more than the sum budget. Since section 8 the three numbers are constants of
`tools/router/ipktool/memsize.go` (the defaults of `ipktool memsize`), not of `memory.sh`: the image recipe
applies the same rule. The figures go to `router-sizes.tsv` (`load-writable`,
`load-largest`, `load-sum`).

| Budget | Bytes | Reason |
| :--- | ---: | :--- |
| writable | 262,144 | measured 204,080 B (68,928 B in the file, about 135 KiB zero-filled runtime state); plus 10 %, rounded up to 64 KiB, the way `router:size` sets its budgets. The printing program has 169,908 B on the PC (0x309f4 = 199,156 B in the device test's build), so the daemon's own share is small and the figure follows the runtime, not the product. The budget is 1 % of the board's RAM and 1/128 of the array that caused the fault: a new table of 60 KiB already fails it |
| any segment | 4,784,128 | the stripped file budget of `router:size`: a read-only segment is file content, so one above the file budget is zero-filled or the file rule is broken |
| sum | 5,046,272 | the two together: every byte of a file at its budget mapped, and the writable budget on top; 20 % of the board's 24.9 MB (the read-only part is page cache the kernel can drop, the writable part is not) |

What the rule is not: it is no RSS limit and no promise that the daemon fits. It bounds what exec must map. The
heap, the stacks and the runtime's own mappings come later and are bounded by the profile (`mem_limit_bytes`) and
measured in the guest and on the device.

### 3.2 The deps rule (`tools/router/memory.sh deps`, inside `router:deps`)

`crypto/rand` and `crypto/internal/fips140/drbg` are not in `go list -deps -tags router ./cmd/nmbd`; on a hit it
names the packages that import `crypto/rand`. `router-only-deps.txt` would also show them as new lines, but a
list is extended by a review; this rule cannot be reviewed away without changing the script, and its comment
says what the packages cost.

### 3.3 Planted faults, each seen caught

| Plant | Where | Seen |
| :--- | :--- | :--- |
| a program that calls `crypto/rand.Read` for 16 bytes, built like `nmbd` (the fault itself) | every run of `router:mem` and of `router:deps` (inside the scripts) | refused by `memsize` for its writable segment; both packages found in its `go list -deps`. A script in which either does not happen fails |
| a program that only prints a line | the same | passes both (the plant fails for `crypto/rand`, not for being a Go program) |
| the real `nmbd` with each of the three limits one byte below its own figure | every run of `router:mem` | refused three times |
| the `nmbd` of `595a17f` given to `memory.sh size` | by hand | exit 1: `LOAD segment 2 (writable) needs 33770064 bytes of memory, over the budget 262144` |
| `crypto/rand` put back into `internal/statefile/sys.go` | by hand on a copy of the tree: `memory.sh deps`, `deps.sh`, and `memory.sh size` on the `nmbd` built from it | all three exit 1: both packages named with `nmb/internal/statefile imports crypto/rand`; the list differs; `LOAD segment 2 (writable) needs 33769904 bytes` |
| the three LOAD lines of the device fault as a hand-made ELF file | `TestMemSizeCLI`, `TestMemBudgetCheck` (`tools/router/ipktool`) | the tests' fixed input |
| `kernrand.fill` without the EINTR case; taking a short answer as a full one; accepting a zero count; returning nil for an error | by hand, `go test ./internal/statefile/kernrand` | `TestFillRepeatsInterruptedAndShort`; that and `TestFillErrorAfterPart`; `TestFillImpossibleCount`; `TestFillFailsClosed` and `TestFillErrorAfterPart` fail |
| the amd64 call number 319 instead of 318 | by hand | `TestReadKernel` fails (the other call answers an impossible count) |

## 4. Figures

Measured on the PC, go1.27.4, `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0 -tags router -trimpath
-ldflags='-s -w'`:

| | RT-1043b2 (`595a17f`) | this round |
| :--- | ---: | ---: |
| LOAD 0 (R E) MemSiz | 0x231840 = 2,299,968 | 0x21f964 = 2,226,532 |
| LOAD 1 (R) MemSiz | 0x1b4340 = 1,786,688 | 0x1a7320 = 1,733,408 |
| LOAD 2 (RW) FileSiz | 0x137a0 = 79,776 | 0x10d40 = 68,928 |
| LOAD 2 (RW) MemSiz | 0x2034a50 = 33,770,064 | 0x31d30 = 204,080 |
| sum of MemSiz | 37,856,720 | 4,164,020 |
| stripped file | 4,325,567 | 4,128,959 |
| `xz -9e` | about 1,076,800 | 1,032,900 |
| packages in the router build | 138 | 107 |

For comparison, the program that only prints a line (`fmt.Println`), same flags: LOAD lines 0xd3220, 0xaee20,
RW 0x94c0 in the file and 0x297b4 = 169,908 B as memory.

The largest zero-filled symbols left (`go tool nm -size -sort size` on the unstripped build, type B; 357 symbols,
134,266 B in all):

| Bytes | Symbol |
| ---: | :--- |
| 69,632 | `runtime.cgroupScratch` |
| 18,416 | `runtime.mheap_` |
| 10,428 | `runtime.memstats` |
| 8,032 | `runtime.semtable` |
| 6,744 | `runtime.sched` |
| 4,096 | `runtime.scavengeIndexArray` |
| 4,032 | `runtime.cpuprof` |
| 1,520 | `runtime.agg` |
| 1,248 | `runtime.m0` |
| 1,112 | `runtime.trace` |
| 1,024 | `runtime.zeroVal` |
| 544 | `os/signal.handlers` |

All but the last are the runtime's; the module's own largest data symbol is 72 B (`nmb/internal/routerd.noticeKinds`). The largest initialised data
symbols (type D) are `internal/strconv.pow10Tab` (11,136 B) and `syscall.errors` (9,072 B).
`runtime.cgroupScratch` (68 KiB, the buffer with which the runtime reads the cgroup CPU limit at start) is a
third of the writable segment and cannot be dropped from outside the runtime.

`BUDGET_STRIPPED` and `BUDGET_XZ` of `router:size` were not changed: the file is 196,608 B smaller than the
measurement they were set from, so they are now 16 % and 21 % above the file, not 10 %. Lowering them is a
decision for the orchestrator (section 7).

## 5. What ran where

| What | Where | Result |
| :--- | :--- | :--- |
| `go vet` and `go test -race -count=1 -p 2` of `./internal/statefile/...`, `./internal/sandbox/...`, `./internal/routerd/...`, `./tools/router/ipktool/...`, `./cmd/nmbd/...` (vet also `./tools/router/...`) | PC amd64 | exit 0, every package ok (`internal/routerd` 113 s); `kernrand` again after its `TestMain` was added: ok |
| `go vet -tags router` and `go test -tags router -p 1 -count=1 -exec qemu-mips-static` of the same packages (linux/mips soft-float) | `qemu-mips-static`, user mode | exit 0, every package ok (`internal/routerd` 186 s, `cmd/nmbd` 48 s); `kernrand` and `ipktool` again after their last test changes: ok. `TestReadKernel` there is the real call with number 4353, translated by qemu to the PC's kernel |
| `go vet ./internal/statefile/kernrand` for `GOARCH=arm`, `arm64`, `mipsle` and for `GOOS=darwin` (the file without the call) | PC, cross | exit 0. Its tests were **not run** on arm, arm64 or mipsle |
| `tools/router/build.sh --no-test`: `router:deps` (with `memory.sh deps`), `router:build`, `router:size`, `router:mem`, `router:seccomp-trace`, `router:seccomp-drift`, `router:ipk`, `router:probes`, `router:docs`, `router:recipe`, `router:nokey` | PC, `qemu-mips-static` user mode for the traces; working tree before the commit | exit 0, all eleven steps ok (`router:recipe` 453 s) |
| `tools/analyse.sh gofmt vet staticcheck gosec gocyclo cleancode hermeticcheck shellcheck scriptrules nosec` | PC amd64 | all ten ok at the end. First run: `hermeticcheck` failed (`kernrand` had no `TestMain` calling `host.Main`) and `gosec` failed (three G115 conversions in `memsize_test.go`); both fixed, the two steps and `nosec`, `cleancode`, `gofmt` run again: ok. `vet`, `staticcheck`, `gocyclo`, `shellcheck`, `scriptrules` ran before those two small fixes and were not repeated |
| the planted faults of section 3.3 | PC | each caught as listed |

**Not run in this round:** `router:test` as a whole (every package under `qemu-mips-static`; only the touched
packages and the two that use statefile most were run), every step of `tools/router/build.sh` that needs
`--rootfs` (`router:rootfs`, `router:version`, `router:opkg`, `router:user`, `router:init`, `router:hotplug`,
`router:login`), `router:sign`, `tools/gate.sh`, `tools/router/qemu-selftest.sh`, `analyse.sh govulncheck` and
`gosecvet-module`, the fuzz targets, the tests on arm and arm64, any QEMU system guest, anything on the device.
The first guest or device run of the new binary is open point 2.

## 6. Proposed text for shared files (not edited here)

`CHANGELOG.md`, under Unreleased, Fixed:

> - Router build (RT-1043b2a): `nmbd` did not start on the TL-WR1043ND v1. The Go standard library's random
>   number package brings 32 MiB of zero-filled memory with it, more than the router has; the kernel refused to
>   start the program. The daemon now asks the kernel for random bytes itself (`getrandom`), and the build fails
>   when the memory a router program needs at start goes over its budget (`router:mem`) or when that package is
>   linked again.

`docs/DEVELOPMENT.md`, the row of `tools/router/build.sh`, after "size budget,":

> the memory budget of the program's LOAD segments (`router:mem`: a 32 MiB board with `vm.overcommit_memory=0`
> does not start a program whose zero-filled memory is larger than its RAM; `crypto/rand` and
> `crypto/internal/fips140/drbg` are refused by name),

`go.mod`, `docs/DEPENDENCIES.md`, the F-04 contracts, `spec/`: no change needed (no new module; the `Ops`
interface and every behaviour a contract or a vector describes are as they were; the temporary name still has
16 hexadecimal digits of kernel randomness).

## 7. Open, for the orchestrator

1. **RSS against the limit, on the device.** With `vm.overcommit_memory=1` the old binary's daemon had an RSS of
   about 4.8 MB under its filter. The router profile sets `mem_limit_bytes` to 5 MiB (5,242,880), and the board
   has about 8 MB available when idle. So the daemon without any measurement module is at 92 % of its own soft
   limit and takes more than half of what the board has free; brief RT-1043 3.3 budgets 6 MB RSS after 5
   minutes. The limit was not changed here. To decide: what the 4.8 MB is made of on the device (text pages of a
   4.1 MB program that are resident, against Go heap; `nmbd --status` gives `rss_kb`, `go_sys_kb`,
   `go_heap_kb`), whether the limit and the 6 MB budget still fit a daemon that has to grow, and whether the new
   binary (73 kB less text, 53 kB less read-only data, no DRBG) moves the figure. `GOMEMLIMIT` counts the
   runtime's own memory, not resident text.
2. (Answered by the device run of section 8.1.) **The new binary has not run on any mips kernel.** The device test used the old one with overcommit switched
   on. Wanted from the next device or guest step: `nmbd --version` and the daemon with `vm.overcommit_memory=0`,
   and the run marker written (that is `getrandom` under the filter through the new caller).
3. **Later packages that want random bytes on the router.** `internal/identity` documents `crypto/rand.Reader`
   as its source and briefs M-06, M-07 and C-05 name `crypto/rand`; none is in the router build today. The day
   one is, `router:deps` fails by name. `kernrand` then has to move out of statefile's folder (it is a leaf
   package and can be `internal/kernrand`) or get an `io.Reader` face; that is a contract question, not decided
   here. Anything that links TLS or signatures in the router build brings the same 32 MiB with it: with
   go1.27.4 the router cannot link `crypto/rand` at all unless the toolchain's array gets smaller.
4. **The other four targets** link `crypto/rand` nowhere in `nmbd` today either (the full build has no `crypto`
   package). The 32 MiB array is harmless on a box with 1 GB, but `router:mem` exists only for the router build;
   a memory rule for the small ARM targets would be a new gate step.
5. `BUDGET_STRIPPED` / `BUDGET_XZ` could be lowered to the new measurement plus 10 % (4,587,520 / 1,179,648);
   left as they are.
6. `vm.overcommit_memory` on the image stays 0 (the kernel's default); nothing in this round asks to change it,
   and the fix does not depend on it.

## 8. Round after the independent check (2026-11-21, on `0e56c67`)

The check passed with three minors and one observation. All four are closed here.

### 8.1 Device facts (measured by the orchestrator on the owner's router, binary of `0e56c67`)

`vm.overcommit_memory=0` (the default, unchanged). `nmbd --version`: exit 0. The daemon is up under the real
seccomp filter, with its run files and its control socket made; the restart reasons clean/unknown and the
`starts`/`unclean` counts are correct. `VmRSS` 4,636 kB, reported as `RssAnon` 732 + `RssShmem` 3,916 (the binary
lay in tmpfs for the test) + `RssFile` 4 (the three parts as given add up to 4,652).

What this answers: open point 2 of section 7 (the new binary starts on the mips kernel without the overcommit
switch, and the direct `getrandom` is answered under the filter: the run files have a temporary name each). That
run was made with the filter of `0e56c67`, which allowed `getrandom` with any flags; **the filter with the
flags rule (8.2) has not run on a mips kernel.**

What it says about open point 1: of the 4.6 MB only 732 kB are anonymous memory, which is what the 5 MiB soft
limit (`GOMEMLIMIT` counts the runtime's memory, not mapped file pages) bears on; 3.9 MB are the program's own
pages, counted as shared memory because the file lay in tmpfs. From the image's squashfs the same pages are file
pages the kernel can drop; in tmpfs they are the file itself and cannot be dropped. So the figure of the test
overstates what the installed daemon pins, by an amount only a run from the image can give. The limit was not changed.

### 8.2 m1: getrandom's flags

- `kernrand.fill` hands the flags to the call through its seam (`kernelCall`), and the fake kernel of the tests
  records them: `TestFillAsksWithFlagsZero` wants 0 on every call, with the number written out in the test.
  Seen failing with `flagsBlocking` set to 1 and to 4.
- The filter: `exactRule(sysGetrandom, 2, 0)` in `internal/sandbox/seccomp_linux_mips.go`, the same kind of rule
  as `unshare` and `socket` (it was cheap: the rule format takes the value 0, `deny` is then every bit). The name
  stays in `allow_linux_mips.txt` like the two other ruled calls (the traced list; the rule decides first), its
  comment says "ONLY with the flags value 0"; `zallow_linux_mips.go` is unchanged. In
  `consts_linux_mips_test.go` the name moved from `statefileCalls` to `ruledCalls`; new `TestMipsGetrandomRule`
  (the router's generated program: flags 0 allowed, 1 to 8, the high bit, all ones and a value in the upper half
  refused, the other arguments all ones; the number pinned against the kernel table). Seen failing with the rule
  line removed. `TestRealKernel` (amd64, a real kernel) has the same rule in its filter: `getrandom` with flags
  1, 2, 4, 7 gives EPERM there, with 0 it fills 8 bytes.
- What the daemon does with EPERM from a refused form: `kernrand` returns it, statefile answers `io`, nothing is
  written (8.3).

### 8.3 m2: the callers of `Ops.Random`

`failOps.Random` (statefile's tests) can now fail like any other operation (`failOp: "random"`). New
`internal/statefile/random_test.go`: `TestWriteAtomicRandomFails` (ENOSYS, EPERM, EAGAIN; over an existing file
and for a new one: reason `io`, the cause in the error, no create, write or rename call, the folder's names and
the old file's content as before) and `TestListenUnixRandomFails` (no listener, reason `io`, no rename, the folder
as before, the socket of an earlier call still the same inode). Seen failing with the error checks of
`write.go` and `folder.go` replaced by `_ =`.

### 8.4 m3: `memory.sh` and the build target

`tools/router/memory.sh` exports `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0` itself, whatever the
caller's environment says, and checks with `go env` that this is the target in force. New plant in `deps`, on
every run: a module whose only `crypto/rand` import is in `rand_mips.go` must be found, and must not be among
the packages of its amd64 build. By hand: a file `internal/statefile/planted_mips.go` importing `crypto/rand`
on a copy of the tree, the script called with no target in the environment: the new script exits 1 and names
statefile; the script of `0e56c67` on the same copy exits 0 (the fault the check found).
`tools/router/deps.sh` had the same weakness when called alone (its two lists were then the PC's); it now sets
the same target in the same way. Under `build.sh` nothing changes: that is the target `build.sh` exports.

### 8.5 Observation: the image recipe asks about the package it builds from

- `ipktool memsize` takes `-ipk PACKAGE` in place of `-in ELF`: it reads `usr/sbin/nmbd` out of the package's
  data archive (bounded reads, the program exactly once, a regular file) and applies the rule to it. Without
  budget flags the rule is the router's budget, now three constants of `memsize.go` with their reasons;
  `memory.sh` no longer holds numbers and takes them from the tool's `budget` line for `router-sizes.tsv`.
- `tools/router/imagebuilder.sh` `verify_inputs`: after the signature and the manifest check,
  `"$IPKTOOL" memsize -ipk "$ipk"` on the staged copy (the one that is built from and hash-compared again when
  copied into the build tree); a refusal ends the run with exit 1 before anything is unpacked. A package made
  before `router:mem` existed therefore cannot reach an image, whoever signed it (412 lines).
- `tools/router/imagebuilder-selftest.sh`: the package of the cases is no longer the text "package body" but a
  real package made by `ipktool build` from the tree's package files with a small mips program in it
  (`fake_ipks` in `imagebuilder-fakes.sh`; a second one holds a program that calls `crypto/rand`). New cases
  `nmbd-over-memory-budget` (refused with the recipe's reason, nothing left behind) and
  `nmbd-over-memory-budget-names-the-segment`; new planted recipe `no-memsize` (the memsize line deleted: the
  fault package is accepted, and the case sees it). Files: cases 435 lines, fakes 275, self-test 407.
- Not done: the nmbd inside the built image's root file system is not read back. The recipe already ties the
  image to the checked package (the copied package's SHA-256, the version in the image's manifest), and the
  fake make of the self-test builds no root file system with an nmbd in it.

### 8.6 What ran where in this round

| What | Where | Result |
| :--- | :--- | :--- |
| `go vet` and `go test -race -count=1 -p 1` of `./internal/statefile/...`, `./internal/sandbox/...`, `./tools/router/ipktool/...`, `./internal/routerd/...`, `./cmd/nmbd/...` | PC amd64 | exit 0, every package ok (`internal/routerd` 115 s). `TestRealKernel` there installs a filter with the `getrandom` rule on the PC's kernel |
| `go vet -tags router` and `go test -tags router -p 1 -count=1 -exec qemu-mips-static` of the same packages | `qemu-mips-static`, user mode | exit 0, every package ok (`internal/routerd` 171 s, `cmd/nmbd` 56 s); `ipktool` again after its last test change: ok |
| `tools/router/build.sh --no-test` at `42eaea4` (the notes not yet committed): `router:deps`, `build`, `size`, `mem`, `seccomp-trace`, `seccomp-drift`, `ipk`, `probes`, `docs`, `recipe`, `nokey` | PC, `qemu-mips-static` user mode for the traces | exit 0, all eleven ok (`router:recipe` 432 s). Drift: `getrandom 4353 trace`, `linked`: allowed, site `nmb/internal/statefile/kernrand.getrandom`. Figures: stripped 4,128,959 B, `xz` 1,032,736 B, writable segment 204,080 B, largest segment 2,226,572 B (40 B more text than section 4), sum 4,164,060 B |
| `tools/router/imagebuilder-selftest.sh` alone, before that | PC, fakes only | exit 0, 123 PASS lines, among them `nmbd-over-memory-budget`, `nmbd-over-memory-budget-names-the-segment`, `plant-no-memsize-caught` |
| `tools/router/memory.sh deps` and `tools/router/deps.sh` with no `GOOS`/`GOARCH`/`GOMIPS` in the environment | PC | exit 0 both; with the planted mips-only import (8.4) `memory.sh deps` exits 1 |
| `tools/analyse.sh gofmt vet staticcheck gosec gocyclo cleancode hermeticcheck shellcheck scriptrules nosec` | PC amd64 | nine ok, `hermeticcheck` failed once (a machine path as test data in `memsize_test.go`); fixed, then `hermeticcheck gofmt gosec nosec cleancode` again: ok. `vet`, `staticcheck`, `gocyclo`, `shellcheck`, `scriptrules` were not repeated after that one-line test change |
| the planted faults named in 8.2 to 8.5 | PC, by hand or inside the scripts | each caught |

**Not run in this round:** `router:test` as a whole, every `--rootfs` step of `build.sh` (`router:rootfs`,
`version`, `opkg`, `user`, `init`, `hotplug`, `login`), `router:sign`, `tools/gate.sh`,
`tools/router/qemu-selftest.sh`, `key-login-selftest.sh`, `analyse.sh govulncheck` and `gosecvet-module`, the fuzz
targets, the tests on arm, arm64 and mipsle, the real `imagebuilder.sh` with a real ImageBuilder archive (only
its self-test with the fake make), any QEMU system guest, anything on the router by this agent.

### 8.7 Open after this round

1. As section 7, point 1 (RSS against the limit), now with the device's split (8.1): wanted is the same reading
   with the daemon started from the image's squashfs, not from tmpfs.
2. The filter with the `getrandom` flags rule has not run on a mips kernel (8.1). The rule reads the third
   argument's low half at the offset of the big-endian layout, like the two rules the device has already shown
   working; the first device run of this binary should show the run files written.
3. Points 3 to 6 of section 7 stand.

## 9. Micro-round after the recheck (2026-11-21, on `f2cb873`): n1, one program under one spelling

The recheck found that `ipktool memsize -ipk` measured the member named exactly `./usr/sbin/nmbd` (or the bare
spelling) and read past everything else: a package with the good program first and a 33 MB one second under
another spelling of the path, behind a second data archive under another spelling, or in a second gzip stream of
the data archive, exited 0.

**Is there a strict-name rule to reuse?** No. `ipktool check` compares the package's name, size and SHA-256 with
the manifest and never opens the archive; `verify_inputs` of `imagebuilder.sh` uses `verify`, `check` and
`memsize` only; `tools/router/probes.sh` lists the package with `tar` in shell and compares the listing with
`package-files.txt` (a rule on the package `build.sh` just made, not on an input). The only name rule in Go is
the writer's (`checkDataPath`: absolute and clean, written as `./` plus the path). The reader's rule is its
mirror and is written once, in `memsize.go`:

- `memberPath`: every member name, in the package and in its data archive, must be `./` and a clean relative
  path (a folder with one `/` at its end). Refused by name: an absolute name, a `..` or `.` segment, an empty
  segment (`//`), a name without `./`. So the bare spelling `usr/sbin/nmbd`, which the first version accepted,
  is refused too: `ipktool build` never writes it.
- `strictEntry`: the wanted member exactly once and a regular file (as before); a member that is a folder on the
  way to it must be a folder (a link `./usr/sbin -> ../opt` is refused, also with a good program beside it).
- `nothingAfter`: the gzip reader takes one stream (`Multistream(false)`); behind the tar end mark only zero
  bytes; behind the gzip stream no byte. A second stream, bytes after the package, a second archive behind the
  end mark in the same stream: refused.

Tests (`tools/router/ipktool/memsize_strict_test.go`, archives written by the test's own raw tar writer):
`TestProgramOfIpkOneProgramOneSpelling`, a table of 21 refused packages with the reason of each, the six of the
recheck first (`./usr/sbin/./nmbd`, `.//usr/sbin/nmbd`, `./usr/sbin/../sbin/nmbd`, `/usr/sbin/nmbd`,
`.//data.tar.gz`, the second gzip stream), and the good package that must still pass;
`TestMemSizeOfPackageRefusesAliases`, the command's exit code 1 for the six and 0 for the good package and for
the one `ipktool build` makes. The refusals of section 8.5 stand (`TestMemSizeOfPackage`). Go's tar writer cannot
write a regular file whose name ends in `/`, so that form has no case; `memberPath` refuses it (the cleaned
name differs).

Seen failing: with the reader of `f2cb873` put back, 19 lines of the two tests report an accepted package; without
`Multistream(false)` and without `nothingAfter` the stream cases fail; without the folder rule the link case with
the good program beside it is accepted.

The checker's own 22 packages (made by its generator, read only): `h0-good` exits 0, every other exits 1 with a
named reason (the four aliases, `h2e`, `h3`, `h7`, `h7b`: the member name; `h10`: bytes follow the gzip stream;
`h4d`: not a folder; the rest as before).

What ran: `go vet` and `go test -race -count=1` of `./tools/router/ipktool` on amd64: ok; the same package under
`qemu-mips-static` (`-tags router`): ok; `tools/router/imagebuilder-selftest.sh`: exit 0, 123 PASS lines (the
packages `ipktool build` makes pass the strict reader, the fault package is still refused for its segment);
`tools/analyse.sh gofmt vet staticcheck gosec cleancode hermeticcheck nosec`: ok after one fix (`cleancode`: a
test function of 53 lines, split). **Not run:** `tools/router/build.sh`, everything section 8.6 lists as not run.

Limit of the rule, stated: it is a rule for packages `ipktool build` made. A package from OpenWrt's own
`ipkg-build` may carry a `./` member or other spellings and would be refused here; the image recipe takes the
nmbd package from `ipktool build` only.

## 10. Second micro-round (2026-11-21, on `9047499`): n1b, only the writer's bytes

The checker found, and confirmed with the image's own opkg, a member of the data archive whose header has no
ustar magic but a filled prefix field (name `./nmbd`, prefix `./usr/sbin`, the 33 MB program as its content)
behind a good `./usr/sbin/nmbd`. Go's tar reader does not join the prefix of such a header, so the rule of
section 9 saw a harmless `./nmbd` and exited 0; opkg 22.03.7 joins prefix and name and installs the bad program
over nmbd. The class: two readers of one header see two files, and the difference lies in bytes one of them
skips. Rules on what Go's reader reports cannot close it.

**Chosen: canonical re-serialisation**, the stronger of the two forms offered, because the writer makes it
cheap: `tarGz` was one deterministic function of (files, time, with folders or not). It is now split into
`tarOf` (the tar stream) and its compression, and the reader (`strictEntry` in `memsize.go`, replacing the
`strictEntry` and `nothingAfter` of section 9) does this for the package and again for its data archive:

1. `oneGzipStream`: one gzip stream, nothing behind it (as before).
2. `readMembers`: Go's reader lists the members. Refused by name, to give the refusal a reason: a member that
   is neither a regular file nor a folder (links, sparse, contiguous, anything else), a header whose format Go
   does not call GNU (v7 without magic, ustar, star, PAX, and a GNU magic with a filled prefix, which Go calls
   unknown), a PAX record, a name that is not `./` and a clean relative path (as section 9, so the root member
   `./` is refused: documented, the writer never writes it), a regular file with a mode other than 0644 and
   0755 (the two the writer gives), a path twice.
3. The files read are written again with `tarOf` (the time of the first member, the folders made from the
   files' paths as the writer makes them), and the result must be **byte for byte the decompressed archive that
   was read**. If it is, the archive is the writer's own form of these files: no field is filled that the writer
   leaves empty (prefix, device numbers, other owner or names), no member exists that Go did not report, nothing
   lies behind the end mark, and a reader that looks at other bytes than Go does finds only what the writer
   put there. The error names the offset of the first other byte.
4. Then the wanted file: there, and no regular file on the way to it.

Why not the list of raw-header checks (prefix zero, magic and version exact): it is a list of the differences
somebody has thought of; the comparison needs no list. The compressed bytes are not compared (they depend on the
gzip writer of the toolchain that built the package, not on what a reader extracts); gzip's own header fields
are not part of what opkg unpacks.

What it costs: the reader accepts **only packages of `ipktool build` of this writer**. A package of OpenWrt's
`ipkg-build`, of GNU tar, or of Python's `tarfile` is refused, however harmless (ustar magic, a `./` member,
record padding). A change of `tarOf` (or of Go's tar writer in a new toolchain) makes packages built before it
unreadable for the recipe: they are then rebuilt, which is the same rule the memory budget already imposes.

Tests (`tools/router/ipktool/memsize_strict_test.go`, rewritten: every hostile package is the writer's own
archive of a good program with one more member before the end mark, so only that member decides; headers no
writer produces are written field by field):

- `spellingCases` (18, section 9's, the six of n1 first), `headerCases` (13: v7 header with prefix, the same
  with type NUL, star header with prefix, ustar header with prefix, GNU magic with prefix, the data archive
  behind a prefix in the outer archive, a ustar-format member, a PAX-format member, a PAX `path` record that
  renames the next member to the program, a GNU long name that does the same, a GNU sparse member, a contiguous
  member, the root `./`), `writerOnlyCases` (9 archives a tar reader has no complaint about and with one program
  only: another user name, owner, time or device number in a header, the folders missing, a folder too many,
  record padding and a second archive behind the end mark, a setuid mode).
- `TestProgramOfIpkOnlyTheWritersBytes`: all 40 refused with their reason; the writer's own package passes and
  gives the good program, also with a second file written the writer's way.
- `TestMemSizeOfPackageRefusesOtherBytes`: the command exits 1 with a reason for the six of n1 and the 13 header
  cases, 0 for the writer's own package and for the one `ipktool build` makes.

Seen failing: without the comparison the eight `writerOnlyCases` that it alone refuses are accepted; without
the format rule every header case is still refused (by the comparison, the name rule or the repeated path);
without both, the v7 cases, the ustar and the PAX member are accepted (the hole of the recheck, reproduced in a
writer-made surrounding).

The checker's packages (read only, 47 files: 22 of `b2averify/r2`, 25 of `b2averify/r3/h2`): **every one exits
1, none exits 0.** That is right also for its "good" ones (`h0-good`, `k00-good-raw`): they come from Python's
`tarfile`, not from `ipktool build`. `k08c-v7-prefix-dotname.ipk` exits 1, already at its outer archive
(`the header of "./debian-binary" is not in the GNU format`); that the v7 member itself is refused inside a
writer-made package is the test's first header case. Packages that exit 0: the one `tools/router/build.sh` made
(`build/router-mips_24kc/nmbd_*.ipk`), the self-test's plain package and the tests' writer-made ones. The opkg
run of the checker was not repeated here.

What ran: `go vet`, `go test -race -count=1` of `./tools/router/ipktool` on amd64 and the same package under
`qemu-mips-static`: ok; `tools/analyse.sh gofmt vet staticcheck gosec cleancode hermeticcheck nosec`: ok after one
fix (`hermeticcheck`: a package-level `time.Unix` in the test file, made a function); and

`tools/router/build.sh --no-test` (`NMB_GATE_JOBS=1`) at the code commit of this round: exit 0, all eleven steps ok
(`router:deps`, `build`, `size`, `mem`, `seccomp-trace`, `seccomp-drift`, `ipk`, `probes`, `docs`, `recipe`
376 s, `nokey`). `router:recipe` is the image recipe's self-test: 123 PASS lines, among them
`nmbd-over-memory-budget`, `nmbd-over-memory-budget-names-the-segment` and `plant-no-memsize-caught`, so the
packages `ipktool build` makes there pass the new reader and the fault package is still refused for its
segment. The package that run built (`build/router-mips_24kc/nmbd_*.ipk`) given to `ipktool memsize -ipk`:
exit 0.

**Not run:** everything section 8.6 lists as not run. Open points: as section 8.7.
