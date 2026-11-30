# Notes RT-BOT-1a: the Telegram bot on the router, step a (notifications)

Implementer notes of step a of brief `docs/briefs/RT-BOT-1.md` (2026-11-30, branch `pkg/RT-BOT-1-impl` from
`76771b8`). Step b (commands from Telegram) is not built.

**Nothing here has run on a router, under a seccomp filter, or as root on a real system, and nothing has talked
to Telegram.** Everything ran on the PC: amd64 natively and linux/mips big-endian soft-float under
`qemu-mips-static` (user mode). The privilege drop ran with real users in a user namespace on the PC
(`TestDropWithRealUsers`, namespace tier). Every test uses a fake Telegram that is no server at all (an in-memory
connection behind the dial function) and a fake `nmbd` (the real `internal/ipc` server and `internal/status`
publisher on a socket in a test folder). `api.telegram.org` was not contacted by a test or a tool; the only
outside reads were documentation (`core.telegram.org/bots/api`, Bot API 10.5 of 2026-11-22: `sendMessage`,
`LinkPreviewOptions`, `ResponseParameters`, `getUpdates`, the request form) and the CA's root certificate
(`certs.godaddy.com/repository/gdroot-g2.crt`). The device figures B-M1 to B-M4 of the brief's section 10 are
open, and so is entry condition E1.

**What the bot measures:** nothing. It reports what `nmbd` measured (outages of the line, speed test results)
and is built so that it cannot disturb the measuring: its own process, user, limits and `oom_score_adj` 900, no
request while a speed test runs or the line is down, one status call every 15 s.

## 1. What was built

| Part | Where |
| :--- | :--- |
| The program: one option per run, no value on the command line, no environment read; the router profile (root-owned files, drop to uid 373 with group 372, `nmbd`'s filter spec, guarded dial); every other build answers "not available in this build" | `cmd/nmb-bot/` |
| The secret file `/etc/nmb/bot-secret` (strict form, root:root 0600, stdin entry, atomic write) and the token type that prints as `[REDACTED_SECRET]` | `internal/bot/secret/` |
| The privilege drop with its checks and its proof | `internal/bot/drop/` |
| TLS to `api.telegram.org:443` against one pinned root; the only importer of `crypto/tls` and `crypto/x509` | `internal/bot/tlsdial/` (`roots.pem`) |
| The Telegram client: own HTTP/1.1 and a small strict JSON walker, bounds on every read, results as codes only | `internal/bot/tg/` |
| Status record to events (outage start, outage end, speed result) | `internal/bot/watch/` |
| The queue of 16 events with its coalescing | `internal/bot/queue/` |
| Texts in 11 languages | `internal/bot/msg/` (`texts.json`) |
| The link to `nmbd`: `status.get` over the control socket, and the boot source | `internal/bot/nmbdlink/` |
| The loop (gates, rate limit, back-off), the start order, `--check`, `--pair`, `--set-secret`, `--clear-secret`, the log lines | `internal/bot/` |
| The tests' fake Telegram, fake `nmbd`, fake token (built from parts) | `internal/bot/bottest/` (linked by tests only) |
| `nmbd`: the peer table's row 373 to component `bot` (F-04c 3.2 lists `bot` for S-11; read on branch `pkg/F-04`) | `cmd/nmbd/profile_router.go`, `internal/routerd/peers.go` |
| `[telegram] enabled` read through `speedconf`; `token` and `allowed_chat_ids` seen by name, never kept | `internal/config/speedconf/` |
| Build script, init script, keep list, postinst, prerm, package list | `tools/router/bot/` |
| Reference | `docs/cli/nmb-bot.md`; `docs/cli/nmbd.md` (three users may ask the socket) |

One file outside the brief's list was touched: `cmd/nmbd/daemon_source_test.go` (its list of the reviewed names
of package `routerd` in `cmd/nmbd` gets `BotComponent`; without the line the test fails on the new row). And
`docs/cli/README.md` got the row of the new entry.

## 2. Sizes (B-R02 and the brief's section 5.8)

Measured on the PC, go1.27.4, `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0 GOFIPS140=certified -tags
router -trimpath -ldflags='-s -w'`, `xz -9e -T1` (`tools/router/bot/build.sh`):

