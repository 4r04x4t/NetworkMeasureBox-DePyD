# RT-WEB-2 notes: implementation (actions from the router web page)

Implementer's notes for `docs/briefs/RT-WEB-2.md`, branch `pkg/RT-WEB-2-impl` from `76771b8`. The image still measures
what it measured (ping to four targets every 500 ms, outages, iPerf3 speed tests on a schedule and on request); this
package adds starting and stopping a test and changing eight speed keys from the page.

**Run on the PC (amd64, also with the race detector) and under QEMU user mode (linux/mips softfloat) only.** Nothing
ran on the router, in a system guest or under the seccomp filter: the write to the stick under the real filter
(brief D11) and the hash time of the password re-check on the board are not verified.

## 1. What was built

| Part | Files |
| :--- | :--- |
| Root's switch `[web] actions`, the table of the eight keys, the override read over root's file | `internal/config/speedconf`: `speedconf.go`, `dialect.go`, new `webkeys.go`, `overlay.go` |
| A run of the web's origin (held to the caps, row trigger `web`), `Runner.Job` | `internal/speed/budget/budget.go`, `internal/speed/runner`: `runner.go`, `job.go`, `server.go` |
| The password again without a new session | `internal/web/login/login.go` (`Confirm`), `internal/web/lite/auth.go` |
| Five routes, the body limit per route, the general form parser, the answers | `internal/web/lite`: new `actions.go`, `routes.go`, `request.go`, `respond.go`, `server.go`, `view.go` |
| The actions themselves, their limits, the store on the stick, the audit queue, the record's members | `internal/routerd`: new `webactions.go`, `websettings.go`, `web.go`, `speed.go` |
| Wiring: the merged settings read, the stick's store | `cmd/nmbd/profile_router.go` |
| The page `/settings`, the buttons of `/speed`, `ctx.post`, 44 text keys in 11 languages | `web/` and `internal/web/ui/dist` (written by `go run ./tools/webbuild`) |
| The manual's new section | `docs/cli/nmbd.md` |

## 2. Requirements and their tests

| Id | Tests |
| :--- | :--- |
| R1 | routerd `TestWebRunUsesTheRunner`, `TestWebRunRefusals`, `TestWebTestThroughTheDaemon`; runner `TestWebRunRowTrigger` |
| R2 (KF-0387) | routerd `TestTwoWebRunsAtOnceGiveOneJob` |
| R3 | lite `TestSpeedTopicCarriesTheJob`; routerd `TestWebJobPublishesEveryTick`, `TestWebTestThroughTheDaemon` (three ticks, three records); `ui.test.mjs` "a started test" |
| R4 (KF-0077) | lite `TestEveryPostNeedsOwnOrigin` (walks the route table), `TestActionRoutesNeedSession`, `TestEveryRouteNeedsSession` |
| R5 | lite `TestBodyLimitPerRoute`, `TestSaveFormRules`, `TestParseForm`, `FuzzReadRequest` (POST seeds, body rule), `FuzzParseForm` |
| R6 | routerd `TestActionRateLimits`, `TestRefusedActionDoesNotHashOrWrite` |
| R7 (KF-0242) | speedconf `TestWebKeysAreSchemaRows`, `TestCheckWebValue`, `FuzzCheckWebValue`; routerd `TestSaveRefusesEachBadValue`, `TestSaveIsAllOrNothing` |
| R8 (KF-0242) | routerd `TestSavedSettingsReachTheSchedule`, `TestWebSaveThroughTheDaemon`; speedconf `TestSettleCoversTheOverride`, `TestOverrideAppliesOverRootsValues` |
| R9 | routerd `TestSaveNeedsPassword`; login `TestConfirmCountsInTheLimiter`, `TestConfirmMakesNoSession`, `TestConfirmNeedsALiveSession`, `TestConfirmClearsThePassword` |
| R10 | routerd `TestOverrideOnlyOnTheMountedStick`, `TestNoWriteBelowEtc`, `TestNoStickRefusesSave`; cmd/nmbd `TestRouterWebSettings` |
| R11 | speedconf `TestOverrideCannotSetWebOrCaps`, `TestActionsOffIgnoresOverride`, `TestBadActionsValueIsOff`; routerd `TestActionsOffRefusesEverything` |
| R12 | speedconf `TestBadOverrideIsIgnoredWhole` (21 cases), `FuzzReadOverride`; routerd `TestOverrideOnlyOnTheMountedStick` (a link, a folder, a second link, 1,025 bytes) |
| R13 | routerd `TestAuditLineHasNoSecret`, `TestAuditQueueIsBounded`, `TestWebSaveThroughTheDaemon` |
| R14 | `go run ./tools/webbuild -check`, tools/webbuild `TestRealSourcesBuildCleanAndDistIsFresh`, `ui.test.mjs` "page addresses: /settings", lite `TestErrorKeysHaveTexts` |
| R15 | routerd `TestActionsNeverWaitForTheLoop`, `TestHungStickHoldsOneConnection` (no loop runs in any test of the actions) |
| R16 | runner `TestWebRunRowTrigger`; routerd `TestWebTestThroughTheDaemon` |
| R17 | `tools/router/build.sh` size step (section 4); lite `TestMemoryOfOpenConnections` (kept, passes); routerd `TestSaveHeapBound` |
| Q3 | budget `TestAdmit` (three web rows); runner `TestWebRunIsHeldToTheCaps` |
| D5 | runner `TestWebRunIsNotHeldByTheLine`, `TestStopOfAWebJobLeavesTheOthers`; routerd `TestStopOnlyThePagesJobs` |

