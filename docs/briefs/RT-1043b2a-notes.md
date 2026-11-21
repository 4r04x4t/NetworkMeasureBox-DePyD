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

Nothing in the filter changed and nothing had to: `getrandom` (4353) is in `allow_linux_mips.txt` since RT-1043b1
and is allowed whatever its arguments are (no argument rule; `TestMipsStatefileCallsAllowed` keeps it in the
reviewed names). The generated `zallow_linux_mips.go` is unchanged. `router:seccomp-trace` and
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

Fails when a writable LOAD segment of `nmbd` needs more than `BUDGET_WRITABLE`, any LOAD segment more than
`BUDGET_LOAD`, or all together more than `BUDGET_SUM`. The figures go to `router-sizes.tsv` (`load-writable`,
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
2. **The new binary has not run on any mips kernel.** The device test used the old one with overcommit switched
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