| | Stripped B | `xz -9e` B | Writable LOAD file / memory B | LOAD memory sum B |
| :--- | ---: | ---: | ---: | ---: |
| TLS probe of the brief (section 4), built again here | 5,111,999 | 1,316,924 (brief) | 158,912 / 335,624 (brief) | 5,208,268 (brief) |
| the same probe plus the control-socket client (`nmbdlink.Ask`) | 6,160,575 | not measured | not measured | not measured |
| the same probe plus `speedconf.Read` | 6,160,575 | not measured | not measured | not measured |
| **`nmb-bot`** | **6,750,399** | **1,681,560 to 1,681,952** (it moves with the stamped revision) | **197,760 / 375,516 to 375,548** | **6,800,408 to 6,800,440** |
| `nmb-bot` built without `GOFIPS140` (the planted fault of `bot:mem`) | not kept | not kept | memory 33,931,772 | refused |
| the brief's early-warning budget | 5,570,560 | 1,441,792 | 524,288 (B-R02) | none named |
| the script's budget (measured plus about 5 %, rounded up to 64 KiB) | 7,143,424 | 1,769,472 | 524,288 | 7,667,712 |

- **B-R02 holds:** the writable segment is at most 375,548 B of memory (limit 524,288 B); without
  `GOFIPS140=certified` it is 33.9 MB and the rule refuses it.
- **The brief's size budget does not hold: 1,179,839 B stripped and about 240,000 B xz over.** Its estimate
  (the probe plus 30 to 50 KB xz) left out what its own design links. The control-socket client
  (`internal/ipc`, `internal/status`, `internal/statefile` with its strict JSON reader) and the settings reader
  (`internal/config/speedconf`) bring `encoding/json` (the v2 implementation in go1.27) and its use of
  `reflect`: exactly 1,048,576 B stripped for either of them alone on top of the probe (the two share the
  stack). The bot's own packages are about 150 KB of symbols; with the tables behind them the rest of the
  difference.
- The program is on the USB stick, so no flash rule is touched. What the larger text costs is page cache
  (pages of the program the kernel can drop and read again from the stick), not anonymous memory.
- **`nmbd` is not made larger by the bot.** `tools/router/build.sh --no-test` on this branch: 5,570,751 B
  stripped (budget 5,701,632), 1,404,032 B xz -9e (budget 1,507,328), writable LOAD 206,148 B of memory (budget
  262,144), LOAD sum 5,580,788 B (budget 5,832,704). Its only changes are the peer table's third row and the
  switch `[telegram] enabled` in the settings reader it already links. `nmbd` of the base `76771b8`, built the
  same way, is 5,570,751 B stripped too: 0 B more (the xz figures differ only by the stamped revision).

## 3. Requirements and their tests (step a)

