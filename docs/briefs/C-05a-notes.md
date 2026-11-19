# C-05a implementer's notes: the real clock and `internal/timing`

Part C-05a of the accepted brief `docs/briefs/C-05.md` (at `a9eec57`, section 11): the real clock in
`nmb/internal/clock` on the merged F-06a types, the helpers in `nmb/internal/timing`, `spec/vectors/clock/`.
Branch `pkg/C-05a` from native `main` `19765bd` (C-03a, F-06a, F-05a merged). Contracts: F-04 at `11f8cd9`.
Written 2026-11-18 on the shared development PC (WSL2, 4 threads, load about 10 while working; `nice -n 10`,
`GOMAXPROCS=2`).

## 1. Files

| File | Content |
| :--- | :--- |
| `internal/clock/real.go` | `New(BootSource, ZoneSource) Clock`, `realClock` (origin, start instant, boot id read once), `Mono`, `Wall`, `Boot`, `Sleep`, `AfterFunc`, `WithTimeout`, `WithDeadline` with the unexported cause `badMono` (O-F04-434) |
| `internal/clock/timers.go` | real `Timer`/`Ticker` (O-F04-432 shape): one-slot channel, schedule generation, no stale value after `Stop`/`Reset`, ticker drops missed ticks; no goroutine of its own (runtime `AfterFunc` timers) |
| `internal/clock/zone.go` | the confined zone loader `zoneLoader.loadZone(db, name) (*time.Location, string)` (O-F04-437, brief 3.3 steps 1-5), the five in-package problem codes, `Location()` with a cache, `ZoneInfo()` |
| `internal/clock/clock.go`, `clock_test.go` | package comment updated; `contractShape()` gains exactly `func New(BootSource, ZoneSource) Clock` (Q9). No declaration changed |
| `internal/clock/*_test.go`, `testdata/zoneinfo/` | tests below; the three fixture TZif files copied from `internal/testbed/clock/zoneinfo` (Go's embedded tz 2026c) |
| `internal/timing/` | `Stopwatch` (`Start`, `Elapsed`, `Ms`, `Begin`), `Span`, `StoredDuration` and the four `Source*` values, `CloseOnDone`, `UTCms`, `FormatRecord`, `ParseRecord`, `ErrNoZone` |
| `spec/vectors/clock/` | `record-format.json`, `record-parse.json`, `stored-duration.json`, `boot-age.json`, `zone-name.json` (F-07 vector form, `by: C-05a`, `source: written`) |

## 2. Test ids and their tests

| Id | Tests |
| :--- | :--- |
| T-C05-13 | `clock_test.TestClockSuiteOnRealClock` (F-06a `ClockSuite`, 12 cases, fake-only `BootAgeUnknownAcrossBoots` listed as not applicable), `TestWithTimeoutDeadlineIsReal`, `TestHandshakeEndsAtClockDeadline`, `TestBadDeadlineCause`, `timing_test.TestCloseOnDone` |
| T-C05-14 | `timing_test.TestWallStepsChangeNoDuration` (+1 h, -1 h, to 1970; Stopwatch, timer, ticker, WithTimeout), `TestSleepIgnoresWallStep` |
| T-C05-15 | zone half: `clock_test.TestNoZoneLoadsOutsideClock`, `TestZoneScanFindsFixtures`. Real-clock half: F-06a's `tools/hermeticcheck` and its tests (unchanged); C-05a's files pass it |
| T-C05-16 | `timing_test.TestAgeVectors`, `TestAgeIgnoresWallStep`; merged `TestAge` |
| T-C05-17 | `timing_test.TestRecordVectors`, `TestRecordRoundTrip`, `FuzzParseRecord` |
| T-C05-18 | **not written** (guest tier, see 4) |
| T-C05-19 | `clock_test.TestLargeValues` (Mono near `MaxInt64`, boot stamps above 2^31 ms); the QEMU arm64/arm v7 runs are the gate's `test.sh` (runs C-F) |
| T-C05-21 | `TestRealMonosOfTwoSourcesHaveNoOrder`, `TestRealBootMovesWithMono`, `TestFakeBootMovesWithMono`, `TestRealBootUnknown`, merged `TestAPIShape` with the `New` line, merged Mono tests |
| T-C05-23 | `clock.TestLoadZoneConfined`, `TestLoadZoneAbsentOpensNothing`, `TestLocationCache`, `TestZoneNameVectors`; `FuzzLoadZone` (T-C05-05, R11) |
| T-C05-24 | `clock_test.TestZoneInfoRealClock`, `TestZoneInfoFakeProfiles` (debian-13 tzif, openwrt-25.12-x86-64 posix_tz) |
| T-C05-25 | `timing_test.TestStoredDurationVectors`, `TestStoredDurationForeignMonos` |
| extra | `TestTickerRefusesNonPositive`, `TestTimerZeroFiresAtOnce`, `TestZeroStopwatch` |

## 3. Planted faults (each test seen failing once)

Script and outputs: scratch `C-05a-impl/faults*.py`, `faults*.out`. Every plant was reverted (the tree is clean
apart from the files above; `internal/testbed` and `internal/clock/boot.go` unchanged).

| Id | Plant | Failed |
| :--- | :--- | :--- |
| F01 | `cancelLocked` does not empty the slot | TestTimerZeroFiresAtOnce |
| F02 | channel of 10 (ticks queued) | ClockSuite/TickerDropsMissedTicks |
| F03 | bad Mono gives a plain cancel context | ClockSuite/WithDeadlineZeroOrForeignMonoDoneAtOnce |
| F04 | deadline without monotonic reading (`Round(0)`) | TestWithTimeoutDeadlineIsReal |
| F05 | WithTimeout 20 times too long | TestHandshakeEndsAtClockDeadline |
| F06 | `Boot().Ms` from the Mono origin | TestRealBootMovesWithMono |
| F07 | boot id prefix accepts any letter | TestRealBootUnknown |
| F08 | `Mono()` without source | TestRealMonosOfTwoSourcesHaveNoOrder |
| F09 | `Ms` through `int32` | TestLargeValues |
| F10 | `NewTicker(0)` does not panic | TestTickerRefusesNonPositive |
| F11 | escape mapped to `zone_not_found` | TestLoadZoneConfined |
| F12 | empty segments allowed | TestLoadZoneConfined, TestZoneNameVectors |
| F13 | presence and kind not checked | TestLoadZoneAbsentOpensNothing |
| F14 | cache never used | TestLocationCache |
| F15 | `ZoneKnown` always true | TestZoneInfoRealClock |
| F16 | a `time.LoadLocation` call in `internal/timing` | TestNoZoneLoadsOutsideClock |
| F17 | every folder allowed | TestZoneScanFindsFixtures |
| F18 | a refused file gives UTC as loaded | FuzzLoadZone (seeds) |
| F19 | an extra exported function | TestAPIShape |
| T01 | negative/zero duration accepted | TestStoredDurationVectors |
| T02 | `wall_synced` ignores a step | TestStoredDurationVectors |
| T03 | foreign Monos treated as one source | TestStoredDurationForeignMonos |
| T04, T05 | fraction digits dropped; no-zone parsed as UTC | TestRecordVectors |
| T06 | UTCms rounds | TestRecordRoundTrip |
| T07 | Stopwatch on the wall clock | TestWallStepsChangeNoDuration |
| T08 | zero Stopwatch dereferences nil | TestZeroStopwatch |
| T09 | CloseOnDone closes at once | TestCloseOnDone |
| T10 | record layout without fraction | FuzzParseRecord (seed 3) |
| B01, B05, B04, B03, B02 | (temporary, in F-06a's fake and the merged `Age`) a forward wall step advances Mono; a step moves boottime; boottime frozen; ZoneKnown false; Age ignores backwards | TestSleepIgnoresWallStep, TestAgeIgnoresWallStep, TestFakeBootMovesWithMono, TestZoneInfoFakeProfiles, TestAgeVectors |

The first B01 run passed because the test checked the Sleep goroutine without synchronisation; the test now checks
`FakeClock.Pending()` after the step and then failed with the plant.

## 4. Differences from the brief

1. **Real-clock suite unit 200 ms, not "under 1 s".** At 25 ms the `TimersFireInOrder` case failed in 3 of 15 runs
   on this PC (load about 10 on 4 threads: runtime timer callbacks ran 12 ms late); at 100 ms it passed 10 of 10 on
   amd64 but failed once under QEMU arm v7 in gate run 1. At 200 ms the suite takes about 6 s. `TestRealBootMovesWithMono` allows three tries of its ± 5 ms comparison for the same
   reason (a clock that is wrong fails all three).
2. **`treecheck.Zones` is a test in `internal/clock` (`zonescan_test.go`)**, not in `internal/treecheck`: that
   folder belongs to C-05b (its walker is C-05b's). Same rule, same two allowed places, same fixtures. C-05b may
   move it under `treecheck` with its walker.
3. **The T-C05-23 fixture folder is under `t.TempDir()`** (private per test binary under `host.Main`), not
   `host.Layout(t)`; the "openat counter" is a counter of the loader's `openRoot` (an unexported field set to
   `os.OpenRoot` in `New`).
4. **The escape code**: `os.Root`'s escape error is not exported; `statProblem` takes it from a probe
   (`root.Stat("..")`, always refused as an escape) and compares with `errors.Is`.
5. **Cache key** is the whole `ZoneDB` plus the name (a superset of path, version, name), so a database that
   appears or changes kind also reloads.
6. **`StoredDuration`**: an end with no known boot stamp on either side gives "not known" (no wall fallback,
   since "only across a reboot" cannot be established); `NoStepBetween` is read on the end span only. A duration
   under 1 ms on the chosen clock is stored as 0 ms (only "not after the start" is refused).
7. **Record times are truncated to the millisecond** (`UnixMilli`), in `UTCms` and `ParseRecord` alike;
   `ParseRecord` refuses text over 40 bytes.
8. **T-C05-13's netns-tier TCP dial clause is not written** (needs F-06b's netns tier with a link where no node
   answers); the TLS-over-loopback clause is.
9. **T-C05-18 not written**: the guest runner (F-06c, `internal/testbed/guest`) is not on main.

## 5. Requests (for the orchestrator)

1. Q9: confirm the `New` line in `contractShape()` as the application of F-04d 4.16 (C-05a added it as the brief
   says; the only change to the pinned shape).
2. F-06c: when the guest runner is merged, T-C05-18 (wall step ±1 h in a guest during a timer and a Stopwatch) is
   owed by C-05 (a follow-up part or C-05b).
3. F-06b: the netns half of T-C05-13 (dial bounded by `ctx.Deadline()` to a silent address), with T-C05-04/20.
4. Redirect F-06a's question on the `ClockSteps` detector to P-10 (O-F04-430), as the brief's 12.5 asks.

## 6. Gate

`cd ~/nmb-work/wt/C-05a && NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh` (with `GOMAXPROCS=2`), on the PC.

**Run 1** on commit `7a43987` (clean tree), exit 1, `build/gate/20261118T165556Z-gate-175222/summary.tsv`. Failed:
- `analyse:gosec` (G301: `0o755` folders in two test files) and `analyse:gocyclo` (`validZoneName` 17): mine, fixed
  (`0o750`; the byte check split into `zoneNameByte`); `selftest:clean` failed on the same gosec finding.
- `test:C` (QEMU arm64): `TestHandshakeEndsAtClockDeadline` dialled under the 200 ms context and the dial itself
  timed out under QEMU; fixed (dial first, then the deadline bounds only the handshake). `test:F` (QEMU arm v7):
  `TimersFireInOrder` at the 100 ms unit; fixed (200 ms, item 4.1). After the fix: `qemu-arm-static` run of the
  clock tests 3 of 3 passed, `tools/analyse.sh gocyclo gosec` ok.
- `scan:tree`: privscan's 2 hits are in `WORK_STATUS.md:110` (an IPv4 and an IPv6 token), the orchestrator's file,
  not changed by this branch: **request** to the orchestrator to fix that line.
Everything else ran and passed: prepare, deps, build matrix (amd64, arm64, arm v7, mips, mipsle; sizes amd64
1,630,368 bytes, unchanged by this library code, nothing in `cmd/` imports it yet), vet, staticcheck,
govulncheck, cleancode, shellcheck, test A, B, D, E, fuzzing (`FuzzLoadZone`, `FuzzParseRecord` 30 s each),
register, scan dist, the other self-test cases. Never run (the gate says so): clock shifting, ICMP in the
namespace, mips tests (compiled only), history scan. Netns tier and guest tier: not run for C-05a (T-C05-18 and
the netns half of T-C05-13 not written, item 4.8-4.9).

**Run 2** on commit `3d560fe` (clean tree), **exit 1**, `build/gate/20261118T203224Z-gate-446978/summary.tsv`.
Every step of C-05a's code passed: analysis (gosec, gocyclo included), tests A-F (amd64, QEMU arm64, QEMU arm v7,
plain and shuffled with `TZ=Pacific/Chatham`), fuzzing, register, scan dist. Failed only: `scan:tree` and
`selftest:clean` (which runs the same scan in a copy), both on the 2 privscan hits in `WORK_STATUS.md:110`, a
shared file this branch does not touch (the hits are on `main` already). Not fixable inside C-05a's folders; no
third run was made, since it would fail on the same line. **Request**: the orchestrator fixes `WORK_STATUS.md:110`
and re-runs `scan.sh tree` before the merge.

