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

## Not verified, open

- No scheduled test has run on a real line or in the guest: the guest's line is down (no route to the probe's
  targets), so the jailed daemon can only show the state and, with settings, the hold.
- `account.Classify` over test windows and `under_load` (brief O1); the cron forms (O2); a reboot loop with a
  stale stick (O3); C-01's reader and the two new keys (O4).
- The fault register is not edited (its entries name M-04 as the proving package; the integrator's).
- `speedconf` reads `nmb.conf` at every evaluation (at most every 5 min, every interval when shorter): the
  reader's allocations, not the schedule's; the decision itself allocates nothing.
