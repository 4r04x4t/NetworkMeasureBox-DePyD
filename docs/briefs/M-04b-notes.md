# M-04b notes (implementer)

Notes to brief M-04b, round 1, on `pkg/M-04b` from int/2n `9fd4ab4`.

## What was written

| Part | Files |
| :--- | :--- |
| The decision (pure) | `internal/speed/sched/sched.go` (states, `ConfigOf`, `Jitter`, `FirstWait`, `Retry`, `Judge`) |
| The schedule in the runner | `internal/speed/runner/schedule.go` (rewritten), `status.go`, `runner.go` (`Options.Line`, `Options.Synced`, `begin`), `server.go` (a person's engine run moves the base), `plan.go` (the 2-minute first delay is gone) |
| Settings | `internal/config/speedconf/window.go` (`Window`, `ParseWindow`), `fields.go`, `speedconf.go` (`schedule_mode`, `schedule_quiet`, `schedule_jitter_pct`), the generated subset |
| Contract change, by the order | `spec/config/keys.json` (+2 keys: 252), `spec/config/README.md`, `internal/config/schema/spec_gen.go` (generated), the key counts of `schema_test.go` and `keysgen_test.go` |
| Store | `internal/speedstore/lastrun.go` (`LastRun`: the newest row that is not skipped; from the stick's two newest slot files when the stick comes) |
| Daemon | `internal/routerd/speedrun.go` (the line state of the outage watch, the clock's sync state, the status members), `routerd.go` (the outage watch is made before the runner), `speed.go` (`RunDeps.line`, the tests' seam) |
| Vectors | `spec/vectors/speed/schedule-hold.json` (17), `schedule-wait.json` (20), `spec/vectors/config/keys/schedule-keys.json` (6) |
| Guest | `tools/router/qemu-daemon.sh` (`system:status` also wants `speed_sched_state: off`), the fake and one planted fault of `qemu-selftest.sh` (`status-sched`) |
| Docs | `docs/cli/nmbd.md` (status members; the new section "The schedule" with the settings table: the router's config reference), `CHANGELOG.md` (Added and Changed) |

## Decisions taken while writing (beyond the brief's section 4)

| # | Decision | Why |
| :--- | :--- | :--- |
| I1 | The vectors' answers were worked out by a second implementation (a Python script: FNV-1a, the first-wait rule, the window and line rules), not by the Go code; `sched.TestJitter` also checks the hash against `hash/fnv` | a vector made by the code it checks proves nothing |
| I2 | `speed_sched_last` is `ok`, `error` or `skipped` (the job's outcome) or `held` | one member for "what did the schedule last do" |
| I3 | A held start writes its row without a job (no job id, no `speedtest_result` log line) and does not touch `speed_last_*`; the log has one `speed_sched_hold` line when the reason changes | a retry every 5 min must not fill the log or the job list |
| I4 | `speed_last_run_ts` is kept only from a synced clock (a start under an unset clock leaves it absent for good) | never a 1970 time later shown as a fact |
| I5 | The first evaluation runs inside `Start` (`begin`), on the caller's goroutine | the status has the state and the due time at once; M-04a's I10 |
| I6 | The quiet window is `speedconf.Window`, parsed by the reader; `sched` does not parse | one grammar, at the place that reports the issue |
| I7 | The guest check is the cheap one: `speed_sched_state: off` in `system:status` (the guest has no settings file) | a guest step that waits for a scheduled start would need a restart of nmbd inside the guest (other steps count starts) or five more minutes; the line is down in the guest anyway |
| I8 | The property test drives `evaluate` itself (no goroutine of the schedule), so a sequence is the same on every run | the loop's goroutine is not in step with a fake clock that the test moves |

## Things found

- **M-04a's schedule was a traffic generator after every start** (first cycle 2 min after `Start`), ran while the
  line was down and could not be switched off but by removing the server. The order said there was no schedule.
  Replaced (brief D1, D8).
- **`tools/analyse.sh cleancode` fails on int/2n itself**: `tools/router/build.sh` has 502 lines (limit 500) since
  the M-02a merge. Not this package's file; not changed.
- `tools/analyse.sh govulncheck` needs the binaries of `tools/build-matrix.sh` in `dist/` (it says so).

## Plants (each applied alone to the committed tree, the named tests run, the file restored)

| Plant | Caught by |
| :--- | :--- |
| `losing` lets a test start | `sched.TestHoldVectors`, `TestJudgeLine`; `runner.TestLineGate` |
| an unknown line lets a test start | `sched.TestHoldVectors`, `TestJudgeLine`; `runner.TestLineGate`, `TestScheduleProperty` |
| a window is judged with an unsynced clock | `sched.TestHoldVectors`; `runner.TestQuietWindowNeedsSyncedClock`, `TestScheduleProperty` |
| jitter up to twice its share | `sched.TestJitter`, `TestWaitVectors`; `runner.TestJitterSpreadsStarts` |
| the stick's row shortens the wait on any start | `sched.TestFirstWait`, `TestWaitVectors`; `runner.TestRestartWaitsFullInterval` |
| no floor of the shortened first wait | `sched.TestFirstWait`, `TestWaitVectors`; `runner.TestRestartUsesStickRow` |
| a refused value does not refuse the schedule | `sched.TestConfigOf`, `TestConfigOfFile`; `runner.TestConfigRefusal`; `routerd.TestScheduleRefusedInTheRecord` |
| on without the switch | `sched.TestConfigOf`, `TestConfigOfFile`; `runner.TestStates`; `routerd.TestSpeedTestThroughTheDaemon` |
| manual mode ignored | `sched.TestConfigOf`; `runner.TestStates` |
| the window's end is inside | `speedconf.TestWindowHolds`; `sched.TestHoldVectors` |
| a window of equal ends is taken | `speedconf.TestParseWindow` |
| a skipped row counts as a run | `speedstore.TestLastRun`, `TestLastRunOnStickBounds`; `runner.TestRestartUsesStickRow` |
| the line is not asked before a job | `runner.TestLineGate` |
| the line is not asked inside a job | `runner.TestLineGateInsideJob` |
| a person's run does not move the schedule | `runner.TestPersonRunMovesSchedule` |
| held rows not throttled | `runner.TestLineGate` |
| a quiet window writes rows | `sched.TestHoldVectors`; `runner.TestQuietWindow` |
| a job does not move the base | `runner.TestScheduleInterval`, `TestWallStepsMoveNothing`, `TestScheduleProperty`, `TestSchedulePropertyReachesTheCap` |
| a held start waits a whole interval | `runner.TestLineGate`, `TestQuietWindow` |
| wall times shown from an unset clock | `runner.TestQuietWindowNeedsSyncedClock` |
| the first wait is two minutes again | `runner.TestRestartWaitsFullInterval`, `TestScheduleProperty`; `routerd.TestCrashLoopStartsNoTest` |
| a long job is followed at once | `runner.TestLongJobDropsItsNextStart` |
| the daemon tells the schedule the line is up | `routerd.TestScheduleWaitsForTheLine` |
| a daemon without the probe has no line gate | `routerd.TestScheduleLineNotWatched` |
| an unknown clock state is synced | `routerd.TestScheduledRunThroughTheDaemon` |
| two Starts, two schedules | `runner.TestOneSchedule` |

Not planted because it changes nothing that can be seen: the lock check of the evaluation alone (`Busy` false). The
job's own `tryAcquire` still holds the start back as `busy`; the two checks are one rule.

## Size and memory (R18)

go1.27.4, linux/mips GOMIPS=softfloat, `-tags router -trimpath -ldflags='-s -w'`; figures of `tools/router/build.sh`
(xz -9e -T1; they move by some hundred bytes with the stamped revision).

| Build | Stripped | xz -9e | Writable LOAD (MemSiz) | LOAD sum |
| :--- | ---: | ---: | ---: | ---: |
| int/2n `9fd4ab4` (M-02a's measurement; my own build: 5,111,999 / 1,264,868) | 5,111,999 | 1,265,176 | not taken again | not taken again |
| M-04b `9c18dd7` | 5,243,071 | 1,278,516 | 204,952 | 5,200,012 |
| budget (unchanged) | 5,570,560 | 1,376,256 | 262,144 | 5,832,704 |

Stripped +131,072 B (two 64 KiB padding steps of the LOAD segments), xz +13,340 B; 97,740 B of the xz budget are
left. Which symbols make the growth was not taken apart. Run-time memory: the guest's `system:rss` below.

## What ran (2026-11-26, PC: WSL2, 4 threads, GOMAXPROCS=2, `-p 1`, nice; a full gate of another package running, load 3-4)

| Run | Head | Result |
| :--- | :--- | :--- |
| `go test -p 1 -count=1 ./...` (amd64) | 9c18dd7 | exit 0 (72 packages). An earlier run (the head before the fix of 9c18dd7) exit 1: `routerd.TestScheduledRunThroughTheDaemon` caught a record with the state `waiting` and no `speed_sched_next_in_s`; fixed in the code, test `runner.TestStatusAfterJobHasDueTime` |
| `go test -race` on sched, runner, budget, speedstore, speedconf, config/schema/..., routerd, cmd/nmbd | 9c18dd7; routerd again on 4342053 | exit 0 |
| the six schedule tests of routerd, `-count=20` | 9c18dd7 | exit 1: `TestScheduleWaitsForTheLine` and `TestScheduleRefusedInTheRecord` failed in some rounds; both were test faults (they read the record before the schedule's goroutine or the loop's tick had caught up with the fake clock). Fixed in the tests (4342053); `-count=30`: exit 0; whole package: exit 0 |
| `go vet` linux amd64, arm64, arm, mips, mipsle; `-tags router` on amd64 and mips | 9c18dd7 | exit 0, seven of seven |
| mips tests under `qemu-mips-static` (`-tags router`: sched, runner, budget, speedstore, speedconf, cmd/nmbd, routerd) | 9c18dd7; routerd again on 4342053 | exit 0. The first run (an earlier head) exit 1: `TestScheduleProperty` took 10.6 s and its ten-second hang deadlines fired, `TestCrashLoopStartsNoTest` read the record before it was there; both waits fixed |
| `tools/router/build.sh --no-test` | 9c18dd7 | exit 0, 12 of 12 steps ok (deps, build, size, mem, seccomp-trace, seccomp-drift, ipk, probes, docs, recipe, nokey, fw-netns). The first run exit 1 on router:deps only: the new package was not in `tools/router/router-only-deps.txt`; listed |
| `tools/analyse.sh` | 9c18dd7 | exit 1 on cleancode only: `tools/router/build.sh` 502 lines (limit 500), int/2n's file as it is there; every other step ok. After the test fix: gofmt, vet, staticcheck, gosec, gocyclo exit 0 on 4342053 |
| `tools/scan.sh tree` | 9c18dd7 | exit 0 |
| `tools/router/qemu-selftest.sh` | 564d029 (the guest check unchanged since) | exit 0; the planted `status-sched` is seen |
| `go run ./tools/speccheck` | aced93f | its one finding is `modules_missing` (no `spec/modules.json`; not this package's) |
| malta guest 1 (`qemu-system.sh --daemon-steps --ram 64 --timeout 900`, `NMB_QEMU_IPERF_PORT`, the script's own `~/nmb-work/qemu.lock`, nice, started at load 1.77; ipk and nmbd of the build of 9c18dd7) | 9c18dd7 | exit 0, all 33 steps ok. `system:status`: `speed_sched_state off` in the jailed daemon (no settings file). `system:speedtest`: a person's download over the forward, row ok, 1,875,956 bit/s (the forward's rate, not a line's). `system:rss` after 300 s: VmRSS 7,172 kB, RssAnon 2,236 kB (bound 3,328), RssShmem 4,932 kB (the binary's pages on the tmpfs root), go_sys 6,155 kB. Outputs `~/nmb-work/M-04b/guest1-steps.out`, `guest1/console.log` |
| plants | 564d029 and later | 26 of 26 caught (table above); the three of routerd again on 4342053; the fix of 9c18dd7 was checked the same way (its test fails without it) |

## Not verified, open

- No scheduled test has run on a real line or in the guest: the guest's line is down (no route to the probe's
  targets), so the jailed daemon can only show the state and, with settings, the hold.
- `account.Classify` over test windows and `under_load` (brief O1); the cron forms (O2); a reboot loop with a
  stale stick (O3); C-01's reader and the two new keys (O4).
- The fault register is not edited (its entries name M-04 as the proving package; the integrator's).
- `speedconf` reads `nmb.conf` at every evaluation (at most every 5 min, every interval when shorter): the
  reader's allocations, not the schedule's; the decision itself allocates nothing.

## Round 2 (the independent check of 43d15dd: no blocker, two majors)

| # | Finding | Change | Tests |
| :--- | :--- | :--- | :--- |
| F1 | A schedule key on a line the dialect drops ran on the default | `speedconf.Settings.Lost`: the first dropped line of the whole file (`encoding`, `line_too_long`, `ignored_line`; also a header without its end, an option before the first header, a wanted header swallowed as a continued value) or a header of `iperf`, `speedtest`, `data_cap`, `isp` in another spelling (`section_name`). `sched.ConfigOf` refuses on it, and on a continued value of any key of those sections; the status has `speed_sched_issue` and `speed_sched_line`. A person's test is not held | `sched.TestDroppedLinesRefuse` (the seven cases of the check and ten more), `TestRefusedKeyAfterOtherIssues`; `speedconf.TestLost`; `routerd.TestScheduleRefusedInTheRecord` |
| F2 | `routerd.TestScheduleWaitsForTheLine` failed about 2 in 18 | Cause, with evidence (7 of 40 runs of the strict test failed, each with `outage_gaps` 2 to 11 and a clock that ran ahead, `uptime_s` 345 to 3435): the outage bed's wait `ticked()` moves the clock by a millisecond "while the engine's timer is armed and its round is not sent", judged by `Pending() >= 2`; the schedule's timer is a third one, so the rule fired while the probe engine had not armed its own, the engine fell rounds behind, the outage engine saw gaps, ended the outage and said `losing`, and the clock ran past a second interval (the `runs: 2` of the check). Fixed in the bed (`2 + extraTimers`); the test's interval is the hour (one job only); the three loosened assertions are exact again (one row, no `line_losing` counter, `line_down` exactly 1, no `outage_gaps`) | 40 of 40 for the two line tests in one binary; the whole package 40 times back to back (below); plant "the bed counts the schedule's timer as the engine's" |
| F3 | A job that reached no engine counted as the run | `job.engines`; such a job is a hold by the reason of its last row (seven more counters: `metered_undecided`, `data_count_failed`, `cap_reached`, `daily_limit_reached`, `data_budget_reached`, `link_missing`, `other`), `runs` and the base stay, retry in 5 min. Cost: a cap that is reached makes a job and a `speedtest_result` log line every 5 min (the rows stay hourly) | `runner.TestJobWithoutEngineIsAHold`, `TestMeteredNeedsDecision` |
| F4 | `next_in_s` 0 while held | the time to the next try (`speed_next_run_ts` with it) | `runner.TestLineGate`, `TestStatusMembers` |
| F5 | 97 members against the client's 96 | `maxDetailMembers` 128, the comment corrected. The test takes the daemon's own record (four targets, an outage, a hold, a scheduled test: 66 members) and adds every skip counter, every optional member it does not show and an allowance of 10 for counters shown only when not 0: 105. It is a composed count, not one real record | `routerd.TestRecordFitsTheClient`; `TestStatusHostileAnswer` follows the bound |
| F6 | three plants lived | tests | `runner.TestQuietWindowInTheBoxZone`, `TestNoWallTimeFromAnUnsyncedClock`, `sched.TestRefusedKeyAfterOtherIssues` |
| F7 | R11's shortcut dead on a box without RTC | judged once more at the first evaluation with a synced clock while the boot is younger than 10 min and no job has started; the wait counts from that moment (26 lines) | `runner.TestRestartRowSeenWhenTheClockSyncsLater` |
| F8 | `+5`; the property test; `speed_last_ts` | `+5` stays: speedconf's `parseInt` takes an optional sign for every integer key. The property test now changes interval and jitter, refuses the settings (a key, a dropped line), has two servers, changes the line during a test, and checks the first job of a start against `sched.FirstWait` of facts it works out itself. `speed_last_ts` only from a synced clock | `runner.TestScheduleProperty` (80 sequences), `TestNoWallTimeFromAnUnsyncedClock` |
| half-written file | asked | A file cut inside a line is a dropped line (F1) or a refused or shorter value; cut at a line end it is a valid shorter file. The reader hashes the bytes (`Settings.Sum`); a test starts only when state, reason and hash are the same at two evaluations in a row, else the file is read again after 10 s; a scheduled job uses the settings its evaluation read (about 25 lines) | `speedconf.TestSumAndTruncation` (every cut of a file), `runner.TestSettingsMustReadTheSameTwice` |

Not done, said plainly: `router:seccomp-drift` fails on the merged branch (below). An equivalent mutant: "the late look
repeated" (without `firstDone` the look happens again at later evaluations, but the 5-minute evaluations and the
10-minute bound leave no moment where it shows).

### Round 2 runs (2026-11-26, PC free; int/2 `ce82b8e` merged in `f0bacea`)

| Run | Head | Result |
| :--- | :--- | :--- |
| `go test -p 1 -count=1 ./...` | 4127cc7 | exit 0. On f0bacea exit 1: `routerd.TestStatusHostileAnswer` pinned 900 dropped members for the old bound of 96; the test follows the bound now |
| `-race` on sched, runner, budget, speedstore, speedconf, config/schema/..., routerd, cmd/nmbd | 4127cc7 | exit 0 |
| `go vet` amd64, arm64, arm, mips, mipsle; `-tags router` amd64 and mips | da6634b | exit 0, seven of seven |
| mips tests under `qemu-mips-static` (sched, runner, budget, speedstore, speedconf, cmd/nmbd, routerd) | da6634b; runner and routerd again on 4127cc7 | exit 0 |
| the two line tests of routerd, `-count=40` | c171448's tree | 40 of 40 (7 of 40 failed with the strict assertions before the bed's fix) |
| `go test -p 1 -count=1 ./internal/routerd/`, 40 times back to back | 4127cc7 | 39 of 40. The one failure is `TestDaemonMeasures` (M-01's; its bed has no speed part; the same test is recorded as a flake in M-04a's notes). No schedule test failed |
| `tools/router/build.sh --no-test` | da6634b | exit 1: 11 of 12 steps ok, `router:seccomp-drift` FAILED: `seccompgen linked` reports `? internal/runtime/syscall/linux.Syscall6` (its address stored in the data: a function value), the layout-dependent finding of M-01 round 2, M-04a and M-02a round 2. This package adds no system call (`router:seccomp-trace` ok). The house answer is a reviewed line in `internal/sandbox/linked_refused_linux_mips.txt`; this agent's permission system refused that edit (a reviewed exception of the sandbox), so it is left to the coordinator |
| sizes of that build | da6634b | stripped 5,243,071 B (budget 5,570,560), xz -9e 1,281,316 B (budget 1,376,256; +2,800 B to round 1, +16,140 B to int/2n), writable LOAD 204,956 B, LOAD sum 5,212,812 B; `tools/router/build.sh` has 499 lines after the merge |
| `tools/analyse.sh` | 4127cc7, then the test fix | exit 1 on gocyclo (`TestMeteredNeedsDecision` 20); the test split; gofmt, vet, staticcheck, gosec, gocyclo, cleancode, nosec exit 0 after it; govulncheck, hermeticcheck, shellcheck, scriptrules, gosecvet-module were ok in the run before |
| `tools/scan.sh tree` | da6634b | exit 0 |
| plants | f0bacea and later | 46 planted faults (26 of round 1 with their anchors renewed, 20 of round 2); 45 caught by named tests, 1 equivalent (above) |
| guest | none | not run (the daemon's wiring changed only by status members and the bound) |