## 7. Review round 1

**Blocking: the 64 KiB cap of a zone file (brief 3.3 step 4) had no test that could fail.**
- Cause: T-C05-23's `Big/Zone` fixture was `TZif` plus 70 KiB of zeros, an invalid TZif file, so
  `time.LoadLocationFromTZData` refused it with or without the cap. Go's parser ignores bytes after the footer, so a
  valid file padded past 64 KiB loads when no cap exists.
- Fix: `paddedZone` builds the fixture from the valid Europe/Berlin TZif file padded with zeros (and checks that it
  loads uncapped). The post-open part of `readZoneFile` is split into `readOpenZone` (Stat of the open file) and
  `readCapped` (LimitReader + length + magic) so the growth cases can be tested; behaviour unchanged.
- Tests: `TestLoadZoneConfined` (`Big/Zone` now 70 KiB valid TZif); new `TestZoneFileGrowsAfterStat` (exactly
  64 KiB loads; the same open file grown to 64 KiB + 1 before the read is refused); new `TestZoneReadCapped`
  (64 KiB loads, 64 KiB + 1 refused, even with the size checks passed).
- Plants (`go test ./internal/clock -run 'Zone|Location'`): all three checks removed (size in `smallRegular`,
  LimitReader, length check) -> FAIL in all three tests; length check alone removed -> FAIL. Size check alone,
  LimitReader alone, or the second Stat alone removed -> ok: the three checks overlap (defense in depth), each of
  the others still refuses.

