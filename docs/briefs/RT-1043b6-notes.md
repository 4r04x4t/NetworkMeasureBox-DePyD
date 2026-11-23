# Notes RT-1043b6: memory per status call of the router daemon

Implementer round of `docs/briefs/RT-1043b6.md` (written first, same branch) on `pkg/RT-1043b6` from int/2
`8c3c565`. Nothing ran on the router. Measurements in the test bed on the PC: amd64 natively, linux/mips
softfloat under `qemu-mips-static` (user mode). Profiles and raw tables in the session scratch folder (not
kept).

## 1. Answer

**No leak.** The heap after a forced GC is constant in the number of status calls, on both architectures and
with and without the 5 MiB soft limit (section 2). The RssAnon growth seen on the device is the Go heap filling
up to its GC goal between collections: at GOGC 50 the runtime's **minimum** heap goal is 4 MiB x 50/100 =
**2 MiB**, so with a live heap of about 0.25 MiB nothing forces a collection by size until some 1.5-1.9 MiB
are allocated; pages once touched stay resident until the scavenger returns them. On the device that showed
as 728 -> 1,896 kB, then down to 1,416 kB at minute 10 (a GC and the scavenger).

The guest hour (section 6) shows the same curve as the device and then a plateau: RssAnon 1,080 kB at minute 1,
1,960 kB at minute 9, 1,496 kB at minute 10, then 1,588-1,660 kB from minute 21 to 60 (1,660 kB flat for the last
23 minutes), every call answered, one PID. The record's `go_heap_kb` shows why: it rises 257 -> 742 kB in the
first 5 minutes (the first cycle after the start, whose goal was set by the start's larger heap), then falls to
109 kB and from there swings between 107-137 kB (after a GC) and 225-247 kB (before one), a GC about every 2
minutes (the runtime's forced GC) at the measured allocation rate. In steady state the heap never comes near the
2 MiB floor; the ramp of the first 10 minutes is pages touched by the first cycle, returned by the scavenger.

The "about 110 kB per call" is about 110 kB **per minute**, and most of it is not the call: the daemon's own
loop allocates **7.6 kB per tick on mips** (9.4 kB on amd64), i.e. about **91 kB a minute** with no client at
all (profile: `ReadMemory`'s 8 KiB+1 read buffer for `/proc/self/status` at every publish, `strictjson.Check`
in `status.encodeMembers`, the record's encode). A status call adds 10.3 kB (before the fix below) or 6.1 kB
(after) on mips. The no-call run on the device started at 1,424 kB, already near the plateau, hence its
small +172 kB. The b3 guest hour (+172 kB VmRSS, first figure at 5 minutes) is the same plateau reached
earlier.

## 2. Figures (B6-R3)

`TestStatusCallsLeaveNoHeap`: the real daemon (`runBody`) in the bed, loop idle (a hand-fired ticker never
fired), GOMAXPROCS 1, GOGC 50; a raw client (dial, one frame, one answer line, close). N cumulative.
Columns without a GC first, then after two `runtime.GC()` (bytes).

mips softfloat, qemu-mips-static, after the fix, no memory limit:

| N | HeapAlloc | HeapInuse | HeapSys | HeapReleased | StackSys | Sys | NumGC | after GC: HeapAlloc | HeapInuse |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 0 | | | | | | | | 222,592 | |
| 1 | 243,752 | 704,512 | 3,833,856 | 2,998,272 | 360,448 | 5,320,704 | 2 | 226,752 | 688,128 |
| 10 | 299,632 | 737,280 | 3,833,856 | 3,014,656 | 360,448 | 5,320,704 | 4 | 227,432 | 704,512 |
| 100 | 838,016 | 1,269,760 | 3,833,856 | 2,564,096 | 360,448 | 5,582,848 | 6 | 227,432 | 712,704 |
| 1000 | 1,363,744 | 1,818,624 | 3,833,856 | 1,048,576 | 360,448 | 5,586,944 | 11 | 227,552 | 720,896 |
| 1100 | 904,728 | 1,351,680 | 3,833,856 | 2,482,176 | 360,448 | 5,586,944 | 13 | 227,552 | 720,896 |

- mips before the fix: after GC 223,536 B at N = 100, 227,480 B at 1,100; with the 5 MiB limit 227,632 B at
  both. After the fix with the limit: 228,336 B at both.
- amd64 after the fix: after GC 351,584 B at N = 100, 351,696 B at 1,100 (no limit); 347,448 B at both (5 MiB
  limit: this test process is above the limit, so the GC runs at nearly every call, 2,631 GCs in 1,100 calls).
- Growth of the heap after GC from N = 100 to N = 1,100: at most +3.9 kB (mips, before), 0.1 kB elsewhere;
  that is noise of a few objects, not a function of N (100 to 1,000 to 1,100 is flat). HeapSys does not
  grow with N: the calls map no new heap.
- Without a GC, HeapAlloc swings up to 1.36-1.57 MB on mips: the heap growing to its goal.
- The rule's power: with the server keeping each ended connection (a mutation of `release`), the test fails:
  413,976 B after 100 calls, 963,080 B after 1,100.
- It also caught a leak of its own harness: a first version made one `tier.RealDeadline` per call (a goroutine
  and two contexts each until the test ends). Run alone on mips it passed; in the whole package under
  qemu-mips it failed (334 kB -> 1,251 kB, StackSys 0.43 -> 2.7 MB). The bed now has one real deadline and
  a `context.AfterFunc` per call that is stopped at the call's end; the whole package then passes on mips
  (after GC 235,488 B at N = 100, 235,552 B at 1,100).

Allocation per status call (`TestStatusCallAllocBound`, heap profile at rate 1, stacks with a frame of
`internal/ipc` or `internal/status`; the raw client uses neither):

| | server B/call | objects | whole process B/call |
| :--- | ---: | ---: | ---: |
| amd64 before | 12,916 | 122 | 13,579 |
| amd64 after | 8,630 | 118 | 9,293 |
| mips before | 10,306 | 120 | 10,874 |
| mips after | 6,098 | 116 | 6,665 |

Where it went on amd64 before (pprof alloc_space, 1,100 calls): `bufio.NewReaderSize` of `newFrameReader`
4.1 kB (31 %), `decodeRequest` (strictjson: Check, a member map, a decode per member) 2.5 kB,
`status.encodeRecord` 2.1 kB, the answer frame's `Marshal` 1.2 kB (encoding/json re-checks and copies the
raw result), the connection's contexts and timers about 1 kB, accept and `Getsockname` about 0.5 kB.
With the 5 MiB limit and a GC at every call, sync.Pool caches inside encoding/json are emptied each time and
the same call costs 20.8 kB on amd64.

## 3. Fix (B6-R2)

`internal/ipc`: the server keeps the frame readers of ended connections in a `sync.Pool` (`readerPool` in
`frame.go`) and a connection takes one at the start of `serve` (no longer in `newConn`, so a connection over
the cap, answered busy, takes none). A reader is `Reset` onto its new connection (no byte of the earlier one
is read: `TestPooledReaderReadsOnlyItsConnection`, which fails without the `Reset`), and a reader whose line
buffer grew past its 4 KiB read buffer drops it before it is pooled (`TestPooledReaderDropsLargeBuffer`;
round 2, m1: the cap was 64 KiB, so a burst of 32 large frames could keep about 2.2 MiB reachable; now at most
32 x 8 KiB). Request args are copies (encoding/json copies a `RawMessage`), never slices of the reader's
buffer, and nothing reads a reader after `serve` returns. sync.Pool moves its items to a victim cache at a GC
and drops them at the next, so an unused reader stays reachable through two collections at most; at one call
a minute and a forced GC every 2 minutes a reader usually survives to the next call.

Round 2 (M1 of the check, which found that no test guarded the copy of the args): two tests of the
checker, adopted under these names in `internal/ipc/pool_test.go`:

- `TestStreamArgsOutliveTheirReader`: three stream handlers hold their args after their clients closed and
  their readers went back to the pool; 200 shorter frames (checked in the test: a shorter frame overwrites a
  pooled line buffer in place) go through the pooled readers; the args must be unchanged. One P.
- `TestPooledReadersNoCrossTalk`: 8 concurrent clients x 60 connections, pipelined, byte by byte, frames
  then a partial frame, an oversized line, a partial frame only; every answer must carry its own id and
  token and nothing of a partial or refused frame.

Plants, each against `go test ./internal/ipc/` alone (`-count=2`):

| Plant | Result | Caught by |
| :--- | :--- | :--- |
| alias-args (`decodeRequest` returns args as a slice of the line) | exit 1 (also with `-race -count=3`) | TestStreamArgsOutliveTheirReader: args read back as the churn frame's bytes |
| double-put (the reader put back twice) | exit 1, panic (nil reader in `frameReader.next` from `conn.serve`) | TestPooledReadersNoCrossTalk (alone, `-run`) |
| early-put (the reader put back right after each frame) | exit 1 | TestPooledReadersNoCrossTalk (pipelined frames lost) |
| no Reset in `get` | exit 1, panic | the pooled-reader tests |
| no cap / the old 64 KiB cap | exit 1 | TestPooledReaderDropsLargeBuffer |

Bound: `serverBytesPerCall` = 10 KiB, measured 8,630 B (amd64) and 6,098 B (mips); before the fix 12,916 B
and 10,306 B, so the test failed on both before (checked). Skipped under the race detector (sync.Pool drops
items on purpose there; the same rule as internal/redact).

Not changed (proposals, outside this package's narrow scope):

- `ReadMemory` allocates an 8 KiB+1 buffer per read of `/proc/self/status` and a statm buffer, at every
  publish: the largest part of the loop's 91 kB a minute. A buffer owned by the daemon (or a 2 KiB first try)
  would take most of it away.
- `decodeRequest` decodes through strictjson's member map: 2.5 kB for a 46-byte frame.
- The answer frame could be written around the already encoded result instead of re-marshalling it.
None is needed for the bound of section 4.

## 4. Steady-state bound and the limits

- Heap goal at GOGC 50: max(1.5 x live, 2 MiB). Live heap after GC in the bed: 0.22-0.23 MB (mips) including
  the bed itself, so the goal is the 2 MiB floor; the heap peaks at about the goal plus what is allocated
  while a GC runs (one tick's few kB).
- Resident: the scavenger keeps about 10 % over the goal: about **2.2 MiB of heap pages**, plus stacks
  (0.36-0.46 MB StackSys in the bed) and runtime metadata. RssAnon also holds the binary's data/bss and what
  the start left (the scrubber build: VmHWM 5,996 kB on the device is the start, not the calls).
- **5 MiB soft limit:** the steady state (heap about 2.2 MiB + stacks + metadata, roughly 3-3.5 MiB of Go
  memory) stays below it; if the daemon gets there, the GC runs more often and the heap after GC is still
  flat (the limit case of section 2). Safe.
- **9 MiB data limit:** VmData is mapped address space; the calls map nothing new (HeapSys constant in N).
  The b3 guest measured 5,720 kB VmData for the running daemon; the calls do not move it. Safe.

## 5. Guest step (B6-R4)

`qemu-system.sh --daemon-steps --status-hour` runs start .. status and then `system:status-hour`: 60 rounds of
60 s; in each the daemon's RssAnon, VmRSS, VmHWM and PID, then `nmbd --status --json` (its exit code and the
record's `go_heap_kb`). Rules (`qemu-daemon.sh` `step_status_hour`):

- every call exit 0; one PID throughout; every RssAnon present;
- highest RssAnon <= first + **2,304 kB** (`SH_GROWTH_KB`): the heap may fill to the 2 MiB minimum goal before
  a GC must run, and the scavenger keeps 10 % over it;
- highest RssAnon of rounds 41-60 <= highest of rounds 21-40 + **256 kB** (`SH_FLAT_KB`): each 20-minute window
  holds at least one collection (the runtime forces one every 2 minutes; the device fell after 10), so both
  are peaks of the same saw tooth; a leak of more than about 12.8 kB a call (256 kB over 20 calls) raises the
  second peak past the margin. Plain heap-goal growth does not.

**Power of the step:** its rules catch only a leak over about 12.8 kB per call (or a jump of more than 2,304
kB); a smaller leak passes. The leak proof is the unit test B6-R1 (`TestStatusCallsLeaveNoHeap`, 64 KiB over
1,000 calls: about 65 B a call). The step shows the real device-like curve and catches a gross leak, nothing
finer. The step prints this line itself. A saw tooth slower than one collection in 20 rounds would fail the
second rule without a leak (the guest showed one every 2 minutes).

Self-test: `daemon-shour-ok` and the planted faults shour-rc, shour-leak (20 kB a round), shour-pid,
shour-burst (+3 MB once), shour-none (a missing figure), shour-ramp (14 kB a round from round 41: a leak that
starts late), each FAILED; two runs the step must pass: shour-saw25-ok (a 25-round saw tooth, out of step with
the windows) and shour-leak12-ok (a 12 kB a call leak: below the step's power, passed on purpose so the limit
is pinned); plus the two usage refusals.

## 6. What ran

| What | Where | Result |
| :--- | :--- | :--- |
| `go test -p 1 ./...` (GOMAXPROCS 2, nice) | amd64 | exit 0 (at `a85783f`'s tree) |
| `TestStatusCall*` alone, before and after the fix | amd64; mips under qemu-mips-static | figures of sections 2 and 3; the bound fails before the fix on both |
| the whole `internal/routerd` and `internal/ipc` test binaries | mips under qemu-mips-static | exit 0 (after `632c007`) |
| `go vet` | linux amd64, arm64, arm v7, mips and mipsle softfloat; mips with `-tags router` | exit 0 |
| `tools/analyse.sh` | amd64 | gofmt, vet, staticcheck, gosec, gocyclo, hermeticcheck, shellcheck, nosec, gosecvet-module ok. Failed as on the base `8c3c565` (checked by stash): cleancode (`uplink-cases.sh` 524 and `wifi-cases.sh` 1,025 lines; `qemu-selftest.sh` kept at 500), scriptrules (`uplink-selftest.sh`, `wifi-fakes.sh`, `wifi-hook.sh`), govulncheck (no vulnerabilities in the source; "no binaries in dist/") |
| `tools/scan.sh tree` | amd64 | 4 hits, all in `tools/router/wifi-cases.sh`, the same 4 on the base |
| `tools/router/qemu-selftest.sh` | amd64 | 210 cases passed (at `a85783f`) |
| `tools/router/build.sh --no-test` | amd64 | 11 of 12 steps ok; `router:recipe` failed (`imagebuilder-selftest`: `FAIL identity: wifi-sta`; no file of that recipe is touched here, not looked into further). Stripped 4,194,495 B (as b4), xz 1,052,084 B |
| guest run: `qemu-system.sh --daemon-steps --status-hour --ram 64 --timeout 4000`, malta/be 22.03.7 initramfs (`47a80b28...ac33b7`), under `~/nmb-work/qemu.lock`, nice; load 2.57 at the start | malta guest | `system:status-hour` ok; all other steps ok but `system:fw` (FAILED as in the b3 hour run, not looked into); exit 1 for fw only. Output `~/nmb-work/RT-1043b6/guest1-shour.out`, console `~/nmb-work/RT-1043b6/guest1-shour.console.log` |

Guest `system:status-hour` (package at `632c007`): 60 calls, all exit 0, PID 1157 throughout. RssAnon first 1,080 kB,
highest 1,960 kB (minute 9; rule <= 3,384), highest of rounds 21-40 1,660 kB, of rounds 41-60 1,660 kB (rule <= 1,916).
VmRSS 5,064 -> 5,644 kB, VmHWM 5,980 kB (the device: 5,996 kB).

Round 2 (after the check of `5e6ea88`; M1, m1, m2):

| What | Where | Result |
| :--- | :--- | :--- |
| `go test -p 1 ./internal/ipc/ ./internal/routerd/` | amd64 | exit 0 |
| the same with `-race -count=3` (CGO on) | amd64 | exit 0 (ipc 26 s, routerd 223 s) |
| plants alias-args, double-put, early-put, no Reset, no cap, 64 KiB cap against `./internal/ipc/` alone | amd64 | each exit 1 (table in section 3); alias-args and early-put also under `-race -count=3` |
| `go vet ./...` | linux amd64, arm64, arm v7, mips and mipsle softfloat | exit 0 |
| the whole `internal/ipc` and `internal/routerd` test binaries | mips under qemu-mips-static | exit 0 |
| `tools/analyse.sh` gofmt staticcheck gosec hermeticcheck cleancode shellcheck | amd64 | all ok but cleancode, which fails on `uplink-cases.sh` and `wifi-cases.sh` only (as on the base) |
| `tools/router/qemu-selftest.sh` | amd64 | 213 cases passed (new: shour-ramp seen; shour-saw25-ok and shour-leak12-ok pass) |

No new guest run in round 2: the step's rules and the daemon are unchanged; only its printed text, the
cap of pooled buffers and tests changed.

Follow-up after the int/2 gate (run C, arm64 under qemu-aarch64-static at a load of about 10:
`gogc-50-limit-5MiB` passed the 2-minute tier deadline between 100 and 1,000 calls, the heap flat at
396,688 -> 416,216 B). Reproduced here at a load of 12.5 (the case hung after N = 100; `gogc-50` took 29 s).
In the limit case the test process is above the 5 MiB limit and the GC runs about five times per call,
about 0.4 s a call under emulation at that load. Changes, the same on every architecture (no detection of
emulation: the repository's tests have none, and a real-time budget is refused by hermeticcheck):

- `gogc-50` keeps 1,000 calls after the base within 64 KiB (65 B a call): the leak proof.
- `gogc-50-limit-5MiB` makes 60 calls after a base at N = 20, within 16 KiB (273 B a call).
- The figure compared is the last step's, taken while the bed is in use. The old code took a fresh figure
  after the loop, when the compiler already treats the bed's 64 KiB answer buffer as dead: that hid 64 KiB of
  growth, so the old bound was in effect 128 KiB. With the 120-call limit case of an intermediate version this
  let a kept connection per call (about 630 B) pass; now that plant fails both cases (1,039,416 B vs
  420,592 + 65,536; 404,952 B vs 368,184 + 16,384).

## 7. Open

- Nothing ran on the router itself; the guest has 64 MiB (as every earlier daemon guest run), the device 32.
- The loop's own 91 kB a minute (section 3, proposals): not changed here.
- `router:recipe` and `system:fw` failures seen in this round are outside this package and were not chased.
- Not verified by an independent verifier (`nmb-native-verify`).