| Id | Test (package under `internal/bot/` unless named) |
| :--- | :--- |
| B-R01 | `TestNmbdLinksNoBotCode`, `TestBotLinksTheReviewedPackages` (`cmd/nmb-bot`); `build.sh` `bot:deps` |
| B-R02 | `build.sh` `bot:mem` (first shown the bot built without `GOFIPS140`) |
| B-R03 | `TestSecretOnlyFromStdin`, `TestSecretFileModeAndOwner`, `TestSecretRemove` (`secret`); `TestSecretArgvAndEnvRefused` (`cmd/nmb-bot`); `TestTokenInNmbConfIsRefused`, `TestSetSecretRefusals`, `TestSetAndClearSecret` (root package); `TestTelegramSecretKeysAreNamedNeverKept` (`internal/config/speedconf`) |
| B-R04 | `TestNoSecretAnywhere`, `TestPanicInTheSenderShowsNoSecret`, `TestLogLines`, `TestChatRefusedDropsThatCopy`; `TestTokenTypePrintsMasked`, `TestTokenBytesHaveOneReader` (`secret`); `FuzzErrorTextsCarryNoToken` (`tg`) |
| B-R05 (the reader of step a's answers) | `FuzzResponse`, `FuzzUpdates`, `TestOversizedAnswerIsDropped`, `TestOutcomes`, `TestGetUpdates` (`tg`) |
| B-R09 | `TestNewSecretNeedsRestartAndIsUsed` |
| B-R12 | `TestVerifiedHandshake`, `TestWrongRootRefused`, `TestWrongNameRefused`, `TestExpiredRefused`, `TestOldProtocolRefused`, `TestPlainHTTPNeverDialled`, `TestProxyEnvIgnored`, `TestPinnedRootIsTheRecordedOne`, `TestRootsFile`, `TestOnlyThisPackageDoesTLS` (`tlsdial`); `TestRedirectNotFollowed` (`tg`) |
| B-R13 | `TestDropIsComplete`, `TestDropFaultsAreRefused`, `TestProofCheck`, `TestSandboxed`, `TestDropWithRealUsers` (`drop`); `TestNoDialAsRoot`, `TestNoNetworkBeforeFilter`; `TestLockRefusedLeavesNoWayToDial` (`cmd/nmb-bot`, router tag) |
| B-R14 | `TestNoListener` (`cmd/nmb-bot`) |
| B-R15 | `TestBackoffGrows`, `TestRetryAfterIsHonoured`, `TestNoBusyLoopOnErrors`, `TestUnauthorizedAsksOnceAnHour` |
| B-R16 | `TestRateLimitPerChat`, `TestBucketBoundsAFlappingLine` |
| B-R17 | `TestQueueBound`, `TestStartAndEndCoalesce`, `TestOldEventsDropped`, `TestMergeEnds`, `TestMergeTakesLaterEndsIn` (`queue`); `TestQueueSurvivesNoNetworkFor24h`, `TestQueuedStartIsSentWhenLineReturns`, `TestFullQueueIsCounted` |
| B-R18 | `TestNoRequestDuringSpeedTest`, `TestOneConnection`, `TestStatusPollSpacing`; the constants in `TestRouterProfileConstants` (`cmd/nmb-bot`); device figures open |
| B-R19 | `TestOutageStartOnce`, `TestOutageEndOnce`, `TestNoHistoryAtStart`, `TestNmbdRestartMakesNoDuplicate`, `TestSpeedResultOnce`, `TestSpeedResultBySequence`, `TestNotifySpeed`, `FuzzWatch` (`watch`) |
| B-R20 | `TestWaitsForClock`, `TestNoDialWhileLineDown` |
| B-R21 | `TestEveryKeyInEveryLanguage`, `TestPlaceholdersAgree`, `TestWordingIsNeutralAndPlain`, `TestMessageFitsLimit`, `TestEnglishTexts` (`msg`); `TestNoParseMode`, `TestTextBounds` (`tg`) |
| B-R22 | `TestUnknownValuesLeftOut` (`msg`); `TestTimesOfAnUnsetClockAreLeftOut` (`watch`) |
| B-R23 | `TestEnabledWithoutSecret`; `TestBadSecretFileReasons` (`secret`) |
| B-R24 | `TestOffByDefault`; `TestTelegramEnabledOnlyFromTheFile` (`internal/config/speedconf`) |
| B-R25 | `TestPairPrintsIdsOnly`, `TestPairStoresNothing`, `TestPairRefusals` |
| B-R26 | `TestCheckSendsFixedText`, `TestCheckFailuresAreNamed` |
| D4, attack test 9 | `TestBotComponentVerbs` (`internal/routerd`), `TestRouterPeers` (`cmd/nmbd`) |
| attack test 10 | `TestForgedRecordCannotInject`, `TestDetailOnlyForCodes` (`msg`); `TestForgedMembersAreNotRead` (`watch`) |
| brief 5.3 point 1 | `TestAskReadsTheRecord`, `TestStaleRecordIsNoRecord`, `TestFolderMustBeAsTheProfileSays`, `TestBootFiles` (`nmbdlink`) |
| brief 5.3 point 5 | `TestStopCutsOpenRequest`; `TestOpenRequestIsCut` (`tg`) |

Known faults: KF-0011 `TestNewSecretNeedsRestartAndIsUsed`; KF-0168 `TestBackoffGrows`,
`TestNoBusyLoopOnErrors`, `TestRetryAfterIsHonoured`; KF-0191 `TestEnabledWithoutSecret`; the lost outage-start
message of the brief's 3.2 `TestStartAndEndCoalesce`, `TestQueuedStartIsSentWhenLineReturns`,
`TestNoDialWhileLineDown`. KF-0007 to KF-0010 and KF-0174 are about commands (step b).

**Tests that fail without their code.** Nineteen faults were planted one at a time (the line gate, the clock gate,
requests during a speed test, a guard that always passes, the network before the lock, a secret file with
group bits, no baseline, a log value that is no code, no per-chat gap, a bucket that is not taken from, a
back-off that does not grow, a redirect taken as an answer, no body bound, another certificate name, a cause
that is no code shown, no coalescing, the runner's verbs given to `bot`, no check that root cannot be had back,
a token accepted as an argument): each was caught by the test named for it. One was not at first (a cause that
is no code, in `msg`: the watcher's own check hid it); `TestDetailOnlyForCodes` was added and catches it.

## 4. Where the code differs from the brief, and why

1. **Size budget** (section 2): the brief's figures are passed; the script's budget is set from the
   measurement. Open question 1.
2. **`speed_last_seq` is not added to `nmbd`.** The count of finished jobs lives in `internal/speed/runner`,
   which is outside step a's file list (the brief lists `job.go` for step b only), and the brief says step a
   can ship on the tuple rule. The watcher reads the member when it is there (`TestSpeedResultBySequence`); until
   then two equal results in a row, with the same time, are one event.
3. **One state code more: `waiting_status`**, for the case the brief's list does not name: no fresh record of
   `nmbd`'s. Nothing is sent then (the line and the speed-test state are not known).
4. **The environment is not read at all**, so `NMB_TELEGRAM_TOKEN` is not a usage error: it has no effect.
   The gate's `hermeticcheck` allows no product code to read the environment (only `cmd/nmbd/main.go`, by an
   entry of its own), and a program that reads no variable cannot use one. If the explicit error is wanted, it
   needs an allowed place in `tools/hermeticcheck/allowed.go` (the orchestrator's file).
5. **`oom_score_adj` is written before the drop**, not after: after the uid change the kernel gives the
   process's `/proc` files to root (the process is no longer dumpable) and the write would be refused.
6. **The proof of the drop is asked from `/proc/self/status`**, not with `getuid`: `nmbd`'s filter, which the
   bot reuses unchanged, does not allow `getuid`, `geteuid`, `getgid` or `getgroups`. `Drop` itself makes those
   calls before the filter is installed.
7. **Status codes.** 404 is taken as `unauthorized` like 401 (Telegram answers 404 for a token of a wrong
   form). 400 is taken as `chat_refused` like 403: an id that is no chat of the bot's would otherwise keep the
   queue's head for ever. Every other status is a server error with back-off.
8. **The bucket counts messages Telegram took**, not requests: failed requests are bounded by the back-off,
   and a bucket emptied by an hour of failures would hold the first message after it for 6 minutes.
9. **Merging goes further than the brief:** an event made of several ends that still waits takes later ends
   in, also one alone. Without it 100 outages in an hour fill the queue with merged events and one is dropped;
   with it every outage is in a message or in the one waiting event (`TestBucketBoundsAFlappingLine`: 19
   messages tell 90 outages, 10 wait in one event, none is dropped).
10. **Outages are told by their key, not by `nmbd`'s instance.** The brief takes a new baseline after a restart
    of `nmbd`; then an outage that was open over the restart would get no end message. The bot remembers the
    last 32 keys of each kind instead; `outage_last` is not restored by `nmbd` after a restart (read in
    `internal/routerd/outage.go`), so nothing old can be told. The speed members are a baseline again after a
    restart, as the brief says.
11. **A time is shown only when the bot knows the clock was set**: this record and the one before it say
    `clock_synced`. So the start of an outage that is already open when the bot starts is told without a
    time, and so is its end (the length is told). The status record does not carry the outage row's `clock`
    flag.
12. **Messages have no trigger** ("scheduled", "manual"): the status record has no member for it, and a value
    that is not known is left out. The speed texts differ from the brief's wording by that.
13. **`--pair` works with a token alone** (`chat_ids` is not required to store the file): the owner learns the
    id with `--pair` first. `--pair` marks an id that is already listed.
14. **`--set-secret` and `--clear-secret` stay root** (they write a root-owned file) and install the filter
    first, as `nmbd --web-password` does; they open no socket.
15. **Second pinned root not added.** "GoDaddy TLS Root CA - R1" in its self-signed form was not found at the
    CA's repository; only "Go Daddy Root Certificate Authority - G2" is built in (SHA-256
    `45140b3247eb9cc8c5b4f0d7b53091f73292089e6e5a63e2749dd3aca9198eda`, byte for byte the copy in Debian's
    ca-certificates). `/etc/nmb/bot-roots.pem` is the way out if the chain changes.
16. **Texts.** Step a's keys only (25 per language): the keys of the commands are not written before the
    commands are. The ten translations are the implementer's and unread by a speaker.
17. **Packaging.** `tools/router/bot/` has the init script, the keep list, postinst, prerm and the list of
    package files, but no package is built from them (brief Q3; the `.ipk` tool and the probes are the
    orchestrator's). The postinst is the `nmbd` package's with `nmbbot` and 373; it was tried in throw-away
    offline roots with the PC's `sh` and `awk` (a fresh root, a second run, uid or gid 373 held by another
    name, a symlinked `passwd`), not with busybox. The init script checks E1 itself: it refuses to start a
    program that is not root's alone.

## 5. Security review (skill nmb-security-review)

- **Outside inputs.** The secret file and its stdin form: strict keys, lengths and values, fuzzed
  (`FuzzSecretFile`). `nmb.conf`: only `[telegram] enabled`, through the existing reader. The status record of
  a possibly taken-over `nmbd`: decoded strictly by `internal/status`, then every member read again by type
  and bound; only codes, times and numbers pass (`FuzzWatch`, attack test 10). Telegram's answers: 8 KiB of
  head, 32 header lines, 64 KiB of body, nesting 8, int64 numbers, and only the listed members kept
  (`FuzzResponse`, `FuzzUpdates`). No text of Telegram or of a person is stored, logged, echoed or passed on.
  The roots file: 16 KiB, 1 to 4 CA certificates, refused whole otherwise.
- **Commands.** No program is started anywhere (`TestNoListener` also refuses `os/exec` and `syscall.Exec` in
  the bot's sources). The init script puts no value of a file on a command line.
- **Paths.** All paths are constants of the profile. The secret file is opened through its checked folder
  without following a link; the write is a new file with `O_EXCL|O_NOFOLLOW` renamed into place.
- **Root boundary.** As root the program reads three root-owned files and nothing else, then drops; the dial
  function asks the proofs before every connection (`TestNoDialAsRoot`, `TestNoNetworkBeforeFilter`).
  **Not proven anywhere:** the drop and the filter on the router's kernel, and procd starting a root program
  that drops by itself.
- **Auth.** There is nothing to authorise in step a: the bot takes no request. `nmbd` answers uid 373 on
  `status.get` only (`TestBotComponentVerbs` walks every declared verb).
- **Secrets.** The token is in the root-only file, in the process's memory and in the request line inside
  TLS. It is in no log, argument, environment, error or output (`TestNoSecretAnywhere`,
  `FuzzErrorTextsCarryNoToken`); chat ids are in no log line. `--pair` prints ids to root's terminal, which is
  its purpose.
- **Exposure.** Nothing listens. Outbound: TCP 443 to `api.telegram.org` and DNS.
- **Time.** Every wait is on the clock's monotonic time; request bounds are the clock's contexts.
- **What a taken-over `nmbd` gains by this package:** it can make the bot send false outage and speed
  messages, at most at the rate limit; it cannot read the token. **What a taken-over bot gains:** the status
  record, and what group `nmb` can read (`probe.txt` in the run folder, the web password's hash file).
- No hole was found in existing code. One thing to know: `nmbd`'s filter allows `bind`, `listen` and
  `accept4`, so "the bot never listens" rests on its sources (`TestNoListener`), not on its filter; a filter
  of the bot's own is the brief's follow-up.

## 6. Not done, not verified

- Step b; the contract points 2 (`speed_last_seq`) and 3 of the brief's section 9.
- The device: B-M1 to B-M4, E1 (the stick's mount), the filter with a TLS client and Go's resolver (the allow
  list has the sockets and options of the speed engines; whether a handshake and a DNS lookup need a call it
  refuses is not known: QEMU user mode does not enforce the filter), `nofile 16` under procd.
- `tools/router/seccomp.sh` and `seccompgen linked` for `nmb-bot`; `govulncheck -mode binary` for it (the
  gate's step looks at `dist/*/nmbd` only). The personal-data scan of `dist/` was run once with the bot's
  binary there: 2 hits, both names of closures of `crypto/tls` that read as addresses (section 7).
- A `sendMessage` to the real Telegram (no token exists here).
- A reader for each of the ten translations.
- `spec/`: no entry was written for the bot (it is a router-only program with no second code base yet; the
  brief names no spec file).

## 7. Proposed lines for the shared files (not edited by this package)

- **`tools/gate.sh`**, after `script router/build.sh`: `script router/bot/build.sh` (steps `bot:deps`,
  `bot:build`, `bot:size`, `bot:mem`, `bot:run`, `bot:test`; about 1 minute at `NMB_GATE_JOBS=1`). It writes
  `dist/router-mips_24kc/nmb-bot`, so `scan.sh dist` reads it.
- **`tools/analyse.sh`** `step_govulncheck`: also `dist/router-mips_24kc/nmb-bot`.
- **`tools/privscan/allow.txt`**, needed before `scan.sh dist` passes with the bot's binary in `dist/` (it
  fails today with two hits, both in `nmb-bot`): two `ipv4` entries for the ends of two closure names of
  `crypto/tls.(*certificateRequestMsgTLS13).marshal` in the function name table of the binary. The names end
  in `func1` followed by `.1.2.1` and by `.1.3.1`, which the scanner reads as dotted quads beginning with the
  `1` of `func1`. Reason for both: not an address, a closure name of the Go standard library in `nmb-bot`
  (`dist/` only), no string of the sources. The values are not written out here, because the scan of the tree
  would hit this file. `scan.sh tree` passes.
- **`tools/router/deps.sh`**: `nmb/internal/bot` in `FORBIDDEN_DEPS` of `nmbd` (`bot:deps` checks it today).
- **`CHANGELOG.md`, Added:** "Router build: `nmb-bot`, a separate program that sends a Telegram message when
  the line went down, when it is back and when a speed test finished (RT-BOT-1 step a). Off until
  `[telegram] enabled = true` and a root-only secret file set with `nmb-bot --set-secret` (stdin only); own
  user, no listening port, no commands. Tested against a fake Telegram on the PC and under QEMU user mode
  only: not run on a router, never sent to Telegram."
- **`CHANGELOG.md`, Security:** "nmbd's control socket answers a third user, `nmbbot` (uid 373), on
  `status.get` only."
- **`KNOWN_PYTHON_FAULTS.md`** (brief Q5 b, if the owner confirms): Python's `_broadcast` ignores a failed send
  and stores the alert as firing, so the outage-start message of a real outage is always lost
  (`alerts.py` 503-516, 560-562); correct: events wait and are sent when the line is back (B-R17); proved by
  `TestStartAndEndCoalesce`, `TestQueuedStartIsSentWhenLineReturns`, `TestNoDialWhileLineDown`.
- **F-04a note** (contract point 4): on the router profile `telegram.token` and `telegram.allowed_chat_ids`
  are not `nmb.conf` keys; the bot names them in a warning and never reads them.

## 8. Open questions

1. **The size.** 6.75 MB stripped and 1.68 MB xz instead of the brief's 5.2 MB and 1.33 MB. Accept it (the
   program is on the stick; the memory rule holds), or rewrite the bot's link to `nmbd` and its switch reader
   without `encoding/json`? The second saves about 1 MB of program text and means a second, hand-written
   reader of the control socket's frames and of the status record beside `internal/ipc` and
   `internal/status`. Recommended: accept, and decide again with the device's memory figures (B-M1).
2. **`speed_last_seq`:** add the counter to the runner now (a change of `internal/speed/runner`), or with
   step b?
3. **The environment variable:** is "has no effect" enough, or is the explicit usage error wanted (it needs
   an allowed place in `hermeticcheck`)?
4. **400 as `chat_refused`:** a wrong chat id is dropped after one try and counted. Is a louder sign wanted
   (`--check` names it today)?