**Minor fixed: V7, a zero Wall across a reboot.** Vectors `clock.stored_duration.wall-end-absent` and
`wall-start-absent` added to `spec/vectors/clock/stored-duration.json` (different boot ids, one wall stamp absent ->
not known). Plant: guard removed -> `TestStoredDurationVectors` FAIL (`9223372036854 "wall_synced"`, an invented
duration).

**Minors left open** (for the orchestrator to track):
- V3 / equivalent mutant: the TZif magic check in `readCapped` is defense in depth; `LoadLocationFromTZData` checks
  the magic itself, so no test can tell it apart. Recorded as such.
- `smallRegular`'s type check (a FIFO or device never opened): no test shows the "not opened" property; the
  outcome stays `zone_file_invalid` through O_NONBLOCK and the parse. Owed: a test with an open-counting stub.
- Timer mutation gaps in `timers.go fire()`: the generation check (`g != s.gen`) and the catch-up loop
  (`for s.next <= now`) survive mutation on the real driver; owed: internal tests calling `s.fire(oldGen)` after
  Reset, and `fire` with a forced late Mono. The brief's claim that the real-driver case proves O-F04-432 does not
  hold until then.
- `real.go Boot()`: `d < 0` survives mutation; owed: a test with a BootSource returning a negative boottime.
- T-C05-17 "ms rounding" vs the code's truncation (UnixMilli), notes 4.7: **question** to the orchestrator.
- T-C05-18 (guest tier) and the netns TCP-dial clause of T-C05-13: still not written, owed (items 4.8-4.9).
- `Location()` holds `c.mu` during the bounded zone read; `statProblem`'s escape detection depends on os.Root's
  error wrapping. Both noted, unchanged.
- Environment: staticcheck/gosec in `~/go/bin` built with an older Go (reviewer's note); the gate's own analysers ran.

**Gate run 3** (review round 1) on commit `2fa2030` (clean tree), **exit 1**,
`build/gate/20261119T004135Z-gate-767649/summary.tsv`. Every step passed (analysis, build matrix, tests A-F, fuzzing
20 targets x 30 s, register, scan dist, self-tests) except `scan:tree` and `selftest:clean`, both on the same 2
privscan hits in `WORK_STATUS.md:110` as run 2 (orchestrator's file, not touched here). No re-run: it would fail on
the same line. **Request** stands: the orchestrator fixes `WORK_STATUS.md:110`.
