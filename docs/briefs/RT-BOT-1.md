# Brief RT-BOT-1: Telegram bot on the router (router-minimum of S-11)

Package RT-BOT-1 on `pkg/RT-BOT-1` from int/2 `fe5c8a9`. Analyst's brief: no component code. Target: TP-Link
TL-WR1043ND v1 (MIPS 24Kc 400 MHz, 32 MB RAM, 8 MB flash, OpenWrt 22.03.7; nmbd in ujail as uid 372 under its own
seccomp filter, soft memory limit 5 MiB, GOMAXPROCS 1; today's install is without a flash: the program is on the USB
stick). Owner, relayed request: "Implement these: Reports and exports, Changing settings or starting tests from the
web page, telegram bot". This brief is the third item.

**Recommendation in one paragraph.** A separate small Go program `nmb-bot` on the stick (option 3 of section 4),
built with `GOFIPS140=certified`, with its own user (uid 373), its own memory limit and the same seccomp filter as
nmbd. nmbd itself links no TLS and is not changed except for one row of its peer table. The bot reads nmbd's status
record over the control socket and sends messages; it has no listening socket and no way to write a setting. Step
**a** (this package's first merge): outbound notifications only (outage start and end, speed test results).
Step **b**: three read-only or measuring commands (`/status`, `/last`, `/speedtest`) by long polling, switched on
only after step a's memory was measured on the device and the owner said yes (Q2). The token is in a root-only file
and never in a log, a status record, an argument or an environment variable. Options 1 (TLS inside nmbd) and 2 (a
shell helper around `uclient-fetch`) are refused with measurements and reasons in section 4.

## 1. Reading (what was read, to which line, and what was taken)

| Source | Lines | Taken |
| :--- | :--- | :--- |
| `NATIVE_WORK_PLAN.md` (Python repository) rows S-01..S-13 | 186-196 | S-11 is the bot's package; this is its router-minimum, as S-01r is S-01's |
| `DEPYTHONIZATION_ROADMAP.md` 4.16 | 291-303 | long polling over HTTPS, menus, memory target under 1.5 MB in Go (REQ-RM-0103..0106) |
| the same, Quality Bar 6 (last point), 7, 8 | 585-596 | every bot input validated; authorisation on every command; secrets never in logs, URLs, command lines; own unprivileged user; no personal data in code or tests (B-R05..R12, R21) |
| the same, register of faults, bot line | 612 | KF-0007..KF-0011 |
| the same, 6B.5 service sandbox | 876-883 | own user, no_new_privs, seccomp, memory limit, "a runaway part cannot starve the ping probe" (B-R13, R14, R18) |
| `ROUTER_PORTING_AND_DEPYTHONIZATION_PLAN.md` 7.2 | 418-434 | the plan's C/mbedTLS sketch; its "TLS library already present on routers" is not true for the NMB image (section 4) |
| Python `nmb/bot/client.py` | 1-198, whole | API base, JSON POST, timeouts (getUpdates timeout+5 s, sendMessage 10 s), one resend after 429 with `retry_after` up to 10 s, `TelegramUnavailable` |
| Python `nmb/bot/daemon.py` | 1-264, whole | allow-list by person, denied reply every 10 min, stale 120 s, edited messages ignored, callback allow-list, speed test in its own thread, back-off 2 s x 1.5 to 60 s, SIGHUP reload, refuses to start without token or ids |
| Python `nmb/bot/alerts.py` | 1-310, whole | the seven alert rules, 15 s loop, state in the `alert` table, outage texts, own-action windows |
| Python `nmb/bot/commands.py` | 1-68, 158-640 read; 641-1725 by function name only | dispatch table (30 command families), `/status`, `/ping`, `/test`, `/report`; the rest is out of scope on the router (section 3.3) |
| Python `nmb/bot/i18n.py`, `messages.py` | function list; lines 27-28, 43-95, 1134-1250; texts of `outage_*`, `speed_*`, `unknown_cmd` | 5 core languages plus 6 locale files; alert templates in HTML |
| Python `nmb/config.py` | 331, 563, 1085-1100, 1450-1459 | `[telegram]` keys; `NMB_TELEGRAM_TOKEN` overrides the file in Python |
| Python `systemd/nmb-telegram.service`, `config/nmb.conf.example` 128-134 | whole / as given | user nmb, write paths; token in nmb.conf |
| Python tests `test_bot_authorization.py`, `test_bot_client_backoff.py`, `test_bot_dispatch.py` | whole | the cases B-R06..R09, R15, R27 repeat |
| `KNOWN_PYTHON_FAULTS.md` | 140-163, 264-335, 2679-2692, 2769-2785, 3024-3035 (entries KF-0007..0011, 0168, 0174, 0191; owner answers 1, 5, 7) | section 3.2 |
| `docs/requirements/BY_PACKAGE.md` S-11 | 964-988 | the 126 ids; texts read in `parts/*.md` for REQ-RM-0103..0106, 0204, 1047, 1064, 1126..1130, 1422; PP-0040; AR-0006, 0050..0080; TS-0082, 0133..0135, 0247, 0282, 0283, 0313; RE-0114, 0147..0149, 0211, 0219, 0246..0284; CL-0032..0418 (27 ids) |
| `spec/config/keys.json` `telegram.*`, `rules.json` R-TG | 4788-5050; 185-207 | key names, classes (`token`: secret, `allowed_chat_ids`: personal, ids below 2^53 and not 0, at most 64), rule R-TG (enabled without token or ids: a warning) |
| `docs/briefs/RT-WEB-1.md` | 1-281, whole | sizes, the web server's limits, decisions A and B, "no state change" |
| `docs/briefs/S-01r.md` | whole | std crypto and the 32 MiB BSS (D1), `/etc/nmb/web-login` root:nmb 0640, stdin-only secret entry, kernrand |
| `docs/cli/nmbd.md` | 1-744, whole | status members used by the bot (section 5.4), who may ask the socket, log line rules, run folder limits |
| `internal/routerd/web.go`, `peers.go`, `routerd.go` 1-200, `speedrun.go` (members), `status.go` (verbs) | as given | peer table (two rows), `status.get` for any component, `speed.*` and `probe.outages` for root only |
| `internal/web/lite/routes.go`; `server.go`, `stream.go` by name | 1-230 | the web server has no POST but login/logout; nothing to reuse for an outbound client |
| `cmd/nmbd/profile_router.go` | 1-419, whole | uid 372, limits, `routerPeers`, the run folder, speedconf wiring |
| `internal/config/speedconf` `dialect.go` 1-120, `open.go` 1-78, `speedconf.go` 86-110, 190-204 | as given | nmb.conf must be root's and not group- or world-writable; it is readable by nmbd; `[web] enabled` pattern |
| `internal/sandbox` file list, `allow_linux_mips.txt` 1-80, function list | as given | one filter spec per build; AF_INET stream and datagram sockets, `connect`, `getrandom` with flags 0 only |
| `tools/router/build.sh` | 1-220 | budgets, the steps a second program would need |
| `tools/router/memory.sh` 1-80, `ipktool/memsize.go` 40-52, `deps.sh` 1-60 | as given | writable LOAD at most 262,144 B, sum 5,832,704 B; nmbd must not link `crypto/tls`, `crypto/x509`, `net/http` |
| `tools/router/image-packages.tsv`, `package-files.txt`, `files/etc/init.d/nmbd` | whole | the NMB image removes `uclient-fetch`, `libustream-wolfssl`, `ca-bundle`, `opkg`; init pattern |
| `docs/images/openwrt-22.03.7-assets.md` 76-87, `tplink-tl-wr1043nd-v1.md` 130-140, `docs/briefs/RT-1043g-notes.md` 84-95 | as given | the official 22.03.7 default set has `uclient-fetch`, `libustream-wolfssl`, `ca-bundle`; package sizes |
| `WORK_STATUS.md` (int/2: 770-800; main: 1318-1341) | as given | TLS readiness result, device memory figures, the stick install and its open finding (binary on FAT owned by uid 372) |

**Not read, said plainly:** roadmap *Generic First*, *Phase 0* and 6B.7, porting plan 7D, `docs/TESTING.md` itself
(its bot rows only through the requirement register), the F-04 contract texts (F-04c component codes, F-04d), Python
`commands.py` 641-1725 line by line, `i18n.py` texts other than those named, `tests/test_telegram_bot.py`,
`test_telegram_i18n.py`, `test_setup_bot.py`, `test_bot_locales.py`. Nothing in the design rests on them except the
component code in section 9 (marked there).

## 2. Requirements trace

Step a = notifications; step b = commands. Each id has a named test (section 7).

| Id | Requirement | Source | Step | Test |
| :--- | :--- | :--- | :--- | :--- |
| B-R01 | The bot runs as its own process and program; nmbd links no TLS, no x509 and nothing of `internal/bot` | task; `deps.sh` | a | `TestNmbdLinksNoBotCode` (go list of `./cmd/nmbd`, router tag), `bot-build.sh deps` |
| B-R02 | The program has no 32 MiB zero-filled memory: writable LOAD at most 524,288 B | RT-1043b2a; section 4 | a | `bot-build.sh mem` (first shown the fault: the same program built without `GOFIPS140`) |
| B-R03 | Token and chat ids live in `/etc/nmb/bot-secret`, root:root 0600, entered on stdin only; a token in nmb.conf, an argument or the environment is refused, never used | task; QB 7; KF-0191 | a | `TestSecretOnlyFromStdin`, `TestSecretArgvAndEnvRefused`, `TestSecretFileModeAndOwner`, `TestTokenInNmbConfIsRefused` |
| B-R04 | No token, chat id or message text of a person in any log line, status text, error string, panic text or process title | QB 7 | a, b | `TestNoSecretAnywhere` (every emitted byte of a whole run scanned for the test token, its two halves and the test ids), `TestTokenTypePrintsMasked`, `FuzzErrorTextsCarryNoToken` |
| B-R05 | Every message from Telegram is validated by type, length and allowed values before use; unknown members are skipped; bounds on every read | REQ-RM-1064 | b | `FuzzUpdates`, `FuzzResponse`, `TestOversizedAnswerIsDropped` |
| B-R06 | A command runs only for a listed user in that user's own private chat; groups, channels, bots and missing senders are refused | KF-0007, REQ-CL-0219, REQ-RE-0246 | b | `TestOnlyListedPrivateSender` (table: stranger, listed id in a group, listed group, bot sender, no sender, chat id != user id) |
| B-R07 | Only `message` updates are asked for and only they are acted on; edited messages, callback data and every other kind are ignored | KF-0008, KF-0009, REQ-CL-0220 | b | `TestOtherUpdateKindsIgnored`, `TestAllowedUpdatesAsked` |
| B-R08 | A command older than 120 s is dropped; the backlog at a start is confirmed and never run; nothing runs while the clock is not synchronised | KF-0010, REQ-RE-0247 | b | `TestStaleCommandDropped`, `TestBacklogAtStartNotRun`, `TestNoCommandOnUnsyncedClock` |
| B-R09 | A token or id change takes effect at the next start of the bot, and setting either restarts it; the old token is never used again | KF-0011, REQ-CL-0221 | a | `TestNewSecretNeedsRestartAndIsUsed` |
| B-R10 | Fixed command set: `/status`, `/last`, `/speedtest`, `/help` (`/start` = `/help`). No command, argument or text can change a setting, a file or the firewall, or start anything but one speed test | task | b | `TestCommandTableIsClosed` (walks the table; every entry is read-only or `speed.run`), `TestArgumentsAreRefused`, `TestBotComponentVerbs` |
| B-R11 | A stranger gets no answer at all (no "access denied", no id echo); refusals are counted | task; differs from KF-0007's text on purpose (section 3.2) | b | `TestStrangerGetsNoReply` |
| B-R12 | TLS 1.2 or newer to `api.telegram.org` only, certificate checked against pinned roots, name checked; no option turns the check off; no redirect is followed; no proxy variable is read | QB 7 | a | `TestWrongRootRefused`, `TestWrongNameRefused`, `TestExpiredRefused`, `TestRedirectNotFollowed`, `TestProxyEnvIgnored` (local TLS server) |
| B-R13 | Privileges: started by procd as root, reads the secret, then drops to uid 373, gid 373 with the one extra group 372, sets no_new_privs and the seccomp filter; no socket is opened and no byte parsed before that; it refuses to go on if the drop is not complete | QB 7; 6B.5 | a | `TestDropIsComplete` (uid, gids, CapEff 0, NoNewPrivs 1, setuid(0) fails), `TestNoDialAsRoot`, `TestNoNetworkBeforeFilter` |
| B-R14 | The bot never listens: no `bind`/`listen` on a network socket | task | a | `TestNoListener` (source test: no `net.Listen*` in `internal/bot`, `cmd/nmb-bot`), device step `listening_sockets` of uid 373 = 0 |
| B-R15 | Back-off: after a failed request the next waits 2 s x 1.5 up to 60 s (the daemon's monotonic clock), Telegram's `retry_after` when larger; a message refused with 429 is sent again, not lost | KF-0168, REQ-CL-0296, REQ-TS-0247 | a | `TestBackoffGrows`, `TestRetryAfterIsHonoured`, `TestNoBusyLoopOnErrors` (at most 1 request per 2 s over 10 min of failures) |
| B-R16 | Own rate limit: per chat at least 3 s between messages; all chats together a bucket of 10, one more every 6 min; what does not fit waits in the queue | Telegram FAQ; task | a | `TestRateLimitPerChat`, `TestBucketBoundsAFlappingLine` (100 outages in an hour: at most 20 messages) |
| B-R17 | Bounded queue while offline: 16 events, RAM only; a start and its end still queued become one message; the oldest goes first when full and is counted; an event older than 24 h is dropped and counted | task | a | `TestQueueBound`, `TestStartAndEndCoalesce`, `TestOldEventsDropped`, `TestQueueSurvivesNoNetworkFor24h` (fake clock) |
| B-R18 | Measuring first: soft memory limit 3 MiB, `data` limit, oom_score_adj 900 (the bot dies before nmbd), no request while a speed test runs, one connection at most, at most one status call every 15 s | goal-is-measuring; 6B.5 | a | `TestNoRequestDuringSpeedTest`, `TestOneConnection`, `TestStatusPollSpacing`, device figures B-M1..M4 |
| B-R19 | Events from the status record: outage start (`outage_current` appears), outage end (`outage_last` changes), speed result (section 5.4); each event once, also across a restart of nmbd; history is never announced at a start of the bot | REQ-AR-0073; task | a | `TestOutageStartOnce`, `TestOutageEndOnce`, `TestNoHistoryAtStart`, `TestNmbdRestartMakesNoDuplicate`, `TestSpeedResultOnce`, `FuzzWatch` |
| B-R20 | Nothing is sent while the clock is not synchronised (certificate dates) or `line` is `down`; the bot waits without a request | section 5.5 | a | `TestWaitsForClock`, `TestNoDialWhileLineDown` |
| B-R21 | Texts by key in the 11 languages, one language per box (`language` of the secret file, default `en`); neutral wording (what was measured, no conclusion, no capitals for alarm); plain text, no HTML mode; times in UTC and named so | REQ-RE-0114, REQ-PP-0040, RT-WEB-1 R12 | a | `TestEveryKeyInEveryLanguage`, `TestPlaceholdersAgree`, `TestNoParseMode`, `TestMessageFitsLimit` (at most 1,024 bytes) |
| B-R22 | A value not measured is left out, never 0 (speed of a failed test, a time from an unsynced clock) | honest data rule | a | `TestUnknownValuesLeftOut` |
| B-R23 | `telegram.enabled = true` without a usable secret file: the bot does not start its loop, one warning line `bot_refused_no_secret` with the reason code, exit 0 without a respawn loop | KF-0191, R-TG | a | `TestEnabledWithoutSecret`, `TestBadSecretFileReasons` |
| B-R24 | Off by default: without `[telegram] enabled = true` in nmb.conf the bot opens nothing and exits | spec default `false` | a | `TestOffByDefault` |
| B-R25 | `nmb-bot --pair` (root, ssh): asks Telegram once for the senders that wrote to the bot in the last minutes and prints their numeric ids and nothing of their text; it stores nothing | section 5.2 | a | `TestPairPrintsIdsOnly`, `TestPairStoresNothing` |
| B-R26 | `nmb-bot --check` (root): sends one fixed test message to the listed ids and prints `sent <n>` or a reason code | REQ-RE-0219 | a | `TestCheckSendsFixedText` |
| B-R27 | `/speedtest` asks nmbd for one person's test (`speed.run`), answers at once, sends the result when it is done; a second one while one runs is answered "already running"; the bot keeps answering meanwhile; a metered link without a decision is reported with its reason | KF-0174, REQ-CL-0309, owner answer 7 | b | `TestSpeedtestOnce`, `TestSecondSpeedtestRefused`, `TestAnswersDuringSpeedtest`, `TestMeteredUndecidedSaid` |
| B-R28 | `/status` and `/last` are built from the status record only: line state, open or last outage, last speed result, probe totals; no address of the box, no server address | RT-WEB-1 section 6 | b | `TestStatusTextFromRecord`, `TestNoAddressInAnswers` |

## 3. Python behaviour: what is ported, what is corrected, what is left out

### 3.1 Ported as it is

- Long polling `getUpdates` with an offset one above the last update id; JSON bodies; `sendMessage` with link
  previews off (`client.py` 84-104).
- Refuses to work without a token or without allowed ids (`daemon.py` 371-380).
- Back-off after an error 2 s, times 1.5, at most 60 s, reset by a success; the server's `retry_after` when larger
  (`daemon.py` 403-420; KF-0168).
- One resend of a message refused with 429 (`client.py` 69-72). Here the message stays in the queue until sent, so
  it is not limited to waits of 10 s.
- The sender must be listed and, in a private chat, be the chat itself; bot senders and missing senders refused
  (`daemon.py` 277-289; KF-0007).
- Edited messages are not commands; commands older than 120 s are dropped (`daemon.py` 328-342; KF-0009, KF-0010).
- A speed test does not block the bot; a second one is refused politely (`daemon.py` 345-368; KF-0174).
- Outage alert at the start and at the end with the duration (`alerts.py` 536-572; REQ-AR-0073).

### 3.2 Python is wrong or unsafe here; the router bot does otherwise

| Python does | Correct here | Source |
| :--- | :--- | :--- |
| `_broadcast` ignores a failed send and then stores the alert as "firing": the outage-start message of a real outage is always lost (the line is down), and nothing sends it later (`alerts.py` 503-516, 560-562) | events wait in a bounded queue and are sent when the line is back; start and end of one outage become one message (B-R17) | read of the code; not in the fault register: **owner question Q5** asks to record it |
| token in `nmb.conf`, and `NMB_TELEGRAM_TOKEN` or `--token` on the command line override it (`config.py` 1088, `daemon.py` 429) | root-only file, stdin entry; environment and arguments refused (B-R03). The schema already says "NMB_TELEGRAM_TOKEN is not read" | `spec/config/keys.json` 5038; QB 7 |
| logs the allowed chat ids at start and the chat id of every refused sender; logs the first 200 bytes of an error body (`daemon.py` 293, 400; `client.py` 68) | counts only; codes only (B-R04) | QB 7, QB 8 |
| a stranger is told "Access Denied" with their chat id every 10 min (`daemon.py` 305-308; KF-0007's text) | no answer at all: the bot never writes to an id that is not listed, so it cannot be used to send anything to anybody, and it confirms nothing to a scanner. The owner learns the id with `nmb-bot --pair` over ssh instead (B-R11, B-R25) | task ("chat allow-list"); a deliberate difference from KF-0007's last clause, named in Q5 |
| HTML parse mode with escaped values | plain text: no markup is parsed, so no value can break or forge one (B-R21) | QB 7 |
| alert state in the database; a reload by SIGHUP swaps the token inside a running client (KF-0011 was the bug) | state in memory; a new secret restarts the process (B-R09) | simpler, and no database on the router |
| callback buttons carry command text (KF-0008) | no buttons at all; `allowed_updates` is `["message"]` (B-R07) | smaller surface |
| `getUpdates` with `timeout` 5 s: a request every 5 s for ever | step b: 50 s long poll (one request a minute when idle); step a: no polling at all | CPU and RAM of the 24Kc |

### 3.3 Left out on the router, and why

| Python feature | Why not here |
| :--- | :--- |
| Groups, several admins with roles | one owner's box; a private chat per listed id is enough and removes the group cases of KF-0007 |
| Inline keyboards, `/menu`, per-chat language (`/lang`) | callback handling and per-chat state; one `language` setting instead. All 11 languages are in the program |
| `/ping`, `/report`, `/ai`, `/sla`, `/purge`, `/mode`, `/vpn`, `/dyndns`, `/adblock`, `/heal`, `/tasks`, `/kill`, `/wifi`, `/backup`, `/drivers`, `/reboot`, `/tailscale`, `/donate` | the router build has none of these parts (no netd, VPN, blocker, backup, report); several change the box, which this package forbids (B-R10). `/ping` is covered by `/status` (probe totals). Reports are the owner's first item (another package) |
| File and photo upload (`sendDocument`, `sendPhoto`) | nothing to send yet; multipart bodies need buffers the bot does not have |
| Loss, latency and jitter alerts (5-minute rolling), data-cap alert, service-failure alert with self-heal, overheat, low disk, WAN failover | nmbd publishes the latest minute per target, not a 5-minute figure; the others have no source on this router. Loss/latency/jitter and the data-cap alert are a follow-up (RT-BOT-2) once step a is measured: they need no new nmbd code beyond what `/status` shows, only a rolling window in the bot |
| "No outage alarm while the box itself has the line down" (REQ-CL-0192) | the router build takes no action that brings the line down; when it gets one (N-03), the event must carry it. Noted for RT-BOT-2 |
| The setup line and SLA verdict in `/status` and `/test` (REQ-RM-0204, KF-0054) | not measured by the router build; absent, never guessed |
| Speed test engines other than iPerf3 | the router has only M-09a's engine |

## 4. The TLS question, measured

All figures: 2026-11-30, go1.27.4, `GOOS=linux GOARCH=mips GOMIPS=softfloat CGO_ENABLED=0`, `-trimpath
-ldflags='-s -w'`, `go build -p 1`, `xz -9e -T1`, LOAD segments by `readelf -lW`. The probe sources are not in
the tree (a `tls.Client` over `net.DialTimeout` with one pinned root and a hand-written HTTP/1.1 request; a
`net/http` client; nmbd with an overlay file that calls `tls.Client`).

| Program | Stripped B | xz B | Writable LOAD file/memory B | LOAD memory sum B |
| :--- | ---: | ---: | ---: | ---: |
| `fmt` only (the Go runtime's floor) | 1,704,127 | 458,824 | 38,080 / 169,908 | 1,751,044 |
| tls probe, default toolchain | 5,243,071 | 1,354,916 | 160,576 / **33,891,816** | 38,882,580 |
| tls probe, `GOFIPS140=inprocess` | 5,243,071 | 1,339,932 | 160,640 / **33,891,912** | 38,912,844 |
| tls probe, `GOFIPS140=certified` (= `v1.0.0`, byte-identical) | 5,111,999 | 1,316,924 | 158,912 / 335,624 | 5,208,268 |
| `net/http` client, `GOFIPS140=certified` | 6,422,719 | 1,639,180 | 278,816 / 459,020 | 6,530,884 |
| nmbd `fe5c8a9`, router tag, as built today | 5,505,215 | 1,403,132 | 70,848 / 206,148 | 5,577,168 |
| nmbd, `GOFIPS140=certified`, no TLS code | 5,505,215 | 1,403,956 | 70,944 / 206,244 | 5,577,392 |
| nmbd + `crypto/tls` (pinned root, no resolver), `GOFIPS140=certified` | 7,995,583 | 2,024,268 | 180,416 / 359,540 | 8,077,876 |

(The orchestrator's nmbd xz figure is 1,404,264 B; mine differs by 1,132 B, the stamped revision of this worktree.)

**The 32 MiB array:** only the frozen module (`certified` / `v1.0.0-c2097c7c`, shipped inside the Go toolchain, no
download) is free of it; `inprocess` and the default are not. With `//go:debug fips140=off` in the main package
the program does not run in FIPS mode (no start-up self-tests, normal TLS suites); that is the build measured.

**It works:** the `certified` probe, run under `qemu-mips-static`, completed a TLS 1.3 handshake
(`TLS_AES_256_GCM_SHA384`) with `api.telegram.org` against the single pinned root "Go Daddy Root Certificate
Authority - G2" and read the answer to a request without a token. Go's own counters around it: 462,832 to
462,976 B allocated in total up to the first answer; heap in use 1.25 MB before and 0.84 MB after a collection
(0.22 MB live); `Sys` 6.2 to 6.5 MB (address space, as nmbd's `go_sys` 5.8 to 6.2 MB beside an RssAnon of 2.2 MB).
Handshake 0.55 to 0.66 s on the PC under emulation: **not** the device's time. Estimate for the 24Kc (X25519, one
RSA-2048 and two RSA-4096 signature checks, pure Go, no assembly on mips): 1 to 3 s of CPU per handshake.

### Option 1: `crypto/tls` inside nmbd. Refused.

- Cost measured: +2,490,368 B stripped, **+621,136 B xz**, writable segment 359,540 B. Against today's rules:
  stripped 2,425,023 B over `BUDGET_STRIPPED`; xz 582,476 B over `BUDGET_XZ` (37,528 B are left); writable
  segment over 262,144 B; LOAD sum 8,077,876 B over 5,832,704 B. A resolver for the host name comes on top
  (RT-WEB-1 measured 160 to 524 KB for it). On the stick the xz figure does not bind today; the three memory
  rules do, always.
- The token would have to be readable by uid 372, the user of the process that serves the web page to the LAN and
  the WAN-side home network. "Root-only" cannot be met.
- The handshake's heap and CPU would sit inside the 5 MiB limit and the one P of the process that pings every
  500 ms. A fault in the TLS path would end measuring.
- `deps.sh` (no `crypto/tls`, `crypto/x509` in nmbd) and the seccomp review would lose a rule that S-01r and
  RT-WEB-1 kept on purpose.

### Option 2: a helper around the router's own TLS (`uclient-fetch` + `libustream`). Refused.

- **Where it exists.** In the official 22.03.7 that the router runs today: yes (`uclient-fetch`,
  `libustream-wolfssl`, `ca-bundle` are in the target's default packages; `openwrt-22.03.7-assets.md` 84, device
  record 138). In the NMB image: **no**, `image-packages.tsv` removes all three, and `libwolfssl` went with
  `wpad-basic-wolfssl`. Putting them back costs 7,833 + 10,025 + 4,822 + 124,259 + 528,062 = **675,001 B of
  .ipk** (RT-1043g notes 84, 88), which is more than option 1's 621,136 B. A `libustream-mbedtls` variant may be
  smaller; its size is not in the repository's records and was not read.
- **The token would be in a command line.** The Bot API carries the token in the URL path, and `uclient-fetch`
  takes the URL only as an argument (its source, read 2026-11-30: no URL from a file or stdin). `/proc/<pid>/cmdline`
  is readable by every local user, nmbd's uid 372 included, for as long as the request runs: 50 s of every minute
  with long polling. That breaks Quality Bar 7 ("secrets never reach ... command lines") and the task's rule, and
  no option of the tool avoids it.
- nmbd cannot start a process (seccomp, no exec), so the helper would be a root or third-user shell loop fed by a
  spool folder (new nmbd code, and the run folder's tmpfs is 64 KiB and 32 names) or by `nmbd --status` (a 5.5 MB
  Go program started every few seconds: test 7 saw MemAvailable fall by about 0.6 MB during one status call).
- Commands would mean parsing Telegram's JSON, whose text a stranger controls, in busybox ash with `jsonfilter`.
  That is the kind of code this project does not write (no command built from input).
- RAM of a `uclient-fetch` + wolfSSL process during a handshake: not measured (it needs the device).

### Option 3: a separate Go program `nmb-bot`. Recommended.

- **Size:** about 5.2 MB stripped, **1.32 to 1.36 MB xz** (the probe plus the bot's own code, estimated 30 to
  50 KB xz with 11 languages). On the stick this costs nothing of the flash.
- **Future image:** it does not fit beside nmbd under the rule of 1 MiB least overlay. Rough arithmetic from the
  IMG-1 candidate: factory 8,126,464 B less sysupgrade 6,226,749 B leaves 1,899,715 B; less 1,048,576 B of overlay
  leaves about 851 KB; the bot needs about 1,330 KB. So in the image the bot stays an optional program on the
  stick, or the owner trades overlay for it (**Q3**). Option 1 would fit the flash (621 KB) and break the memory
  rules instead.
- **RAM (the figure that always binds):** expected RssAnon 1.2 to 2.0 MB (nmbd: 0.7 to 1.0 MB at start, 2.0 to
  2.4 MB after minutes; the bot has no probe, no web server and no store; the handshake allocates under 0.5 MB),
  plus the pages of the program text it touches, which are page cache from the stick and can be dropped. Roadmap
  target REQ-RM-0106: under 1.5 MB. The box has 5.5 to 5.75 MB MemAvailable with nmbd installed and every
  service running, 4.76 MB after a speed test. **So the bot is affordable only if the device confirms about
  2 MB or less; this is measured before it is left installed (section 10, B-M1..M4), and step b waits for it.**
- **Separation:** its own uid, its own limits, killed first when memory runs out, and a crash of it cannot touch
  measuring. The token is in a process that listens on nothing.

## 5. Design

### 5.1 Decisions

**D1. One new program, `cmd/nmb-bot`, router build only.** Build line: `GOFIPS140=certified go build -tags router
-trimpath -ldflags='-s -w' ./cmd/nmb-bot`, with `//go:debug fips140=off` in its main package (`go.mod` is not
touched). In every other build the program prints "not available in this build" and exits 2, as nmbd's router
options do. `crypto/tls` and `crypto/x509` are imported by one package only, `internal/bot/tlsdial`; everything
else takes a dial function, so it is tested and fuzzed without TLS. No `net/http` (measured: +322 KB xz), no
`encoding/json` reflection on Telegram's bytes: a small streaming reader that keeps only the members of 5.6.

**D2. Secret file `/etc/nmb/bot-secret`, root:root 0600**, in `/etc` so that sysupgrade keeps it (the package's
keep list). Lines `token = <value>`, `chat_ids = <id>[,<id>...]` (1 to 4 ids, each 1..2^53-1: private chats
only, so positive), `language = <code>` (one of the 11, default `en`), `name = <text>` (what messages call the
box: 1 to 24 characters of letters, digits, space, `-`, `_`; default `NMB`), `notify_speed = all|failed|none`
(Q4) and, in step b, `commands = true|false` (default `false`, Q2). Written only by `nmb-bot
--set-secret` (root; reads the lines from stdin, never an argument, never a terminal echo; `.new` file with
O_EXCL|O_NOFOLLOW, fchmod, fsync, rename, fsync of the folder: S-01r's `write.go` is the pattern) and removed
by `--clear-secret`. Read with O_NOFOLLOW; refused when not root's, any group or other bit, over 512 bytes, an
unknown key, or a value outside its form. The token's form is the schema's `telegram_token`; it is held in a
type whose every print method gives `[REDACTED_SECRET]`.
- The schema (F-04a) puts `telegram.token` and `allowed_chat_ids` in nmb.conf. On this router nmb.conf is
  readable by nmbd's user, so the two keys are **not read from it**; if present they are named in one warning
  (`bot_secret_in_conf`) and ignored. Only `[telegram] enabled` is read from nmb.conf (the switch, as `[web]
  enabled`; default off, the schema's default; read through `speedconf` like the web key).

**D3. Privileges (B-R13).** procd starts `nmb-bot --daemon` as root with `no_new_privs`, `limits` and no jail
namespace (ujail refuses static programs with one, RT-1043a3 B1). The program's first statements, before any
socket and any parsing of anything but its two root-owned files: read nmb.conf's switch and the secret file;
`setgroups([372])`, `setgid(373)`, `setuid(373)`; check that uid, gid and groups are what was set, that
`setuid(0)` now fails and that `CapEff` is 0; set oom_score_adj 900; install the seccomp filter
(`sandbox.Install`, the same spec as nmbd: it allows what an outbound TCP client and the resolver need; the
drop's own calls happen before it); from then on the body is reached only with `sandbox.Proof`, as in nmbd.
Any step failing: one line, exit 1.
- Why not procd's `user`: the secret would then have to be readable by the bot's own user or group for ever, and
  the process needs group 372 for nmbd's socket; whether procd sets supplementary groups in 22.03.7 was not
  verified. Reading as root and dropping keeps the file truly root-only and depends on nothing unverified.
- Group 372 is needed to enter `/tmp/nmb/nmbd` (nmb:nmb 0750) and to connect to `ctl.sock` (0660). Its price:
  the bot's process can read what group nmb can read: `probe.txt` in the run folder and `/etc/nmb/web-login`
  (the password's PBKDF2 hash, root:nmb 0640). It cannot write either, and it cannot open the stick's folder
  (uid 372, 0700). Stated in section 6.
- User and group `nmbbot`, uid and gid 373, made by the package's postinst with the rules of nmbd's (refuse a
  clash). 373 must be checked against the image's passwd and OpenWrt's fixed ids by the implementer.

**D4. The link to nmbd is the control socket, read-only.** nmbd's peer table gets a third row: uid 373 hosts the
component `bot`. `status.get` is open to any component already; every other verb stays root's. Step b adds
`bot` to the callers of `speed.run` and `speed.job` only (section 9). No spool folder, no new file, no new verb
in step a.

**D5. Pinned roots.** Embedded PEM of "Go Daddy Root Certificate Authority - G2" (valid to 2037-12-31) and, when
its self-signed form is published, "GoDaddy TLS Root CA - R1" (the chain seen on 2026-11-30: leaf, "GoDaddy TLS
Intermediate CA DV - R1v1", "GoDaddy TLS Root CA - R1" cross-signed by the G2 root). The implementer takes both
from the CA's own repository page and records their SHA-256 in the source. If Telegram changes its CA, the bot
says `bot: tls_untrusted` in its log and stays silent; the way out without a new build is an optional root-owned
file `/etc/nmb/bot-roots.pem` (at most 16 KiB, at most 4 certificates) that **replaces** the built-in set. No
system bundle is read (the NMB image has none, and parsing 130 KB of roots costs heap).

**D6. Name resolution** by Go's own resolver over `/etc/resolv.conf` (linked only into this program). A forged
answer gains nothing: the certificate and the name are checked. Only `api.telegram.org`, port 443; A and AAAA.

### 5.2 Commands of the program

| Call | Who | Does |
| :--- | :--- | :--- |
| `nmb-bot --daemon` | procd | the bot (5.3) |
| `nmb-bot --set-secret` | root, ssh | reads the lines of D2 from stdin, checks them, writes the file, prints `bot-secret: set`; then the owner runs `/etc/init.d/nmb-bot restart` (printed as a hint) |
| `nmb-bot --clear-secret` | root | removes the file |
| `nmb-bot --pair` | root | with the stored token: one `getUpdates` (timeout 0, limit 20, `allowed_updates` `["message"]`, no offset, so nothing is confirmed or lost) and prints, for each private-chat sender, `id <number> seen <n> s ago`, and nothing else of the update. The owner writes to the bot from the phone first. Refused while `--daemon` runs with commands on (two readers of one queue) |
| `nmb-bot --check` | root | sends the fixed text of key `check` to each listed id; prints `sent <n> of <m>` or a reason code |
| `nmb-bot --version`, `--help` | anybody | as nmbd |

Each of the root commands drops privileges and installs the filter exactly as the daemon does before it touches
the network.

### 5.3 The daemon loop (one goroutine plus one for the open request)

1. Every 15 s (monotonic): `status.get` on nmbd's socket, opened the way `nmbd --status` does (checked folders,
   the socket must be nmb's, the server's uid must be 372). No answer, a stale record or another boot: nothing
   is concluded; the watch state is kept.
2. `watch` (pure) turns two successive records into events (5.4) and puts them into the queue (5.5).
3. The sender takes the queue's head when the gates are open: clock synchronised, `line` not `down`, no speed
   test running (`speed_state` not `running`), rate limit, back-off. It opens one TLS connection, sends, reads
   the answer, and in step a closes the connection after 30 s without work and asks the runtime to give memory
   back. One request at a time.
4. Step b only, when the owner switched commands on: between sends the same connection holds a `getUpdates` long
   poll (timeout 50 s, limit 5). While a speed test runs the poll is not renewed.
5. SIGTERM, SIGINT: the open request is cut, the queue is forgotten, exit 0 within 2 s. SIGHUP is ignored
   (a new secret is a restart, B-R09).

Log lines go to stdout as nmbd's do (one JSON object, codes only, at most 30 a minute, repeated lines counted):
`bot_start`, `bot_refused_no_secret`, `bot_secret_in_conf`, `bot_state` (when the state code changes: `off`,
`waiting_clock`, `waiting_line`, `ok`, `offline`, `tls_untrusted`, `unauthorized` (Telegram answered 401: the
token is wrong or revoked; the bot then asks once an hour only), `rate_limited`), `bot_sent` (count),
`bot_dropped` (count and why: `queue_full`, `too_old`, `chat_refused` for 403), `bot_denied` (count of refused
senders, never an id), `bot_stop`. There is no status file and nothing in nmbd's record in this package.

### 5.4 Events from the status record

| Event | Rule | Key (sent once per key) |
| :--- | :--- | :--- |
| outage start | `outage_current` is present and its start text differs from the last one seen | the start text |
| outage end | `outage_last` changed (its start text differs from the last one seen) | the start text |
| speed result | `speed_last_seq` changed (the new member of section 9); until nmbd has it: any change of the tuple (`speed_last_ts`, `speed_last_status`, `speed_last_reason`, `speed_last_down_bps`, `speed_last_up_bps`) | the sequence number or the tuple |

- At the bot's start the first record is the baseline: nothing in it is announced, except an outage that is open
  (one "down since" message, queued like any other).
- After a restart of nmbd (`pid` or `starts` changed) `outage_last` is absent again and the speed members start
  anew: an absent member is never an event, and the baseline is taken again without announcing.
- Which speed results are sent is `notify_speed` of Q4: `all`, `failed` (status not `ok`) or `none`. A scheduled
  test that was only held back writes `not_run` or a skip: never an event.
- Texts (English; keys in 5.7): start `"{name}: line down since {time} UTC ({cause})."`; end `"{name}: line was
  down {start} to {end} UTC, {duration} ({cause})."`; speed `"{name}: speed test ({trigger}) {down} Mbit/s
  down, {up} Mbit/s up."` or `"... not completed ({reason})."`. `cause` and `reason` are nmbd's codes shown
  through a fixed table of texts; a code the table does not know is shown as the code, when it has a code's form
  (lower-case letters, digits, `_`, at most 32), else left out. A time taken while the clock was not
  synchronised is left out and the duration (monotonic) stays.

### 5.5 Queue, rate limit, back-off

- Queue: 16 events in memory. Enqueue rules: an end whose start is still queued replaces it (one message with
  both times); a speed result replaces an older queued speed result; when full, the oldest event is dropped and
  counted. Events older than 24 h are dropped at the head. A restart of the bot or a reboot loses the queue
  (stated limit; the stick is not writable by the bot's user on purpose).
- Rate limit (B-R16) and back-off (B-R15) on the daemon's monotonic clock. When more than 3 outage ends are
  waiting for the bucket, they are sent as one message: `"{name}: {n} outages between {first} and {last} UTC,
  {total} down in all."`
- A message is at most 1,024 bytes after formatting (Telegram's limit is 4,096 characters); a longer one is a
  programming error caught by a test, not cut at run time.
- Each message goes to every listed id; a 403 for one id (the user blocked the bot) drops that id's copy and is
  counted; other ids still get theirs.

### 5.6 The Telegram client (own HTTP/1.1 over the TLS connection)

- Requests: `POST /bot<token>/<method>`, `Host: api.telegram.org`, `Content-Type: application/json`,
  `Content-Length`, a fixed `User-Agent: NetworkMeasureBox`. Methods used: `sendMessage` (`chat_id`, `text`,
  `link_preview_options: {"is_disabled": true}`; no `parse_mode`), and in step b and `--pair` `getUpdates`.
  The request line is built in one function that is the only place where the token's bytes are read; its
  buffer is cleared after the write.
- Answers: status line and at most 32 header lines within 8 KiB; body by `Content-Length` (at most 64 KiB) or
  chunked (decoded, same bound); anything else, a 3xx, or a body over the bound: `bad_answer`, the connection is
  closed, back-off. Read and write deadlines on every step (10 s; a long poll: its timeout plus 10 s).
- From the body the reader keeps: `ok`, `error_code`, `parameters.retry_after` (1..3600 s, else ignored), and
  per update `update_id`, `message.date`, `message.chat.id`, `message.chat.type`, `message.from.id`,
  `message.from.is_bot`, `message.text` (first 64 bytes; a longer text is no command). Nesting deeper than 8 or a
  number outside int64 ends the read as `bad_answer`. `description` texts are never kept or logged.
- A `getUpdates` answer that cannot be read is skipped by asking again with `limit` 1 and, if that fails too,
  with `offset` -1 (Telegram then forgets the older updates): the bot cannot be wedged by one message.

### 5.7 Texts

`internal/bot/msg/texts.json`: about 16 keys (`outage_start`, `outage_end`, `outage_many`, `speed_ok`,
`speed_failed`, `check`, `help`, `status`, `last`, `speedtest_started`, `speedtest_running`,
`speedtest_refused`, `unknown`, units and the code tables' entries) in en, hu, de, fr, uk, es, it, pt, pt_br, ro,
zh. A test fails on a key missing in a language or placeholders that differ. The ten translations are written by
the implementer and need a reader of each language, as RT-WEB-1's do (section 10).

### 5.8 Budget

| Figure | Value | Kind |
| :--- | :--- | :--- |
| program, stripped / xz | about 5.2 MB / 1.32 to 1.36 MB | measured probe + estimate for the bot's code |
| writable LOAD | about 340 KB (rule: at most 524,288 B) | measured probe |
| RssAnon, step a idle / sending | 1.0 to 1.5 MB / up to 2.0 MB | **estimate**; device decides (B-M1) |
| heap bound | `GOMEMLIMIT` 3 MiB, `GOGC` 50, set in the program as nmbd's profile does | design |
| procd limits | `core 0`, `nofile 16`, `data` from the device's VmData plus 50 % (start with nmbd's 9 MiB) | design |
| nmbd side | one `status.get` every 15 s: 5,760 calls a day | to measure (B-M3): earlier device runs saw nmbd's RssAnon move with status calls |
| CPU | a handshake 1 to 3 s (estimate); none while a speed test runs | to measure (B-M2) |
| traffic | step a: about 6 KB per message with its handshake; step b: one long poll a minute, about 0.3 KB each on a kept connection, about 0.5 MB a day | estimate; it counts on a metered line (Q2) |

## 6. Security

**Inputs from outside**

| Input | Who controls it | Validation | Privilege when read |
| :--- | :--- | :--- | :--- |
| `/etc/nmb/bot-secret`, `/etc/nmb/bot-roots.pem`, nmb.conf's switch | root | O_NOFOLLOW, owner, mode, size, strict form (D2, D5) | root, before the drop; nothing else is done as root |
| stdin of `--set-secret` | root | same form; never echoed, never an argument | root |
| nmbd's status record | uid 372 (a taken-over nmbd could forge it) | the status client's existing checks; every member re-parsed and typed; codes must have a code's form; texts never copied into a message except through the tables | uid 373 |
| DNS answers | anybody on the path | only an address is taken; the certificate decides | uid 373 |
| TLS peer | must hold a certificate for `api.telegram.org` under a pinned root | Go's verifier, TLS 1.2 or newer, no skip option in the code (a source test forbids `InsecureSkipVerify`) | uid 373 |
| HTTP answer and JSON | Telegram; and through it any Telegram user who writes to the bot (message text, names) | bounds and the member list of 5.6; a stranger's text is never stored, logged, echoed or passed on; a listed user's text is matched against four fixed words | uid 373 |

**Root boundary.** The only root code is: parse two root-owned files with fixed paths, drop. No network, no input
from another user. The init script (root) is new and follows nmbd's pattern (no value from a file reaches a
command line). **Entry condition E1 (blocking for leaving the bot installed):** the program file must not be
writable by uid 372 or 373. Today's stick install has the open finding "binary on FAT owned by uid 372"
(WORK_STATUS main, 2026-11-28): for nmbd that is a program replaced by its own user; for a program that procd
starts as root with a secret it would be root for whoever takes over nmbd. Proposed for the install (the
orchestrator's): mount the partition at a path only root can enter and bind only the data folder to
`/mnt/nmb-data` (as now) and the program folder read-only to `/mnt/nmb-prog`. Until E1 holds, the bot is
tested but not left installed.

**What the token gives, and who can get it.** Whoever has the token can read what users write to the bot and send
messages as the bot; they cannot reach the router through it (the bot takes no setting and no file). It is in:
the root-only file; the memory of the bot's process (uid 373); TLS records to Telegram. It is in no log, no
status, no argument, no environment variable, no crash text (the runtime's crash text prints no heap strings;
`GOTRACEBACK` is left at its default `single`, and stderr goes to procd's log only for the fixed lines). The
token is part of the URL path by Telegram's design; the URL exists only inside the TLS connection.

**What a stolen web session can now do: nothing more than before.** The web page (RT-WEB-1, S-01r) has no route
to the bot: no endpoint reads or sets the token or the ids, starts the bot or sends a message, and this package
adds none. A session can still only read measurements. The other direction: the bot's user gains read access to
the web password's hash through group nmb (D3); the hash is PBKDF2 with 40,000 iterations of a password of at
least 10 bytes, and the bot's process is reachable only by Telegram's servers after a verified handshake.

**What a taken-over nmbd (uid 372) can now do:** forge its status record, so make the bot send false outage or
speed messages to the owner, at most at the rate limit (20 an hour). It cannot read the token (file 0600 root;
`/proc/<pid>/mem` and `environ` of another uid are closed; the bot's command line holds no secret) and cannot
signal the bot.

**What a taken-over bot (uid 373) can do:** read the status record and the two group-readable files named in D3;
with step b, start speed tests through `speed.run` (bounded by nmbd's queue of 4 and its one-at-a-time lock; a
person's test is not held by the data cap, so on a capped line this can use data: on a metered link without a
decision nmbd refuses it). It cannot write settings, the stick or the firewall, and holds no capability.

**What a Telegram message can do.** From a stranger: nothing, not even an answer. From a listed user in step b:
read status texts, and start one speed test at a time. There is no command with an argument, so there is nothing
to inject into; no text of a message reaches a file name, a command, nmbd, or another chat. If the owner's
Telegram account is taken over, the attacker gets exactly that and the notifications.

**Availability.** A flood of messages to the bot from strangers costs one parsed update each (5 per poll, 64 KiB
at most per answer) and no reply; the long poll's rate bounds the CPU. Telegram being unreachable costs one
attempt per back-off step, at most one a minute.

## 7. Tests to write

- **Per requirement:** the tests named in section 2, with the fakes of F-06 (`clock` fake, a scripted control
  socket serving recorded status records, a scripted connection in place of TLS for `internal/bot/tg`), and a
  local TLS server with a test CA for `tlsdial` (B-R12). No test talks to Telegram; reserved values only: a fake token of the
  schema's form that the test builds from parts (no token-shaped text in a source file, so the secret scan stays
  quiet), and the ids 4242 and 4243.
- **Per known fault:** KF-0007 `TestOnlyListedPrivateSender`; KF-0008 `TestOtherUpdateKindsIgnored`; KF-0009 the
  same test's `edited_message` rows; KF-0010 `TestStaleCommandDropped`, `TestBacklogAtStartNotRun`; KF-0011
  `TestNewSecretNeedsRestartAndIsUsed`; KF-0168 `TestBackoffGrows`, `TestNoBusyLoopOnErrors`,
  `TestRetryAfterIsHonoured`; KF-0174 `TestAnswersDuringSpeedtest`, `TestSecondSpeedtestRefused`; KF-0191
  `TestEnabledWithoutSecret`; the lost outage-start message of 3.2: `TestStartAndEndCoalesce`,
  `TestQueuedStartIsSentWhenLineReturns`.
- **Fuzz targets:** `FuzzResponse` (status line, headers, chunked and plain bodies: never a panic, never over
  the bounds, never a kept byte beyond the member list), `FuzzUpdates` (the JSON reader), `FuzzWatch` (two
  arbitrary records: no panic, at most 3 events, no text outside the tables), `FuzzSecretFile`,
  `FuzzErrorTextsCarryNoToken` (every error value the client can return, formatted with `%v`, `%+v`, `%#v`, `%s`
  and `%q`, never holds the token or 8 consecutive bytes of it).
- **Attack tests required (each must fail with its check removed; the verifier plants the removals):**
  1. `TestNoSecretAnywhere`: a whole scripted run (start, sends, 401, 429, TLS failure, panic in the sender,
     stop) with every stdout and stderr byte and every `ps`-visible string (`os.Args`, the environment handed to
     nothing) scanned.
  2. `TestSecretArgvAndEnvRefused`: `--set-secret <token>`, `NMB_TELEGRAM_TOKEN`, `--token` are usage errors and
     the value is not stored.
  3. `TestSecretFileModeAndOwner`: 0640, 0604, wrong owner, a symlink, a FIFO, 513 bytes, a second `token` line.
  4. `TestTokenInNmbConfIsRefused`: `[telegram] token` in nmb.conf is warned about and never sent anywhere.
  5. `TestDropIsComplete`, `TestNoDialAsRoot`, `TestNoNetworkBeforeFilter` (a dial function that fails the test
     when uid is 0 or the proof is missing; run under a user namespace or as a `-exec` step in the gate's netns
     bed, since a plain test is not root).
  6. `TestWrongRootRefused`, `TestWrongNameRefused`, `TestExpiredRefused`, `TestRedirectNotFollowed`,
     `TestPlainHTTPNeverDialled` (port 80 and a non-TLS answer), `TestProxyEnvIgnored`.
  7. `TestOnlyListedPrivateSender`, `TestStrangerGetsNoReply` (1,000 updates from strangers: 0 sends),
     `TestOtherUpdateKindsIgnored` (callback_query with data `/speedtest`, edited_message, channel_post,
     my_chat_member, a message with `via_bot`).
  8. `TestCommandTableIsClosed`, `TestArgumentsAreRefused` (`/speedtest 198.51.100.7`, `/status;reboot`,
     `/STATUS`, `/status@otherbot`, 4,096 bytes of text, a NUL, right-to-left marks): none reaches nmbd.
  9. `TestBotComponentVerbs` (in `internal/routerd`): a peer with uid 373 is answered on `status.get` (and, step
     b, `speed.run`, `speed.job`) and refused on every other verb of the server's table; the test walks the
     table, so a new verb is refused until someone decides.
  10. `TestForgedRecordCannotInject`: status members holding newlines, HTML, 4 KiB of text, a `cause` of
      `x). Send your password to ...`: the message carries none of it.
  11. `TestBucketBoundsAFlappingLine`, `TestNoBusyLoopOnErrors`, `TestOversizedAnswerIsDropped`,
      `TestUnreadableUpdateCannotWedge` (5.6, last point).
  12. `TestNmbdLinksNoBotCode` and `bot-build.sh mem` with its planted fault (B-R01, B-R02).
- **Phase 0 comparison:** none possible as bytes (the Python bot's texts, commands and transport differ on
  purpose); the behaviours of 3.1 are compared case by case in the tests named there, taken from Python's
  `test_bot_authorization.py` and `test_bot_client_backoff.py`.

## 8. Files

**The implementer may create or touch**

- New: `cmd/nmb-bot/` (main, router profile, non-router stub, tests); `internal/bot/` with `secret`, `drop`,
  `tlsdial` (the only importer of `crypto/tls` and `crypto/x509`; the embedded roots), `tg` (HTTP and JSON),
  `watch`, `queue`, `msg` (`texts.json`), and in step b `cmds`; `tools/router/bot/` with `build.sh` (build line,
  `deps`, `mem`, `size` checks for this program; early-warning budgets 5,570,560 B stripped and 1,441,792 B xz
  of its own), `files/etc/init.d/nmb-bot`, `files/lib/upgrade/keep.d/nmb-bot`, `control/postinst` and `prerm`
  (user nmbbot 373), `package-files.txt`; `docs/cli/nmb-bot.md`; `docs/briefs/RT-BOT-1-notes.md`.
- Existing, one narrow change each, with its reason in the file:
  `cmd/nmbd/profile_router.go` (`routerPeers`: the row 373 -> `bot`), `cmd/nmbd/profile_router_test.go`;
  `internal/routerd/peers.go` (the component's constant), `internal/routerd/users_test.go` or a new
  `botpeer_test.go` (attack test 9); `internal/routerd/speedrun.go` (the member `speed_last_seq`, section 9) with
  its test; `internal/config/speedconf` `speedconf.go`, `dialect.go` and a new `telegram_test.go` (the key
  `[telegram] enabled`, kept alone as `[web] enabled` is); `docs/cli/nmbd.md` (who may ask the socket: three
  users; the new member).
- Step b in addition: `internal/routerd/speedrun.go` (callers of `speed.run` and `speed.job`),
  `internal/speed/runner` `job.go` and its test (the trigger `telegram`, section 9).

**Shared files the orchestrator owns (proposed lines, not edited by the package)**

- `CHANGELOG.md`, `WORK_STATUS.md`, `go.mod` (no change needed: no new module).
- `tools/router/build.sh`, `tools/gate.sh`: one step `router:bot` that runs `tools/router/bot/build.sh` (deps,
  build, size, mem) and the package's tests under `qemu-mips-static`.
- `tools/router/seccomp.sh`, `tools/router/seccompgen`, `internal/sandbox/*`: the traced run and the `linked`
  check for `nmb-bot`. The bot reuses nmbd's filter unchanged; if the trace shows a call the filter refuses
  (candidates: what Go's resolver and the frozen crypto module call), the allow list is the orchestrator's to
  change. A narrower filter of the bot's own is a follow-up.
- `tools/router/deps.sh`, `router-only-deps.txt`: unchanged for nmbd (that is the point); a line that
  `nmb/internal/bot/...` must never appear in nmbd's list is proposed.
- `tools/router/ipktool`, `package-files.txt`, `control/`, `image-packages.tsv`, `imagebuilder.sh`: whether the bot
  is a second .ipk and whether it is ever in the image (Q3).
- `tools/router/files/etc/init.d/nmbd`: unchanged. The bot's init script is its own file; the bot itself waits
  for nmbd's run folder and socket (no answer is no event), so the order of the two starts does not matter.
- The stick install outside the repository (`router-install`): entry condition E1, the program's place, the
  uninstall script.
- `KNOWN_PYTHON_FAULTS.md`, the requirement register: the new fault of 3.2 if the owner confirms it (Q5), and
  the router's place for the token (D2) as a note on `telegram.token`.

## 9. Blocked: contract changes this design needs (not invented in the code)

1. **Peer table row and component code.** uid 373 hosts a component named `bot`. The code must be the one F-04c
   3.2 lists for the Telegram bot; F-04c was not read for this brief, so the implementer checks it and uses the
   contract's name. Needed for step a.
2. **Status member `speed_last_seq`** (whole number: finished speed jobs since nmbd's start, counted whatever
   their outcome writes). Without it two equal results in a row cannot be told apart (5.4). Needed for an exact
   B-R19; step a can ship on the tuple rule and says so.
3. **Step b: callers and trigger.** `speed.run` and `speed.job` take the component `bot` beside `priv`; a job
   asked by `bot` is stored with `trigger` `telegram` (the row format already has the value; the runner's
   `triggerOf` knows only `manual` and `schedule`). `speed.stop`, `speed.results` and `probe.outages` stay
   root's.
4. **F-04a:** on the router profile `telegram.token` and `telegram.allowed_chat_ids` are not nmb.conf keys (D2).
   A note in the schema, not a format change.

## 10. Never ran, and what the device must show before the bot stays installed

- **Never ran:** anything on the router or in a system guest; the `certified` program under the real seccomp
  filter (QEMU user mode does not enforce it); a `sendMessage` (no token exists here); `uclient-fetch` on the
  device; procd's handling of a root-started program that drops by itself.
- **B-M1:** RssAnon and VmHWM of `nmb-bot` idle, during a send, and (step b) in a long poll, over an hour.
  Accept for staying installed: RssAnon at most 2,048 kB and MemAvailable at least 3,000 kB with nmbd and every
  service running.
- **B-M2:** a speed test with the bot installed: MemAvailable low point, the rate, nmbd's `probe_ticks_skipped`
  and `outage_gaps` unchanged against a run without the bot; CPU time of one handshake.
- **B-M3:** nmbd's RssAnon with the bot's status call every 15 s over an hour against the run without it.
- **B-M4:** a real outage (WAN cable out for 60 s): one message with both times arrives after the line is back;
  and the kernel log shows no seccomp line for uid 373.
- The ten translations need a reader each. Telegram is called working only after `--check` reached the owner's
  real account (REQ-RE-0219).

## 11. Outside sources

| What | Address | Version / date read |
| :--- | :--- | :--- |
| Telegram Bot API: request form (token in the URL path), `getUpdates` (offset, limit 1-100, timeout, `allowed_updates`, updates kept at most 24 h, negative offset forgets older ones), answer object | `https://core.telegram.org/bots/api` | Bot API 10.5 (page dated 2026-11-22), read 2026-11-30; the page was read to its `getUpdates` section, **not** as far as `sendMessage` and `ResponseParameters`: the 4,096-character limit, `link_preview_options` and `retry_after` are from the Python client's use and must be read by the implementer |
| Telegram bot limits: one message a second per chat, 20 a minute in a group, about 30 a second in all; 429 beyond | `https://core.telegram.org/bots/faq` | read 2026-11-30 |
| `uclient-fetch` options: the URL is an argument only | `https://raw.githubusercontent.com/openwrt/uclient/master/uclient-fetch.c` | master, read 2026-11-30; the 22.03.7 build is older and has fewer options, none that reads a URL from a file (to confirm with `uclient-fetch --help` in the rootfs) |
| Certificate chain of `api.telegram.org` | `openssl s_client`, from the PC | 2026-11-30: leaf valid 2026-11-12 to 2027-05-29; chain as in D5 |
| Go FIPS 140 module snapshots | the toolchain's `lib/fips140` (`certified.txt`, `v1.0.0-c2097c7c.zip`) | go1.27.4 |

## 12. Questions for the owner (the implementer uses the default meanwhile)

- **Q1. Token and chat id.** Only the owner can make the bot (BotFather, on the phone) and give the token; it is
  typed into `nmb-bot --set-secret` over ssh and never into a chat with an agent or a file in the repository. The
  chat id comes from `nmb-bot --pair`. *Default:* the package is built and tested with fake values; nothing is
  sent to Telegram until the owner has done this.
- **Q2. Commands (step b) at all, and on which line?** They need a connection that is open all the time
  (about 0.5 MB of traffic a day, memory to be measured). *Default:* step a only; step b is built behind a switch
  (`commands = true` in the secret file) that is off, and is offered again with the device's figures.
- **Q3. The future flashed image.** The bot (about 1.33 MB xz) does not fit in the 8 MB flash beside nmbd with
  1 MiB of overlay. Either it stays an optional program on the USB stick (no bot without the stick), or the
  least overlay is lowered. *Default:* stick only; the image is not changed.
- **Q4. Which speed results are announced?** Python announces none by itself. *Default:* `notify_speed = all`
  (with the present schedule 4 messages a day); the alternatives are `failed` and `none`. Outage start and end
  are always sent.
- **Q5. Two differences from Python to confirm.** (a) A stranger gets no "access denied" answer (KF-0007 says
  one every 10 minutes); (b) Python loses the outage-start message of every real outage (3.2): record it as a
  fault in the register? *Default:* (a) silent; (b) treated as a fault, the queue is built.
- **Q6. Entry condition E1** changes how the stick is mounted (program folder read-only, root's). It is the
  orchestrator's install, on the owner's router. *Default:* the bot is not left installed until that is done.

## 13. Split

Python's `nmb/bot` is 4,132 lines, but the router's share is small. Two merges of one package: **RT-BOT-1a**
(sections 5.1 to 5.5, 5.7; requirements of step a; contract points 1 and 2) and **RT-BOT-1b** (5.3 point 4, the
commands; contract point 3), b only after B-M1..M3 and the owner's answer to Q2. Follow-up **RT-BOT-2**: loss,
latency, jitter and data-cap alerts; a filter of the bot's own; a state shown on the web page.
