# Brief RT-WEB-2: actions from the router web page (start a speed test, change the speed settings)

Package RT-WEB-2 on `pkg/RT-WEB-2` from int/2 `fe5c8a9`. Analyst's brief: no component code. Owner, 2026-11-30:
"Changing settings or starting tests from the web page". Target: TP-Link TL-WR1043ND v1 (MIPS 24Kc, 32 MB RAM,
8 MB flash, OpenWrt 22.03), nmbd in ujail as uid 372 under its seccomp filter, GOMEMLIMIT 5 MiB, GOMAXPROCS 1.

What the image measures stays as it is (ping to four targets every 500 ms, outages, iPerf3 speed tests on a
schedule and on request). This package adds two ways to act on the speed tests from the page that RT-WEB-1 and
S-01r made read-only: (a) start a test now, (b) change eight speed keys. Nothing else becomes writable.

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
| R6 | Rate limits on every action, on the daemon's clock; a refused request costs no hash and no file access | task; RTWEB-R15 | D8 | `TestActionRateLimits`, `TestRefusedActionDoesNotHashOrWrite` |
| R7 | A settings change is validated by the schema rows of speedconf, by the engine's limits and by the web's own narrower ranges; nothing is clamped; the first bad field refuses the whole change | task (b); KF-0242 | D3 | `TestWebKeysAreSchemaRows`, `TestSaveRefusesEachBadValue` (table), `TestSaveIsAllOrNothing`, `FuzzCheckWebValue` |
| R8 | Validate first, then write, then every reader sees it: the schedule and the next job use the new values without a restart | task (b); KF-0242 | D4 | `TestSavedSettingsReachTheSchedule`, `TestSettleCoversTheOverride` |
| R9 | The password again for every settings change, through the login's limiter; never for reading | task | D9 | `TestSaveNeedsPassword`, `TestConfirmCountsInTheLimiter`, `TestConfirmMakesNoSession` |
| R10 | nmbd never writes root's `nmb.conf`; the web's values live in a daemon-owned file on the data stick, never on flash; no stick: no change | task (b); owner's rule (never on flash) | D1, D2 | `TestOverrideOnlyOnTheMountedStick`, `TestNoWriteBelowEtc` (source test), `TestNoStickRefusesSave` |
| R11 | Root keeps the last word: `[web] enabled` and `[web] actions` are read from root's file only; with actions off the override is not read at all; a key outside the allow-list never comes from the override | task (b) | D1, D2 | `TestOverrideCannotSetWebOrCaps`, `TestActionsOffIgnoresOverride`, `TestBadActionsValueIsOff` |
| R12 | A damaged or foreign override is ignored whole (root's values hold) and says so in the record | fail closed, QB 7 | D2 | `TestBadOverrideIsIgnoredWhole` (table: unknown key, bad value, lost line, too big, a link, a folder), `FuzzReadOverride` |
| R13 | One audit log line per accepted change and per started or stopped test: key names, never the password, the token or a personal value | task; QB 7 | D10 | `TestAuditLineHasNoSecret`, `TestAuditQueueIsBounded` |
| R14 | Every new text has a key in all 11 languages; the page has a real address `/settings` | 4.4A-6, -10; nmb-ui-text | section 7 | `webbuild -check`, `TestRealSourcesBuildCleanAndDistIsFresh`, `ui.test.mjs` "page addresses" |
| R15 | Measuring first: no action can hold the daemon's loop; at most one web goroutine can wait on the stick | goal-is-measuring; RTWEB-R15 | D8, 6.5 | `TestActionsNeverWaitForTheLoop`, `TestHungStickHoldsOneConnection` |
| R16 | A row of a test started from the page says `trigger: web` | `docs/cli/nmbd.md` 550 | D5 | `TestWebRunRowTrigger` |
| R17 | Fits the board: budgets of section 5 | RTWEB-R11 | section 5 | `tools/router/build.sh` size step, `TestMemoryOfOpenConnections` (kept), `TestSaveHeapBound` |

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
one of the three words is `off` and one warning line. No key: Q1 (recommended `all`). The file is root's and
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
| server | `iperf.target_host` | an IP literal (the router wires no resolver: a name is refused `name_not_resolved`; a build with a resolver takes `parseHost` names); not loopback, unspecified, link-local or multicast |
| port | `iperf.target_port` | 1-65535 |
| duration | `iperf.duration` | 3 to the engine's `MaxDuration` (15 s on the router; the schema allows 60, the engine would refuse every test) |
| streams | `iperf.parallel` | 1 to the engine's `MaxStreams` (4) |
| direction | `iperf.auto_direction` | `both`, `download`, `upload`; refused `locked_by_file` while root's file sets `bidir = true` |
| schedule on/off | `iperf.automated_enabled` | bool |
| interval | `speedtest.iperf3_interval_min` | 15-10080 (the schema's 0 means 60 and is not offered; under 15 minutes is root's to set) |
| daily cap | `speedtest.daily_data_limit_mb` | 0 (none) to 1e8, the schema's float form |

Only the fields present in a request are checked and stored; the others keep their place (override or file).
`POST /api/settings/reset` removes the override.

**D4. Applied live, no restart.** `cmd/nmbd` `routerSpeed().Config` becomes the merged read. The runner reads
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

**D8. Rate limits** (monotonic clock; state in routerd, a few hundred bytes):
- one action at a time (a second one while the first is in work: `429 busy`); this also bounds what a hung
  stick can hold to one connection;
- settings: at least 10 s between accepted changes, at most 12 in an hour;
- test: none while a job the page started is not done (`already_asked`), at least 60 s after its end, at most
  6 in an hour; stop: at most one in 5 s.
Order of the checks of a save: route and Origin, session, actions switch, rate, body form, every value (D3),
stick present, password (D9), write. So nothing before the password costs a hash, and a wrong field leaks only
what `GET /api/settings` shows a session anyway.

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

## 5. Size and RAM (measured on the PC, 2026-11-30, go1.27.4, as `build.sh` builds)

| Figure | int/2 `fe5c8a9` (measured here) | Estimate after RT-WEB-2 | Budget |
| :--- | :--- | :--- | :--- |
| nmbd `xz -9e -T1` | 1,403,132 B (38,660 B left; the task text says 37,528 B left: the build stamp differs) | plus 19 to 23 KB | 1,441,792 |
| nmbd stripped | 5,505,215 B | **5,570,751 B or 5,636,287 B: over the budget** | 5,570,560 |
| writable LOAD segment (memory) | 206,148 B | plus under 1 KB | 262,144 |
| UI, one language, gzip | shell bundle 1,046-1,532 B, dashboard texts 560 B (41 keys) | settings page about 1.8 KB, its texts about 0.6 KB per language, speed page plus 0.4 KB | 40,000 / 150,000 |

- **The stripped budget cannot hold, whatever this package does.** Measured: the file is laid out in 64 KiB
  steps (`readelf`): the text segment ends 1,360 B before its boundary, the read-only one 1,572 B before its
  own. The next 1.4 KB of code moves everything by 65,536 B to 5,570,751 B, 191 B over `BUDGET_STRIPPED`. That
  is the orchestrator's constant (section 9, item 1); build.sh calls it an early warning, the flash limit is the
  xz figure.
- xz estimate, by part: Go code about 20 KB of text and tables, 7 to 9 KB in xz (speedconf overlay and table
  5 KB, routerd actions 6 KB, lite routes and form 6 KB, login and runner 2 KB); embedded UI about 12 KB that xz
  cannot shrink (it is gzip already): page module 1.8 KB, 11 text bundles of about 0.6 KB, shell and speed page
  0.7 KB, 11 shell bundles plus 0.1 KB, manifest 1 KB. About 16 KB stay free. The implementer measures after the
  first compiling version and stops for a decision if less than 8 KB would stay.
- RAM: actions state under 1 KB; one save: body 1 KB, parsed fields and the encoded file under 4 KB, the
  override read 2 KB; the hash on the stack as the login's. One action at a time (D8), so this is the peak.
  `TestSaveHeapBound`: under 16 KiB allocated per save on linux/mips (QEMU user mode).
- CPU: a save costs one hash (0.6 s, spaced by the login's limiter); at most 12 an hour.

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
runner's goroutine as today.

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

## 8. Files the implementer may touch

- `internal/web/lite`: `routes.go`, `request.go`, `respond.go`, `server.go`, `view.go`, new `actions.go`, tests,
  `testdata` (written by webbuild).
- `internal/web/login`: `login.go` (`Confirm`), tests.
- `internal/routerd`: new `webactions.go` and tests, `web.go` (wiring, members, `webTick`).
- `internal/config/speedconf`: new `overlay.go`, `webkeys.go`, `speedconf.go`, `dialect.go`, tests.
- `internal/speed/runner`: `runner.go`, `job.go`, tests; `internal/speed/budget`: `budget.go`, tests.
- `cmd/nmbd`: `profile_router.go`, `profile_router_test.go`, `profile_web_router_test.go`,
  `daemon_source_test.go` (the reviewed names, with the reason in the file).
- `web/`: `pages.json`, `pages/settings/page.js` (new), `pages/speed/page.js`, `shell/shell.js`,
  `styles/app.css`, `i18n/*.json`, `test/`; `internal/web/ui/dist` (by `go run ./tools/webbuild`).
- `docs/cli/nmbd.md` (the web section), `docs/briefs/RT-WEB-2-notes.md`.

## 9. Shared files (the orchestrator's), with what is proposed

1. `tools/router/build.sh` `BUDGET_STRIPPED`: must rise (section 5); proposed 5,701,632 B (two 64 KiB steps).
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

- Blocked: nothing hard. Item 9.1 blocks the gate's size step, not the code.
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
