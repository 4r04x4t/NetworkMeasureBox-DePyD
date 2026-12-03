# Brief RT-WEB-2: actions from the router web page (start a speed test, change the speed settings)

Package RT-WEB-2 on `pkg/RT-WEB-2` from int/2 `fe5c8a9`. Analyst's brief: no component code. Owner, 2026-11-30:
"Changing settings or starting tests from the web page". Target: TP-Link TL-WR1043ND v1 (MIPS 24Kc, 32 MB RAM,
8 MB flash, OpenWrt 22.03), nmbd in ujail as uid 372 under its seccomp filter, GOMEMLIMIT 5 MiB, GOMAXPROCS 1.

What the image measures stays as it is (ping to four targets every 500 ms, outages, iPerf3 speed tests on a
schedule and on request). This package adds two ways to act on the speed tests from the page that RT-WEB-1 and
S-01r made read-only: (a) start a test now, (b) change eight speed keys. Nothing else becomes writable.

**Fix round 2 (2026-12-02, branch `pkg/RT-WEB-2-r2`, after the verifier's FAIL on `91eb711`)** changed this brief
where the code changed; each such place says "round 2": R6, R9, R17, D1, D3, D4, D8, section 5 (measured, no
longer an estimate), 6.3, 6.5 and section 8.

**Fix round 3 (2026-12-02, same branch, after the recheck of `b74598c`)**: every session has its own share of
the requests (D8 point 2, 6.3), the first read after root's edit is bounded by the file's longest line (section
5), a refused request asks for no status record, a settings read hands out no shared slices. Each place says
"round 3".

## 1. Reading table

| Source | Lines | Taken |
| :--- | :--- | :--- |
| `docs/briefs/RT-WEB-1.md` | 1-281, whole | server limits, four locks, parity table, size history (R11, R15) |
| `docs/briefs/S-01r.md` | 1-168, whole | login, limiter D4, CSRF 4.6, plain HTTP D5, file ownership D3 (R5, R6, R9) |
| `internal/web/lite`: `routes.go`, `auth.go`, `server.go`, `stream.go`, `request.go` | whole | route table, `originOK`, `maxBody` 256, `parseLoginForm`, stream steps (R4-R7) |
| `internal/web/lite/respond.go`, `view.go` | 1-70, 100-110, 186-195 / 1-200, 337-342 | `apiError`, CSP (`connect-src 'self'`, `form-action 'none'`), the `speed` topic |
| `internal/web/login`: `login.go`, `limiter.go`, `sessions.go` | whole | `Login`, `verify`, limiter, sessions (R9) |
| `internal/routerd`: `web.go`, `webresults.go`, `speed.go`, `speedrun.go`, `speedcli.go`, `routerd.go` | whole | wiring, `resultsGate`, runner verbs, the loop, tick 5 s (R1-R3, R12) |
| `internal/routerd/status.go` | 28-36, 160-205 | a record is published every third tick (15 s) or when dirty (R3) |
| `internal/routerd/measure.go` | 20-30, 105-145 (grep) | probe targets are fixed at the start (section 4, left out) |
| `internal/speed/runner`: `runner.go`, `verbs.go`, `job.go`, `lock.go`, `plan.go`, `status.go`, `schedule.go` | whole | `Submit`, person wait 600 s, 4 waiters, settings read at every evaluation, `settle` (R1, R2, R8) |
| `internal/speed/runner/row.go` | 100-115 | a skipped job changes the last result |
| `internal/speed/budget/budget.go` | whole | a person's run is admitted against the metered decision only (Q3) |
| `internal/speed/sched/sched.go` | 1-140, 190-195 | schedule keys, `IntervalOf` (0 means 60 min) |
| `internal/speed/iperf3/engine.go` | 50-57 | `RouterLimits`: 4 streams, 15 s (R7) |
| `internal/config/speedconf`: `speedconf.go`, `dialect.go`, `open.go`, `keys.go`, `fields.go`, `types.go`, `window.go` | whole | the schema-typed reader, `Lost`, `Sum`, `applyWeb` (R7, R8, R10) |
| `internal/config/speedconf/keys_gen.go` | 1-115 (rows read to column 400) | bounds of the eight keys; `iperf.target_host` is class personal |
| `cmd/nmbd/profile_router.go` | whole | `routerSpeed` reads the file at every call; no resolver wired; stick mount (R7, R10) |
| `tools/router/files/etc/init.d/nmbd` | whole | no mount namespace, `fsize` 16 KiB, `nofile` 64, run tmpfs 64 KiB / 32 names |
| `tools/router/files/lib/upgrade/keep.d/nmbd`, `package-files.txt` | whole | `/etc/nmb/` is kept by sysupgrade; the package's exact file list |
| `tools/router/build.sh` | 60-80, 118-161 | budgets, how sizes are taken (section 5) |
| `internal/speedstore/mount.go` | 40-71 | the mount-checked stick handle (R10) |
| `internal/statefile` (method list), `internal/sandbox/allow_linux_mips.txt` (grep) | names only | `WriteAtomic`; fsync, renameat, unlinkat are allowed already |
| `spec/files/openers.json` | whole | only C-01 writes `nmb.conf`; the names it guards |
| `spec/config/keys.json` `[web]` | key names 5311-5566 | no key for actions exists (section 9, item 3) |
| `web/pages.json`, `budgets.json`, `pages/speed/page.js`, `shell/shell.js` | whole / whole / whole / 140-170, 250-370 | page contract, `api`, login form, `fetch` POST |
| `tools/webbuild/check.go` | 14-60 | pages may not `fetch` or use timers (R3, R13) |
| `docs/cli/nmbd.md` | grep hits 6-111, 463, 532-744 | row `trigger` may be `web`; the manual's speed and web sections |
| Roadmap 4.4A (Python repository) | 157-176, whole | points 1, 4, 6, 10 (R3, R13, R14) |
| Roadmap Quality Bar 7 | 586-593 | inputs validated, auth on every endpoint, CSRF, fail closed (R4-R6) |
| `NATIVE_WORK_PLAN.md` rows S-01, S-02..n, U-01, U-02..n | 188-191 | this is the router-minimum of S-03 (speed API) and one U page |
| Python `nmb/web/server.py` | 1399-1540, 1603-1700, 1810-1812, 2057-2110 | `/api/speedtest`, `/api/speedtest/stop`, `/api/speedtest/schedule`, `/api/iperf/run` (section 3) |
| `KNOWN_PYTHON_FAULTS.md` | KF-0077, KF-0242, KF-0273, KF-0387 (entries read) | R4, R8, R2 |

Not read, said plainly: plan section 2.2 and the roadmap's *Generic First*, *Phase 0*, 6B.5, 6B.7 and porting plan 7D
were not re-read for this brief (RT-WEB-1 and S-01r cite them and are the base here); `docs/TESTING.md` rows; the
Python tests in `tests/`; the Python commit id (git outside the worktree is closed to this agent: the working
tree of 2026-11-30 was read; the fault register cites `server.py@ad3758c`). The implementer reads plan 2.2 before
the first line of code.

## 2. Requirements trace

| Id | Requirement | Source | Design | Test (named) |
| :--- | :--- | :--- | :--- | :--- |
| R1 | A logged-in page can start one speed test now; the runner's own rules decide (one job at a time, at most 4 waiting, a wait of at most 600 s, no server: refused) | task (a); `runner.Submit`, `lock.go` | D5, 6.3 | `TestWebRunUsesTheRunner`, `TestWebRunRefusals` |
| R2 | The measurement lock or a queue place is taken before the request is answered (KF-0387) | KF-0387 | `SubmitFrom` under `r.mu` | `TestTwoWebRunsAtOnceGiveOneJob` |
| R3 | Progress reaches the page through the existing stream, no timer in the page, no second stream | task (a); 4.4A-4 | D6 | `TestSpeedTopicCarriesTheJob`, `TestWebJobPublishesEveryTick`, `ui.test.mjs` "a started test" |
| R4 | Every action is a POST with `Origin` == `http://` + `Host`; a missing Origin is refused (Python accepts it) | task; QB 7; KF-0077 | existing `originOK`, the route table | `TestEveryPostNeedsOwnOrigin` (walks the table), `TestActionRoutesNeedSession` |
| R5 | Body limits per route; a body on a route that takes none is refused | task | D7 | `TestBodyLimitPerRoute`, `FuzzReadRequest` (extended), `FuzzParseForm` |
| R6 | Rate limits on every action, the read of the settings too, on the daemon's clock; a refused request costs no hash and no write, and at most 4 requests in 10 s of one session, 32 of all sessions, reach a file or the runner (round 2: root's switch is checked before an action's own limit, D8, so the bound on file reads is a limit of the requests in front of it; round 3: a share for every session) | task; RTWEB-R15 | D8 | `TestActionRateLimits`, `TestRefusedActionDoesNotHashOrWrite`, `TestRequestsThatReachTheFilesAreBounded`, `TestEverySessionHasItsOwnShare`, `TestNewSessionsCannotMintRequests`, `TestOneSessionCannotHoldAnotherOutThroughTheDaemon`, `TestVerifyR2OneCookieDoesNotHoldEveryPlace`, `TestActionCarriesItsSession` (round 3), `TestRefusedStartsCountInTheLimit`, `TestGapCountsFromTheEndOfATest`, `TestActionsOffComesBeforeEveryLimit` |
| R7 | A settings change is validated by the schema rows of speedconf, by the engine's limits and by the web's own narrower ranges; nothing is clamped; the first bad field refuses the whole change | task (b); KF-0242 | D3 | `TestWebKeysAreSchemaRows`, `TestSaveRefusesEachBadValue` (table), `TestSaveIsAllOrNothing`, `FuzzCheckWebValue` |
| R8 | Validate first, then write, then every reader sees it: the schedule and the next job use the new values without a restart | task (b); KF-0242 | D4 | `TestSavedSettingsReachTheSchedule`, `TestSettleCoversTheOverride` |
| R9 | The password again for every settings change, a reset too, through the login's limiter; never for reading | task | D9 | `TestSaveNeedsPassword`, `TestResetNeedsPassword`, `TestResetWithWrongPasswordThroughTheDaemon` (round 2), `TestConfirmCountsInTheLimiter`, `TestConfirmMakesNoSession`, `TestSettingsFormClearsBodyAndForm` |
| R10 | nmbd never writes root's `nmb.conf`; the web's values live in a daemon-owned file on the data stick, never on flash; no stick: no change | task (b); owner's rule (never on flash) | D1, D2 | `TestOverrideOnlyOnTheMountedStick`, `TestNoWriteBelowEtc` (source test), `TestNoStickRefusesSave` |
| R11 | Root keeps the last word: `[web] enabled` and `[web] actions` are read from root's file only; with actions off the override is not read at all; a key outside the allow-list never comes from the override | task (b) | D1, D2 | `TestOverrideCannotSetWebOrCaps`, `TestActionsOffIgnoresOverride`, `TestBadActionsValueIsOff` |
| R12 | A damaged or foreign override is ignored whole (root's values hold) and says so in the record | fail closed, QB 7 | D2 | `TestBadOverrideIsIgnoredWhole` (table: unknown key, bad value, lost line, too big, a link, a folder), `FuzzReadOverride` |
| R13 | One audit log line per accepted change and per started or stopped test: key names, never the password, the token or a personal value | task; QB 7 | D10 | `TestAuditLineHasNoSecret`, `TestAuditQueueIsBounded` |
| R14 | Every new text has a key in all 11 languages; the page has a real address `/settings` | 4.4A-6, -10; nmb-ui-text | section 7 | `webbuild -check`, `TestRealSourcesBuildCleanAndDistIsFresh`, `ui.test.mjs` "page addresses" |
| R15 | Measuring first: no action can hold the daemon's loop; at most one web goroutine can wait on the stick | goal-is-measuring; RTWEB-R15 | D8, 6.5 | `TestActionsNeverWaitForTheLoop`, `TestHungStickHoldsOneConnection` |
| R16 | A row of a test started from the page says `trigger: web` | `docs/cli/nmbd.md` 550 | D5 | `TestWebRunRowTrigger` |
| R17 | Fits the board: budgets of section 5 | RTWEB-R11 | section 5 | `tools/router/build.sh` size step, `TestMemoryOfOpenConnections` (kept), `TestSaveHeapBound` (round 2: on the daemon's real settings read, every action), `TestReaderParsesOnlyWhatChanged`, `TestReaderSeesAnEditThatStatCannot`, `TestReaderEqualsAFreshReadAfterEveryChange` |

## 3. Python behaviour ported, and what is left out

Reference: `nmb/web/server.py` `do_POST`.

| Python | Here | Why |
| :--- | :--- | :--- |
| `POST /api/speedtest` starts a cycle in a thread, `trigger="web"`, `force=True`; busy is a flag set later by the thread | `POST /api/speed/run`; the lock is taken before the answer | **Python is wrong** (KF-0387): two requests can both start |
| `force=True` skips the gates of a scheduled run | Q3: the data caps apply to a web run (recommended) | a web session is weaker than root over ssh |
| `POST /api/speedtest/stop` sets a flag and stops nothing | `POST /api/speed/stop` cancels the jobs the page started | **Python is wrong**: it answers "stopped" while the test runs on. Proposed fault entry (section 9) |
| CSRF: `Origin` or `Referer` compared with `Host` only when one is present | Origin required and equal | **Python is wrong**: a POST without both headers passes. Part of KF-0077; proposed as its own entry |
| A body that is not JSON becomes `{}` and the handler runs | form body, exact field names, anything else 400 | fail closed |
| `/api/speedtest/schedule`: values clamped (`max(3, min(60, ...))`), bad ones silently skipped, settings changed in memory before all are checked, then saved to `nmb.conf` | refuse, never clamp; all checked before one is stored; stored in the override, not `nmb.conf` | KF-0242; speedconf's rule "nothing is clamped" |
| Engine choice, Ookla server, cron text, idle gate, mixed engines, UDP, extra servers, interface choice, port check | **left out** | the router build has one engine (iPerf3 over TCP), no cron, no traffic gate; extra servers stay root's (a list of hosts from the web widens what a stolen password can aim at) |
| `/api/iperf/run` with host, port, duration from the request body | **left out** | a test against a host named in the request is a scanner; the page starts the configured servers only |
| `/api/config` (every key), backup upload, terminal, mode, MAC, kill, purge | **left out** | not measuring; full build (S-02..n) |
| Probe targets from the page | **left out now** (Q5) | not cheap: the target list is a constant of the profile, fixed in the engine and the minute recorder at the start; a change needs a daemon restart and a new reader of `[probe]` |

## 4. Design decisions

**D1. Root's switch: `[web] actions` in `/etc/nmb/nmb.conf`** (`off`, `test`, `all`), read with `[web] enabled`
by speedconf from root's file only. `test`: starting and stopping tests. `all`: also settings. A value that is not
one of the three words is `off` and one warning line (round 2: one line at the start and one for each later
change of root's file that has such a word, whoever read it: `TestBadActionsWordIsLoggedOncePerChange`; the
logger's own rule folds the same line within 60 s into a count). No key: Q1 (recommended `all`). The file is root's and
nmbd cannot write it, so no session and no fault in nmbd can widen this. It is read at the start and at every
settings read (root can close the actions without a restart: at most 5 minutes, the schedule's recheck; an action
request reads it fresh).

**D2. The web's values live in `web-settings.conf` in the data stick's folder** (`/mnt/nmb-data/nmb`), written
with `statefile.WriteAtomic` through the mount-checked handle of `speedstore.Mount.Open` (another device than
`/mnt`, vfat), at most 1,024 B, in the nmb.conf dialect, sections `[iperf]` and `[speedtest]` only.
- Why the stick and not `/etc/nmb`: nmbd writes nothing on flash today (owner's rule for the usage file). A
  daemon-owned folder on the 8 MB flash would give a faulty or taken-over nmbd a place to fill the overlay; the
  stick is where nmbd writes already. Cost: no stick, no settings change (`503 no_data_stick`); a pulled stick
  puts root's values back at the next read. Q2.
- Reading: `speedconf.ReadMerged(src, overlay)` reads root's file as today, then, only when actions are `all`
  and the stick is mounted, the override. The override is taken only whole: every key in the allow-list of D3,
  every value passing D3, no dropped line (`Lost`), no multi-line value, a regular file of uid 372 with one
  link. Otherwise none of it is applied and `Settings.Override` says `refused` with a code. States for the
  record (`web_settings`): `none`, `applied`, `refused`, `off`, `no_stick`.
- A key of the override replaces root's value of that key; every other key, `[web]`, `[data_cap]`, `[isp]`,
  the quiet window, the jitter and `extra_servers` are root's alone.
- `Settings.Sum` mixes the override's bytes in, so the schedule's rule "no test on settings that were not read
  the same twice" (`settle`, 10 s) covers a half-written override too.
- The override is read with a line buffer of its own size (the 64 KiB line buffer of the nmb.conf read is not
  allocated a second time).
- Root undoes everything with `rm /mnt/nmb-data/nmb/web-settings.conf` or `actions = test`. The file's name does
  not contain `nmb.conf`, so `spec/files/openers.json` (C-01 is the one writer of nmb.conf) is not touched; when
  C-01 lands, its store replaces this file.

**D3. The allow-list and its ranges** (one table in speedconf, each row bound to its generated schema row; the
web's range is never wider than the schema's):

| Field of the form | Key | Accepted from the web |
| :--- | :--- | :--- |
| server | `iperf.target_host` | an IP literal; not loopback, unspecified, link-local or multicast. A name is refused `name_not_resolved` in every build (round 2: the switch that let a build with a resolver take names is removed. A name can resolve to the box itself or to another address at every test, and nothing here checks the resolved address; a build that wants names from the page must check where it resolves. `TestNoNameIsAServerFromTheWeb`) |
| port | `iperf.target_port` | 1-65535 |
| duration | `iperf.duration` | 3 to the engine's `MaxDuration` (15 s on the router; the schema allows 60, the engine would refuse every test) |
| streams | `iperf.parallel` | 1 to the engine's `MaxStreams` (4) |
| direction | `iperf.auto_direction` | `both`, `download`, `upload`; refused `locked_by_file` while root's file sets `bidir = true` |
| schedule on/off | `iperf.automated_enabled` | bool |
| interval | `speedtest.iperf3_interval_min` | 15-10080 (the schema's 0 means 60 and is not offered; under 15 minutes is root's to set) |
| daily cap | `speedtest.daily_data_limit_mb` | 0 (none) to 1e8, the schema's float form |

Only the fields present in a request are checked and stored; the others keep their place (override or file).
`POST /api/settings/reset` removes the override.

Round 2, decided: **a value equal to the effective one is no change.** It is checked like every value, it is not
stored, and its source stays what it was (file or default), so root's later edit of that key still counts; the
page sends only the fields the owner changed. A save of such values alone writes nothing and has no audit line,
answers 200 with the values, and counts in the settings' limit like a save that wrote: its password was checked
(`TestSaveOfEffectiveValues`).

**D4. Applied live, no restart.** `cmd/nmbd` `routerSpeed().Config` becomes the merged read (round 2: through
one `speedconf.Reader`, which looks at both files at every read and parses again only what changed; section 5). The runner reads
the settings at every evaluation and at every job (KF-0242 is already met there), so a saved value holds for the
next person's job at once and for the schedule at its next evaluation (at most 5 minutes, plus `settle`). The
answer of a save carries the effective values; the record's `speed_interval_s` follows at the next evaluation.
No kick of the schedule's timer (a runner change for seconds of latency is not worth it).

**D5. Starting a test.** `runner.SubmitFrom(origin)` (today's `Submit` is `SubmitFrom(OriginPerson)`), new
`budget.OriginWeb`: queued and waited for like a person's job, not held by the line state or the quiet window,
row trigger `web`, engine trigger person; admitted against the caps per Q3. routerd calls it on the request's
goroutine (the runner's methods are safe from any goroutine and never wait for the loop). `runner.Job(id)` is
exported for the daemon. Stop: `runner.Stop(id)` for the ids the page started (the last 4 are kept); never
`Stop(0)`, so a session cannot cancel a scheduled or an ssh test.

**D6. Progress.** The `speed` topic gains `job_id` and `waiting` (from `speed_job_id`, `speed_waiting`, already
in the record). While a job the page started is not done, `webTick` marks the record dirty, so it is published
at every tick (5 s) instead of every third; one more publish after its end. The page shows queued, running, and
the result (the topic's `last`), and reloads the list as it does today. No percentage: the runner has none, and a
page timer is refused by the build.

**D7. Routes** (all need a session; POSTs need the Origin; the table gets a `body` limit per entry, read before
the body):

| Route | Body | Answers |
| :--- | :--- | :--- |
| `GET /api/settings` | - | the eight values, each with its source (`file`, `web`, `default`), its range, `locked`; `actions`; the override's state |
| `POST /api/settings/save` | form, at most 1,024 B, fields `password` and the eight names, each once | 200 values; 400 `invalid` with `field` and the reader's code; 401 `reauth_failed`; 403 `actions_off`; 429; 503 `no_data_stick`, `store_failed` |
| `POST /api/settings/reset` | form, at most 512 B, `password` | as save |
| `POST /api/speed/run` | none (a body is 400) | 202 `job_id`, `queued`; 409 `busy`, `not_configured`, `already_asked`; 403; 429 |
| `POST /api/speed/stop` | none | 200 `stopped` ids; 403; 429 |

The form parser of the login is made general (`parseForm`: at most 10 fields, names from a fixed list, a name
twice is refused, values percent-decoded, no control character) and the login keeps its own rule (one field).

**D8. Rate limits** (monotonic clock; state in routerd, under 1 KB), in the order they are checked (round 2):
1. one action at a time (a second one while the first is in work: `429 busy`); this also bounds what a hung
   stick can hold to one connection;
2. all five routes together, `GET /api/settings` too (round 3): of one session at most **4 requests in any
   10 s** get further, and of all sessions together at most **32** (`429 rate_limited` with the wait). Only those
   read root's file, open the stick or reach the runner; a request refused here or as busy costs no file access.
   A session is told apart by a number the server makes from its cookie (a hash, never the token; in no log line
   and no record). The daemon keeps 8 shares, as many as the login keeps sessions (S-01r `MaxSessions`; a test
   holds the two together), so 32 is every session's whole share and holds no live session back; a session
   that is not known takes a share never used, or the one that asked longest ago;
3. root's switch, read fresh: `403 actions_off` comes before every limit below (a session learns nothing about
   the page's test or the last change while the actions are closed);
4. the action's own limit:
   - settings: at least 10 s between accepted changes, at most 12 in an hour; a save that changes nothing
     counts (D3), a refused one (bad value, wrong password) does not: the login's limiter holds those;
   - test: none while a job the page started is not done (`409 already_asked`), at least 60 s after its end
     and between two starts, at most 6 in an hour. A start that gets to the runner counts whatever the runner
     answers: one it refuses (`not_configured`, queue full, stopped) holds the next one back like one it took;
   - stop: at most one in 5 s (asked for, not only accepted).
Order of the checks of a save after the session: busy, the limit of all requests, actions switch, the
settings' limit, body form, every value (D3), stick present, password (D9), write. So nothing before the
password costs a hash, and a wrong field leaks only what `GET /api/settings` shows a session anyway.

**D9. Password again.** `lite.Auth` gains `Confirm(peer, token, password)`: the session must be live, then the
same path as a login (limiter per source and global, one hash at a time, about 0.6 s on the board), and no new
session. A failure counts as a login failure of that source. Cheap: about 40 lines, no new state. Q4 names the
cost: the password crosses the plain-HTTP network once more per change.

**D10. Audit.** Web goroutines may not use the loop's logger, so routerd keeps a queue of 8 lines (as the
runner's log queue) that `webTick` writes: `web_settings_changed` (`keys`: the names changed; values of the
non-personal keys; never `iperf.target_host`'s value, never the password or token), `web_settings_reset`,
`web_test_started` (`job_id`), `web_test_stopped`. A full queue drops and counts. Refusals are counters in the
record only (`web_action_refused`, `web_reauth_failed` is the login's `web_login_failed`), never a line per
request. Record members: `web_actions` (off, test, all), `web_settings` (D2), `web_settings_changes`,
`web_tests_started`.

**D11. No new process, capability, system call or jail change is expected.** The write path is statefile's on
the stick (fsync, renameat, unlinkat are in the filter for the usage file). Only a start on a mips kernel proves
it (QEMU user mode does not enforce the filter); a refusal must show as `503 store_failed` and one line, and
measuring goes on.

## 5. Size and RAM (round 2: measured, 2026-12-02, go1.27.4, `tools/router/build.sh --no-test` on the PC)

| Figure | int/2 `412413f` | int/2 with `91eb711` merged, before round 2 | Round 2 | Budget |
| :--- | :--- | :--- | :--- | :--- |
| nmbd stripped | 5,636,287 B | 5,767,359 B (over) | **5,636,287 B** | 5,701,632 |
| nmbd `xz -9e -T1` | 1,413,900 B | 1,453,360 B | **1,447,504 B** (59,824 B left) | 1,507,328 |
| writable LOAD segment (memory) | 206,020 B | 206,056 B | 221,924 B | 262,144 |
| text segment | 3,038,464 B | 3,098,652 B | 3,076,080 B | ends 4,112 B before its 64 KiB step |
| read-only segment | 2,379,092 B | 2,442,016 B | 2,415,020 B | ends 9,812 B before its 64 KiB step |

Round 3 (2026-12-02, the same build): stripped **5,636,287 B**, xz **1,447,828 B** (59,500 B left), writable
segment 221,928 B, text 3,077,244 B (2,948 B before its step), read-only 2,416,104 B (8,728 B before its step).
The shares of the sessions, the answers' own slices and the pass over root's file added 1,164 B of text; the
five action methods became one.

- **Why the stripped size moves in steps.** The file is three segments, each laid out on a 64 KiB boundary: its
  size is 64 KiB times (text steps + read-only steps + 2) plus 191 B. One step more is 5,701,823 B: 191 B over the
  budget. So the budget holds only while neither the text nor the read-only segment needs one step more than
  int/2's. The merge needed one more of each (text 18,460 B and read-only data 17,184 B past their steps).
- **What the merge added, by symbol** (`go tool nm -size`, int/2 against the merged binary): text 60,188 B, all of it
  this package's own code and no new library package: `internal/routerd` 27,144, `internal/config/speedconf`
  16,608, `internal/web/lite` 10,820, `main` 2,056, generated struct comparisons 1,404, `strconv.FormatFloat` 688,
  `internal/web/login` 600, `net/netip` 392, runner 364. Read-only data 62,924 B: the line table of that code
  33,216, the embedded UI 16,079 (settings page, 11 text bundles, the larger shell bundles and manifest), type
  data 7,880, strings and tables 5,700.
- **What round 2 cut** (text now 37,616 B over int/2 instead of 60,188, with the new limits, the Reader and the
  bad-word line in it):
  - the schema rows of speedconf (`keys_gen.go`) were a literal inside a function, built by code at every read:
    9,956 B of text and the rows on the heap each time. They are static data now (14,432 B in the data segment,
    which has room: 86,624 B of its 131,072), and so are the key names;
  - small steps used at many places are kept out of line (`//go:noinline`): the actions' lock, limit and audit
    steps, `lite.code` (13 call sites), `lite.lookup`, `speedconf` hash and row lookup, the profile's
    `routerMount` and `routerWebSettings`. Inlined, each copy cost more than the call;
  - the actions are one entry with a switch instead of a closure per action; the table of the eight keys is a
    constant array with a kind per row instead of two closures per row; the override file is written by string
    concatenation; errors of an action are one static table and one write path;
  - no generated comparison code for `lite.ActionAnswer`, `lite.speedView`, `speedconf.Override`, the table's
    row and the daemon's `webSeen` (a zero-size field makes them not comparable); `FormatFloat` is no longer
    linked (`AppendFloat` was there already); the `Names` switch of the limits is gone (D3).
- **Room left** is small and is the next package's to watch: 2,948 B of text and 8,728 B of read-only data (round
  3) before the next 64 KiB step, either of which puts the file 191 B over `BUDGET_STRIPPED` (section 9, item 1). The xz
  figure, the one the flash depends on, has 59,824 B left.

RAM (measured on linux/mips under `qemu-mips-static`, with the daemon's real settings read on real files:
`TestSaveHeapBound`, `TestReaderParsesOnlyWhatChanged`, `TestReaderParseCostsTheLongestLine`,
`TestVerifyR2ColdAndWarmAllocation`; round 3 figures, after every answer of the Reader got its own slices):

| What | Allocated before round 2 | Round 2 | Round 3 |
| :--- | :--- | :--- | :--- |
| `GET /api/settings` | 122,624 B | 1,141 B | 1,240 B |
| a save that writes | 234,928 B | 10,698 B | 10,950 B |
| a save of the effective values (nothing written) | not measured | 6,282 B | 6,498 B |
| a reset | not measured | 2,630 B | 2,839 B |
| a start, with the runner's own settings read | not measured | 1,440 B | 1,620 B |
| a stop | not measured | 810 B | 900 B |
| a settings read that finds both files unchanged (the runner's at every evaluation, too) | about 122 KB | 168 B | 256 B |
| the settings read after root changed its file (one parse), lines of ordinary length and no long continued value, whatever the file's size (measured up to 600 KB; a value continued over many lines costs more, see below) | about 122 KB | 7,382 B for a small file, up to 64 KiB more for a large one | 5,432 to 5,730 B |
| the same with one line of 4,300 B (no valid value of this reader is longer) | | | 10,216 B |
| the same with one line of the dialect's limit, 64 KiB: **the worst case** | | | 79,080 B |
| `GET /api/settings` as the first request after root's change (9.8 KB file) | | | 6,760 B |

- **Bound: 16 KiB allocated per action on the board** (the first brief's figure; it holds on the real path, the
  largest action being 10,950 B). `TestSaveHeapBound` measures every action against it with nothing replaced; on a
  64-bit machine, where the gate runs the test too, the bound is twice that.
- **The first read after root edits its file (round 3).** Whoever reads first pays the one parse, a web request
  too. Its line buffer is the longest line of the file that the dialect takes, found by the pass that hashes the
  file; it is not the file's size and not the dialect's 64 KiB. So the parse costs 5.4 to 5.7 KB whatever the
  file's size, and a request that pays it stays under the 16 KiB bound for every file whose longest line is at
  most about 4,300 B (longer than any valid value of this reader). Proven worst case: root's file has a line of
  the dialect's limit (64 KiB; a longer one is dropped by the dialect and needs no room): 79,080 B once, at the
  first read after that edit. No request can cause it: only root's edit of root's file does, once per edit, and
  a session cannot change that file. The dialect's limit itself (F-04a 3.1) is not this package's to lower.
  Not covered by those figures (round 4, R3-1): the dialect joins a continued value line by line, so a value of
  root's file continued over many lines costs more than its longest line, growing with the square of the lines;
  that is root's own file and the dialect's repair is a separate task.
- **The stick's override (round 4, R3-1).** It is the only parse a request can be made to pay for (whoever can
  write the stick plants it). Its parse is strict and stops at the first line that refuses the file, before
  anything after it is read or joined: the first continued line (`multiline`), the first dropped line, the first
  key the page may not set (`unknown_key`, not kept), the first repeated key. The worst planted override of
  `TestVerifyR3HostileOverrideAllocation` (a 1 KB file of each hostile shape, a continued value of 336 lines
  among them, which cost 124,544 B before) makes one `GET /api/settings` allocate 7,328 B on mips (QEMU user
  mode), under the 16 KiB bound.
- How: one `speedconf.Reader` for the daemon (D4). At every read it opens root's file with all the checks of a
  read, passes over its bytes once through a 512 B buffer (sum, size, longest line) and parses again only when
  state, reason, sum or size differ from the kept parse; the override (at most 1,024 B) is read whole and
  compared byte by byte. Not by the file's stat: the flash file system stamps whole seconds and the board has no
  battery clock, so an edit in place that keeps the size within one second would look unchanged
  (`TestReaderSeesAnEditThatStatCannot` makes exactly that edit). Root's switch therefore holds at the very next
  request. No index maps of the key table are built. Every answer has its own slices, map and lost line (round
  3: `TestReaderAnswersAreTheCallersOwn`).
- **The limits and the memory (round 3).** 8 sessions (the login keeps no more) with 4 requests in 10 s each are
  32 requests in 10 s at the very most that get past the limit. Only one action is in work at a time, so what is
  held at once is one action's allocation, at most 10,950 B (plus 79,080 B once after an edit by root as above),
  never the product; the product is what the collector has to take away: at most 32 x 10,950 B = 350 KB of
  garbage in 10 s, 35 KB a second, under the 5 MiB limit of the Go heap (`GOMEMLIMIT`). The shares themselves
  are 8 fixed places of about 80 B (estimated from the types). A login makes a new session and so a new share:
  it needs the password, the login's limiter lets at most one password check a second through, and the ceiling
  of 32 holds whatever number of sessions asks (`TestNewSessionsCannotMintRequests`: 300 new sessions in one
  window, 32 requests served); a cookie alone cannot make a session.
- Held for good (estimated from the types, not measured): the Reader's two parsed settings, the override's
  bytes and its buffer, about 4 KB; two tables of the eight keys (the Reader's and the actions'), about 5 KB;
  the actions' state under 2 KB. Measured: 14,968 B more in the data segment for the static key table (above).
- CPU: a save costs one hash (0.6 s, spaced by the login's limiter); at most 12 an hour. A request that gets
  past the limit passes over root's file once: at most 32 in 10 s. Not measured on the board; with a file of a
  few KB it is nothing, and only a root file near the 1 MiB limit with all eight sessions asking without end
  would make it a load (root's file, root's remedy).

## 6. Security

**6.1 Inputs.**

| Input | Validation | Privilege |
| :--- | :--- | :--- |
| POST body | per-route limit before reading; form type; fixed names, each once; percent-decoding strict; no control character | none |
| the eight values | schema row, engine limits, web range (D3); refused, never clamped | none |
| password field | 10-128 bytes as the login; cleared after the hash; never logged | none |
| `Origin`, `Host`, cookie | as S-01r (unchanged code path, now walked for five more routes) | none |
| `web-settings.conf` | untrusted at every read (vfat has no owners; the stick can be edited in another machine): allow-list, D3, whole or nothing, 1,024 B | nmb reads and writes |
| `[web] actions` | three words, else off | root writes, nmb reads |

**6.2 Root boundary.** Not crossed. nmbd gets no write access to `/etc`, no new file on flash, no helper, no
ubus call, no restart of itself. Root's file decides whether the override counts. The override cannot name a
key outside eight speed keys: not `[web]`, not the caps of `[data_cap]`, not the metered decision.

**6.3 What a stolen session (cookie) can do.** Before: read the pages. Now also: read the test server's
address and port (`GET /api/settings`); start tests, at most 6 an hour, under the data caps (Q3); cancel tests
the page started. It cannot change a setting (no password), cannot cancel scheduled tests, cannot raise a cap.
Worst case in data: 6 tests an hour of at most 15 s per direction, stopped by `daily_data_limit_mb` and
`[data_cap]` when set, and refused on a metered link without a decision.

The limits a cookie is held to, and what it can use up (all on the daemon's clock, D8; round 3):
- of its session at most 4 requests in any 10 s, of all five routes together, reach root's file, the stick or
  the runner (1,440 an hour; each is one pass over root's file and one read of at most 1 KiB from the stick);
  every other request of it is answered `429` before any file is looked at;
- **a session's share is its own.** The recheck of round 2 showed that one cookie asking fast enough took
  every place of a limit shared by the page and kept the owner out of all five routes for as long as it went
  on. Now the owner's session is served exactly as when it is alone, whatever another session sends
  (`TestVerifyR2OneCookieDoesNotHoldEveryPlace`, `TestOneSessionCannotHoldAnotherOutThroughTheDaemon`). All
  sessions together are held to 32 in 10 s, which is the whole share of the 8 sessions the login keeps;
- what a cookie can still hold up, shortly: one action is in work at a time, so a request beside another one
  is answered `429 busy` and asked again a second later; and the limits that bound the data and the stick are
  the page's, not a session's: 6 starts an hour and one in 60 s (taken or refused by the runner), one stop in
  5 s. A cookie can use up the starts, and the owner's start from the page is then told to wait, at most an
  hour. It cannot use up the settings' limit (a change needs the password). Measuring, the schedule and
  `nmbd --speedtest` over ssh are held by none of them;
- new sessions: only a login makes one, with the password, at most one a second (the login's limiter). Whoever
  has the password can fill the ceiling of 32 with sessions of its own and so make others wait, and can end
  the owner's session by logging in 8 times (S-01r keeps 8 and ends the oldest): that is what the password
  already gives (6.4), and root's remedy is a new `--web-password`;
- the effect of S-01r's limiter (verifier's finding 12, not changed here): a wrong password sent with a save or
  a reset counts as a failed login of the sender's address. After 3 failures that address waits 2 s, doubled
  at each further one up to 15 minutes, for a login as for a change. 20 failures of all addresses within 10
  minutes pause every password check for 60 s, the owner's login too; one address alone cannot get there (its
  own waits allow about 11 failures in 10 minutes), two or more with the cookie can, again and again. While a
  check runs (about 0.6 s) another one is answered `429 login_busy`. A cookie can so delay the owner's login
  and changes by a minute at a time; it cannot guess faster than a login can, and root's `--web-password`
  over ssh is not held.

**6.4 What a stolen password can do** (plain HTTP: whoever sees a login or a save on the wire has it). Now also:
aim the tests at any IP address and port (the box then opens TCP connections there: a slow reachability oracle
through the rows' reason codes, 12 changes an hour; real traffic only to a host that speaks iPerf3), switch the
schedule on at 15 minutes, set the daily cap to none. It still cannot: change `[data_cap]` or the metered
decision, open the port wider, turn anything on that root turned off, write outside one 1 KiB file on the stick,
run a command. Root's remedy: `actions = test` or `off`, a new `--web-password`, remove the file. The page's
hint (`login.hint_plain_http`) is repeated on the settings form.

**6.5 Measuring first.** Actions run on the connection's goroutine; none calls into the loop. The stick is
touched by at most one action at a time; a stick that hangs holds one of 8 connections until it answers and
every other action is `429`. The schedule's own settings read gains one small file read per evaluation, on the
runner's goroutine as today. Round 2: the readers share one `speedconf.Reader`, which holds its lock while it
reads; a stick that hangs under a web action's read holds the runner's next settings read too, as the stick
would hold that read itself. The loop reads the settings at the start only. Round 3: a refused request
(a limit, root's switch, busy, a bad value) is counted and asks for no status record, so a flood of them cannot
have a record published at every tick; the count is in the next record that is published anyway.

**6.6 Attack tests required** (each must be seen to fail with its check removed):
1. POST to each of the five routes without Origin, with `null`, with another host, with `https://`: 403.
2. Each route without a cookie, with an expired one, with a logged-out one: 401; nothing written, no job.
3. Save with a right session and a wrong password: 401, limiter counts, file unchanged; the 4th try is locked.
4. Body one byte over the limit; `Content-Length` twice; a body on `/api/speed/run`; chunked: refused.
5. Field outside the list (`web.enabled`, `data_cap.wired_mb`, `iperf.extra_servers`), a field twice, a value
   with CR, LF, NUL or `%0a`, a value that would add a line or a section to the file (`5201%0a[web]`): 400, file
   unchanged.
6. Each value at both edges and one past them; a host name; loopback, `0.0.0.0`, `169.254.1.1`, `::1`, a zone.
7. An override planted on the stick with `[web] enabled = true`, a cap key, an unknown key, a value out of range,
   a continued line, 1,025 B, a symlink, a folder, a hard link: ignored whole, `web_settings: refused`.
8. `actions = off` or a bad word in root's file with a valid override on the stick: override not read, all five
   routes 403.
9. 200 saves and 200 run requests in a loop: the limits hold, the loop's tick is not delayed
   (`TestActionsNeverWaitForTheLoop`), the log gets at most the bounded lines.
10. Two run requests in the same instant: one job. A stop from the page while a scheduled job runs: not stopped.
11. No stick, a stick pulled between check and write, a write that fails: 503, root's values hold.
12. Every emitted line and every record scanned for the test password, the token and the server address.
13. Fuzz: `FuzzParseForm`, `FuzzCheckWebValue`, `FuzzReadOverride`, `FuzzReadRequest` with POST seeds.

## 7. Web UI

- New page `settings` at `/settings` (topics `speed`): the form of D3, each field with its source and range, the
  password field, save and reset, the plain-HTTP hint. The speed page gets a "start a test" and a "stop" button
  and the state line (queued, running, result). Both hidden when `actions` does not allow them.
- `shell.js`: `ctx.post(path, fields)` (pages may not `fetch`); 401 on a POST shows the login.
- Texts: about 34 new keys (labels, ranges, sources, the action errors `error.actions_off`, `error.rate_limited`,
  `error.reauth_failed`, `error.setting_invalid`, `error.no_data_stick`, `error.already_asked`,
  `error.not_configured`, `code.trigger.web`, `code.speedstate.queued`), in all 11 languages (skill `nmb-ui-text`);
  refusal codes of a field are shown through keys, never as raw text.

## 8. Files the implementer may touch (round 2: the list is what the package touches, whole)

- `internal/web/lite`: `routes.go`, `request.go`, `respond.go`, `server.go`, `view.go`, `auth.go` (the `Confirm`
  method of the `Auth` interface, D9), new `actions.go`, tests, `testdata` (written by webbuild).
- `internal/web/login`: `login.go` (`Confirm`), tests.
- `internal/routerd`: new `webactions.go` and `websettings.go` (the store on the stick, the limits) and tests,
  `web.go` (wiring, members, `webTick`), `speed.go` (the settings read notes what it said of the web's switch,
  for the record and the bad-word line; no other change).
- `internal/config/speedconf`: new `overlay.go`, `webkeys.go`, `reader.go` (round 2), `speedconf.go`,
  `dialect.go`, `keys.go` and the generator `internal/subsetgen` with its output `keys_gen.go` (round 2: the key
  table as static data, searched in place), tests.
- `internal/speed/runner`: `runner.go`, `job.go`, `server.go` (one line: a web run moves the engine's interval
  like a person's), tests; `internal/speed/budget`: `budget.go`, tests.
- `cmd/nmbd`: `profile_router.go`, `profile_router_test.go`, `profile_web_router_test.go`,
  `daemon_source_test.go` (the reviewed names, with the reason in the file).
- `web/`: `pages.json`, `pages/settings/page.js` (new), `pages/speed/page.js`, `shell/shell.js`,
  `styles/app.css`, `i18n/*.json`, `test/`; `internal/web/ui/dist` (by `go run ./tools/webbuild`).
- `docs/cli/nmbd.md` (the web section), `docs/briefs/RT-WEB-2-notes.md`, this brief (round 2).

## 9. Shared files (the orchestrator's), with what is proposed

1. `tools/router/build.sh` `BUDGET_STRIPPED`: the orchestrator set it to 5,701,632 B. Round 2 did not change
   it and is under it (5,636,287 B, int/2's own figure). It sits 191 B below the file's next 64 KiB step, and
   the text segment has 2,948 B left before that step (section 5): the next package that adds code to the router
   build needs either a cut like round 2's or the orchestrator's decision on the constant.
2. `CHANGELOG.md`, `WORK_STATUS.md`, `go.mod` (no new module is needed).
3. `spec/config/keys.json` and the generated schema: a row `web.actions` (enum off, test, all). Until it exists
   the implementer reads the key as `applyWeb` reads `enabled` (no generated row linked) and a test names the
   three words.
4. `KNOWN_PYTHON_FAULTS.md`: three proposed entries (section 3: stop that stops nothing; CSRF check skipped
   without Origin and Referer; a non-JSON body run as an empty one).
5. `tools/gate.sh`, `tools/router/guest-steps.sh`: a guest step that saves a setting and starts a test under the
   real filter (D11). `tools/router/router-only-deps.txt` only if a new package path appears (none is planned).
6. Not needed, and not to be touched: `tools/router/files/**` (init script, fw4 include, capabilities),
   `internal/sandbox/**`, `spec/files/openers.json`.

## 10. Blocked, and what never ran

- Blocked: nothing. (Round 2: the size step passes; item 9.1 says how little room is left.)
- Never ran: anything on the device or in a system guest; the write to the stick under the real seccomp filter;
  the hash time of `Confirm` on the board (S-01r's 0.6 s is an estimate there too).

## 11. Questions for the owner (the implementer uses the recommended default meanwhile)

- **Q1.** With the page on and no `[web] actions` line in nmb.conf: are actions on or off? Recommended: **on
  (`all`)**. The page is already off until root sets a password and `enabled = true`, settings need the password
  again, and one line turns it off. The other choice (off until root writes the line) is one constant.
- **Q2.** Where the page's settings live: **the data stick only** (recommended: nothing on flash, no stick means
  no change from the page), or a daemon-owned folder under `/etc/nmb` (works without a stick, survives a stick
  swap, but gives nmbd a place to write on the 8 MB flash and needs an init script change).
- **Q3.** A test started from the page: held to the data caps like a scheduled one (recommended: **yes**), or
  free of them like `nmbd --speedtest` as root and like Python's `force=True`? With "free", a stolen cookie can
  move data without a limit on an uncapped or decided line, 6 tests an hour.
- **Q4.** The password with every settings change (recommended: **yes**), or the session alone? "Yes" protects
  against a stolen cookie and an unattended browser, and sends the password over plain HTTP once more per change.
- **Q5.** Probe targets from the page: not in this package (they are fixed at the daemon's start; a change means
  a restart of nmbd and a gap in the minute files). Wanted as a follow-up package (RT-WEB-2b), applied by
  restart? Recommended: **later, on its own**.