Each check was seen to fail without its code: 42 one-line changes of the product code (the Origin check, the session
check, each body rule, the form's rules, the password re-check, the one-action gate, each rate limit, root's
switch, the lock by `bidir`, the strict override rules, each range, the address rules, the caps for a web run, the
row trigger, the audit queue's bound, the personal value in the audit line, the per-tick publish) each made a named
test fail.

## 3. Decisions where the brief left room, and where this differs from it

1. **Owner questions:** the brief's defaults. Q1 `all` when `enabled = true` and no `actions` line; Q2 the data stick
   only; Q3 a web run is held to the caps; Q4 the password with every change; Q5 probe targets not in this package.
2. **The page off means the actions off** (D1 says nothing for it): with `[web] enabled` not true, `actions` is `off`
   whatever the file says, so the override is not read and root's values hold.
3. **Order of a save's checks:** the rate limit is asked before root's switch (the brief: switch, then rate), so a
   request refused by its rate or as busy reads no file at all. A hammering client gets 429 where the brief's order
   gives 403 when the actions are also off.
4. **The page's own job in the record and the topic** (more than D6 names): `web_job_id` and `web_job_state`
   (`queued`, `running`, `done`) and `web_actions` are members of the record, and the `speed` topic carries `web_job`
   and `actions` beside `job_id` and `waiting`. Without them the page would have to guess from the runner's running id
   whether its queued test started, ended or timed out in the queue, and a reload would lose it.
5. **`/settings` subscribes to `line`**, not `speed` (it shows nothing of the speed topic).
6. **A save whose values are all the effective ones already** checks the password, writes nothing and counts as no
   change (no wear on the stick, no audit line).
7. **A change over a damaged or foreign override replaces it** (its content is not taken over): the owner's next
   save or reset is the repair.
8. **`GET /api/settings` needs `actions = all`** (with `test` it is 403): the server's address is shown only where
   the settings can be changed.
9. **A full queue of the runner is `409 busy`**, another action in work is `429 busy` (the brief names both `busy`).
10. **An empty server is refused from the page** (the schema allows it in the file); the reset is the way back.
11. **The logout takes no body any more** (R5, "a body on a route that takes none is refused"): a `POST /api/logout`
    with a body is 400. The shell sends none. `internal/web/login`'s end-to-end test was changed with it.
12. **`TestSaveHeapBound` leaves the settings read out.** The brief's 16 KiB did not count root's `nmb.conf`, which
    speedconf reads through a 64 KiB line buffer at every read (unchanged). The save itself (form values, the
    override's read and write, the audit line) allocates 11,824 B on amd64 and 8,304 B on linux/mips (QEMU user).
13. The override is read with a line buffer of 1,025 B (`parseWith`), as D2 asks.

## 4. Size and memory (measured 2026-11-30, go1.27.4, linux/mips softfloat, as `build.sh` builds)

| Figure | Base `76771b8` | With RT-WEB-2 | Budget |
| :--- | :--- | :--- | :--- |
| nmbd stripped | 5,570,751 B | 5,636,287 B (one 64 KiB step per read-only segment) | 5,701,632 |
| nmbd `xz -9e -T1` | 1,418,212 B | about 1,445,000 B (plus about 27 KB; the brief estimated 19 to 23) | 1,507,328 |
| writable LOAD segment (memory) | 206,148 B | 206,216 B | 262,144 |
| UI, shell with the largest first page, gzip | - | about 10.9 KB | 40,000 |
| UI, whole, one language, gzip | - | about 16.4 KB | 150,000 |

- The Go code is larger than the brief estimated: the text section grew by 62,340 B (routerd about 27 KB, speedconf
  about 22 KB, lite about 11 KB), not by 20 KB: softfloat MIPS code is large. The first compiling version was
  5,767,359 B stripped, **65,727 B over the budget** (three 64 KiB steps, text plus 74,304 B). It was cut by about
  12 KB of text (answers passed by pointer, one handler for the three actions without a body, a table instead of a
  map of errors, the store without closures) to two steps.
- **The margins are thin:** the text segment ends 4,556 B before its 64 KiB boundary and the read-only one 3,444 B
  before its own. A next package that adds 3.5 KB of tables or 4.6 KB of code moves the file by 65,536 B to
  5,701,823 B, **191 B over `BUDGET_STRIPPED`**: the orchestrator should expect to raise it with the next package.
- About 62 KB of the xz budget stay free.

## 5. Security review (skill nmb-security-review)

- **Outside inputs.** The body is bounded per route before it is read (`Content-Length` against the route's limit;
  twice, chunked or not a number is refused). The form's names come from a fixed list, each once, at most 10; every
  value but the password is refused with a control character, so no value can add a line or a section to the stored
  file. Each of the eight values passes the web's range, the engine's limits and the schema's typed check, and the
  file is written from canonical texts only. The override is untrusted at every read: at most 1,024 B, two sections,
  eight keys, no dropped or continued line, whole or nothing; a link, a folder, a second link or a larger file is
  refused by statefile's read. `[web] actions` is one of three words, else off.
- **Commands.** None are run.
- **Paths.** No path comes from a request. The one file is a fixed name in the folder the mount-checked stick handle
  opens; `webactions.go` and `websettings.go` name no path (`TestNoWriteBelowEtc`).
- **Root boundary.** Not crossed: nmbd writes nothing below `/etc`, no helper, no restart. Root's file decides
  whether the override counts, and the override cannot name `[web]`, a cap or the metered decision.
- **Auth.** Every new route needs a live session (`TestEveryRouteNeedsSession` walks the table); every POST needs
  its own Origin, also the old ones; a settings change needs the password again through the login's limiter (a
  failure counts for the lockout, a locked source is refused without a hash); the compare is the login's.
- **Secrets.** The password stays in lite (the daemon's actions get a function, not the bytes) and is cleared after
  the check; the audit lines and the record carry field names, counts and non-personal values, never the password,
  the token or the server's address (`TestAuditLineHasNoSecret`, `TestWebSaveThroughTheDaemon`). A session can read
  the server's address through `GET /api/settings` (brief 6.3).
- **Exposure.** No new listener, port or firewall change.
- **Updates and binaries.** Not touched.
- **Time.** Every limit is on the monotonic clock.
- **Found while writing, fixed:** an early version freed the one-action place of *another* request when it was itself
  refused as busy (the place was released by a request that never took it); `TestHungStickHoldsOneConnection` and
  `TestTwoWebRunsAtOnceGiveOneJob` hold it. No hole is left open that I know of.
- **Left as the brief accepts it:** plain HTTP (a save sends the password over the network once more); a stolen
  password can aim the tests at any IP address and port (12 changes an hour); an authenticated client can ask
  `GET /api/settings` as fast as it is answered: each one reads root's file and the stick (one at a time, the rest
  are 429).

## 6. For the shared files (not edited here)

- **`CHANGELOG.md`**, proposed lines:
  - Added: "Router web page: start a speed test and stop it from `/speed`, change eight speed settings on `/settings`
    (with the password again); the settings live in `web-settings.conf` on the data stick, never in `nmb.conf` or on
    flash; root's switch is `[web] actions = off | test | all`. Run on the PC and under QEMU user mode only."
  - Changed: "`POST /api/logout` with a body is refused (400)."
  - Security: "Every POST of the router web server is bounded per route before its body is read."
- **`WORK_STATUS.md`**: RT-WEB-2 implemented on `pkg/RT-WEB-2-impl`, waits for its verifier; not run on a device.
- **`spec/config/keys.json`**: a row `web.actions` (enum `off`, `test`, `all`; no default in the schema, the router
  reader's rule is "all while enabled"). Until then speedconf reads it without a generated row
  (`TestBadActionsValueIsOff` names the three words).
- **`KNOWN_PYTHON_FAULTS.md`**, three entries: `/api/speedtest/stop` answers "stopped" and stops nothing; the CSRF
  check is skipped when neither Origin nor Referer is sent; a body that is not JSON is run as an empty one.
- **`cmd/nmbd/main.go` (the help text) and the usage block of `docs/cli/nmbd.md`** still say "read-only web page";
  the help text is outside this package's files. Proposed: "Its web page (TCP port 8080) ...".
- **`tools/router/guest-steps.sh`**: a guest step that saves a setting and starts a test under the real filter (D11).
- **`tools/router/build.sh`**: see section 4 (the next package will need a higher `BUDGET_STRIPPED`).
- **`tools/privscan`** reads the raw bytes of the embedded `.gz` files: the first build of the Hungarian shell document
  held the letter E and two colons after it by chance (an IPv6 literal to the scanner) and `tools/scan.sh tree` failed. The Hungarian menu
  label was changed from "Beállítások" to "Mérési beállítások" (also the more exact one), which changed the stream.
  Any later text change can hit such a chance again; an allow rule for compressed files is the scanner's owner's call.

## 7. Not done, not verified

- Nothing on the router, in a system guest or under the seccomp filter (D11): a refused system call in the write
  path must show as `503 store_failed`; that was only tested with a folder made unwritable.
- The schedule's use of a saved value is tested at the settings read (`TestSavedSettingsReachTheSchedule`) and by the
  runner's own tests of "the settings are read at every evaluation"; no test waits a scheduled run after a save
  through the whole daemon.
- The translations of the 44 new texts were written by the implementer and not reviewed by a speaker of each
  language.

## 8. Fix round 2 (2026-12-02, branch `pkg/RT-WEB-2-r2`)

After the verifier's FAIL on `91eb711` (5 majors, 8 minors). int/2 `412413f` is merged in. The brief is changed
where the code changed (it says "round 2" at each place); sections 1 to 7 above describe the first round.

**Run on the PC and the build laptop (amd64, arm64 and arm v7 through binfmt, the race detector) and under QEMU
user mode (linux/mips softfloat) only. Nothing ran on the router, in a system guest or under the seccomp filter.**

| Finding | Fix | Tests |
| :--- | :--- | :--- |
| 1 merge | int/2 merged; speedconf keeps `[web] actions` and RT-BOT-1a's `[telegram]` reader (`keptAlone`) | the packages' own tests, `telegram_test.go` and `overlay_test.go` together |
| 2 size | stripped 5,636,287 B (budget 5,701,632, unchanged); brief section 5 has the breakdown | `tools/router/build.sh --no-test`: `router:size`, `router:mem` |
| 3 memory | one `speedconf.Reader` for the daemon: the files are looked at at every read, parsed only when their bytes changed; a parse without the 64 KiB line buffer and without index maps | speedconf `TestReaderSeesAnEditThatStatCannot`, `TestReaderEqualsAFreshReadAfterEveryChange`, `TestReaderParsesOnlyWhatChanged`, `TestReaderFileChangesBetweenHashAndParse`, `TestReaderIsSafeFromManyGoroutines`, `TestKeyRowsAreNeverChanged`; routerd `TestSaveHeapBound` (the real path, every action), `TestVerifyRealAllocationOfOneAction`; cmd/nmbd `TestRouterWebSettings` (the wiring) |
| 4 reset password | no code change was needed: the check was there; the tests were missing | routerd `TestResetNeedsPassword`, `TestResetWithWrongPasswordThroughTheDaemon` |
| 5 limits | a limit of all requests (8 in 10 s) in front of every file access; a start the runner refuses counts | routerd `TestRequestsThatReachTheFilesAreBounded`, `TestRefusedStartsCountInTheLimit`, `TestVerifyRefusedStartsAndReadsAreLimited`, `TestRefusedActionDoesNotHashOrWrite`, `TestWebRunRefusals` |
| 6 clock while a job runs | test only | routerd `TestGapCountsFromTheEndOfATest` |
| 7 body and form cleared | test only | lite `TestSettingsFormClearsBodyAndForm` |
| 8 check order | root's switch before every limit of an action (brief D8) | routerd `TestActionsOffComesBeforeEveryLimit`, `TestWebRunRefusals` (no runner and the actions off) |
| 9 files | brief section 8 lists every file | - |
| 10 equal value | decided: no change, not stored, counted in the limit (brief D3) | routerd `TestSaveOfEffectiveValues`, `TestSaveStoresOnlyWhatDiffers` |
| 11 bad word | one line at the start and one per later change of root's file with such a word | routerd `TestBadActionsWordIsLoggedOncePerChange`; speedconf `TestBadActionsValueIsOff` (a letter that only folds to an ASCII one is a bad word) |
| 12 login limiter | described in brief 6.3; no code | - |
| 13 names | the `Names` switch is removed: no build takes a name from the page | speedconf `TestNoNameIsAServerFromTheWeb` |

Each new check was seen to fail with its code changed back (16 changes of the code, each caught by tests named
above).

The verifier's three test files are copied in (`verify_rtweb2_test.go` in speedconf, routerd and lite). Changed
from the verifier's text, each named in the file: the two tests that reproduced findings are checks now (the
name's "Finding" is gone; the allocation test reads the settings once before the first action, as the daemon's
start does, and uses the bound of `TestSaveHeapBound`); addresses that are not reserved for documentation are
built instead of written, a 20 ms sleep became a wait for the other clients, and a time measurement was removed
(the gate's rules for test sources); `Encode` and `Parse` are called through map forms of the tests.

Behaviour that changed for a person (the manual has it): reading the settings and every other action share a
limit of 8 requests in 10 s; a start the runner refuses holds the next one back for 60 s; a save that changes
nothing counts as one of the 12 an hour; with the actions closed the answer is always `actions_off`; a second bad
`actions` word is logged again.

Not done, not verified in round 2: everything of section 7; the Reader on the board's own file systems (jffs2
overlay, vfat) was not run, its reason for comparing bytes instead of stat is from their documented time stamps;
the "held for good" figures of brief section 5 are estimates; `TestOutageEndsAtAStallOfTheProbe` (not this
package's) failed once under the race detector on the laptop.

## 9. Fix round 3 (2026-12-02, same branch)

After the recheck of `b74598c` (all 13 findings of round 1 closed; FAIL on one new major, a data race).

**Run on the PC and the build laptop (amd64, arm64 and arm v7 through binfmt, the race detector) and under QEMU
user mode (linux/mips softfloat) only. Nothing ran on the router, in a system guest or under the seccomp filter.**

| Finding | Fix | Tests |
| :--- | :--- | :--- |
| R2-1 data race | `enter` makes its answer under the lock | routerd `TestVerifyR2EnterAndLeaveAtOnce` under `-race`, 20 times, with the other concurrency tests |
| R2-2 one cookie holds every place | a share for every session: 4 requests in 10 s each, 32 of all 8 sessions; the server hands the daemon a number for the session with every action (`lite.Actions` is `Fields` and `Do(ActionRequest)` now) | routerd `TestEverySessionHasItsOwnShare`, `TestNewSessionsCannotMintRequests`, `TestOneSessionCannotHoldAnotherOutThroughTheDaemon`, `TestVerifyR2OneCookieDoesNotHoldEveryPlace`, `TestVerifyR2UnauthenticatedRequestsDoNotUseTheLimit`; lite `TestActionCarriesItsSession` |
| R2-3 size limit of the hash pass | the pass is a function of its own (`scan`); the size is compared too | speedconf `TestScanOfAFilesBytes`, `TestReaderComparesTheSize`, `TestVerifyR2ReaderOnOddFiles` |
| R2-3 a failed write | test only | routerd `TestWriteThatFailsIsStoreFailed` (a folder that is not empty stands where the file belongs) |
| R2-3 bad word once per change | test only | routerd `TestBadActionsWordIsNotedOncePerChange` |
| R2-4 first read after root's edit | the parse's line buffer is the file's longest line the dialect takes, not the file's size | speedconf `TestReaderParseCostsTheLongestLine` (run on mips; brief section 5), routerd `TestVerifyR2ColdAndWarmAllocation` |
| R2-5 refused requests and the record | a refusal is counted and asks for no record | routerd `TestRefusedRequestsAskForNoRecord`, `TestWebRunRefusals` |
| R2-5 shared slices | every answer of the Reader has its own slices, map and lost line | speedconf `TestReaderAnswersAreTheCallersOwn`, `TestVerifyR2ReaderAnswersShareNoSlices` |

13 changes of the new code back to the old behaviour were each caught by tests named above (the race is shown by
the race detector, not by such a change).

The verifier's round 2 test files are copied in (`verify_rtweb2_r2_test.go` in speedconf and routerd,
`verify_rtweb2_r2race_test.go`). Changed from the verifier's text, each named in the file: the two tests that
showed findings are checks (`...DoesNotHoldEveryPlace` with two sessions and a run of the owner alone;
`...AnswersShareNoSlices`); requests that were five or more of one session in one instant come from two
sessions; the two longest speedconf tests are cut into functions and their two skips are failures (the gate's
rules for test sources).

Not done, not verified in round 3: everything of sections 7 and 8; the CPU cost of 32 passes over root's file in
10 s was not measured on the board; lite `TestMemoryOfOpenConnections` on linux/arm (see the report of this
round).
