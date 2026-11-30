# C-03b implementer's notes: structured log (log, logclient, remote, loglint)

Part C-03b of the accepted brief C-03 (`git show cde5573:docs/briefs/C-03.md`, section 11 Split): `internal/obs/log`,
`internal/obs/logclient`, `internal/obs/remote`, `tools/loglint`, with `spec/log/` and `spec/vectors/log/`. Branch
`pkg/C-03b` from `pkg/C-03a` at `ec18be2` (C-03a's `statefile`, `ipc` and `status` used as they are there; no file of
C-03a changed). Contracts: F-04 on `pkg/F-04` at `11f8cd9` (K-c3 F-04c 3.1-3.3, K-c6 3.6, K-c7 3.8.3, K-c10 3.10.2,
3.10.4, 3.12; K-a6 F-04a 3.5.14; K-d11 F-04d 4.9.5). The brief was written against `90871b7`; `git diff 90871b7
11f8cd9` of F-04c and F-04d changes only translation key families (F-04f 4.2.3: `code.log_level.<level>` instead of
`log.level.<level>`), which this part writes nowhere. No open item of contract rounds 2 and 3 (O-F04-668 … -776) names
C-03 as its settling package.

Written 2026-11-12 on the development PC (Windows with WSL2 Ubuntu 24.04, 4 threads, about 1.8 GB RAM, load about 10,
Go toolchain go1.27.4 fixed by `go.mod`), in low-resource mode (`nice -n 19`, `GOMAXPROCS=1`, `GOFLAGS=-p=1`); the box
(Raspberry Pi 4, Debian 13) was not touched. Standard library only: no new dependency, `go.mod` and `go.sum` unchanged.
Resumed 2026-11-13 by a second implementer after the first was stopped at `991c17a` (tree clean): section 11 says what
the resume checked, found and changed; sections 1, 2, 4, 6, 8 and 10 are updated to it.

Orchestrator decisions applied (2026-11-12): B7 (`file_sink`, `persist_level` in `spec/log/components.json`; `info` for
`update`, `sandbox`, `maint`), B11 (every `[logging]` key live: `Core.Apply`), B22 (`FATAL` → `CRITICAL`, `NOTSET` →
`TRACE` with one `warn` line `config.level_alias`), B24 (`boot` `00000000`, `mono` 0, `clock: unsynced` when the boot is
unknown), B19 (b), (c) as the brief's interim (both confirmations offered, *written* in force; the closing record in
`seq` order). B16 (`restart_reason_next` written with the crash record) is C-03c's: nothing of it is in this part.

## 1. What was built

| Package | Files | Content |
| :--- | :--- | :--- |
| `internal/obs/log` | `doc.go`, `level.go`, `field.go`, `escape.go`, `values.go`, `line.go`, `scrub.go`, `stack.go`, `components.go`, `components_gen.go`, `core.go`, `compstate.go`, `logger.go`, `repeat.go`, `ring.go`, `ringread.go`, `levelctl.go`, `settings.go`, `stream.go`, `folder.go`, `file.go`, `budget.go`, `tail.go`, `tailrun.go`, `failure.go`, `purge.go`, `stop.go`, `verbs.go`, `details.go`, `adapter.go`, `shorten.go` | the line of F-04c 3.6.1 with its own encoder and the length rules of 3.1.9; levels and the configuration names; typed fields; the scrubber hook (fail closed); the component registry (generated table, functions, not variables); `Core` per process with `Logger` per component; repeat suppression and `Once`; the ring with its two queues, `Tail` and `Follow`; the run-time level with `level.json`; `Settings` and live `Apply`; the stream, file and tail sinks with `sink_failed`; `Budget`, `TailCap`, `MixedShare`, `FsSizeOf`; `Purge`; the verbs `log.tail`, `log.follow`, `log.level`, `log.purge`; the status details of `log`; the standard-library adapter and the adapters of `statefile.Notice` and `ipc.Notice`; `ShortenLine` for datagrams |
| `internal/obs/logclient` | `merge.go`, `source.go`, `compat.go`, `idmap.go` | the merge client with per-source cursors and instance stamps, `IPCSource` over a component's socket, `ToCompat`, the API's `IDMap` with `id_epoch`, `since_id`, `last_id`, `lost` |
| `internal/obs/remote` | `target.go`, `message.go`, `queue.go`, `conn.go`, `sink.go`, `writer.go`, `audit.go` | `ParseTarget` with the default ports; RFC 5424 messages of log lines and audit records; `Datagram` (2,048 bytes); octet counting; dialing over UDP, TCP, TLS (1.2+, ECDHE AEAD suites, verification of the host name or the IP SAN); the log queue; the audit queue with `AuditEnqueue`, `WaitDelivered`, `AuditFacts`; confirmation *written* and *acknowledged* (`SIOCOUTQ`); reconnect with backoff; `Details` |
| `tools/loglint` | `main.go`, `load.go`, `rules.go`, `scrubimpl.go`, `testdata/mod/…` | the analysis pass of 3.11.6, source only |
| `spec/log/` | `components.json`, `levels.json`, `limits.json` | the registry with B7's members and the package mapping (O-F04-296); levels, configuration names and aliases, Python's names and numbers, priorities; every limit of this part with the cut rule written out for the C code base |
| `spec/vectors/log/` | `line.json` (11), `cut.json` (11), `level-config.json` (19), `budget.json` (12), `tail-cap.json` (7), `level-ttl.json` (13), `actor-by.json` (14), `compat-record.json` (2), `compat-id.json` (1 scenario, 11 steps), `rfc5424.json` (3) | vectors in F-07's proposed form (as C-03a's), each with `provenance`; Python's cases of `fit_rotation` marked `python_wrong` where Python is wrong (PF-32) |

Size: product code 4,609 lines in `log` (31 files; about 40 % comments; the generated registry 176), 513 in
`logclient`, 1,098 in `remote`, 571 in `loglint`; the brief estimated 1,900, 350, 750 and 350. Tests 2,871, 595, 1,051
and 64 lines plus `testdata/mod`; 90 `Test`, `Fuzz` and `Benchmark` functions; 15 fuzz targets (`FuzzLineEncode`,
`FuzzShortenLine`, `FuzzTailArgs`, `FuzzJournalStream`, `FuzzPendingLines`, `FuzzRunFiles`, `FuzzLevelInput`,
`FuzzToCompat`, `FuzzMergePages`, `FuzzIDMapSince`, `FuzzRFC5424`, `FuzzOctetFrame`, `FuzzParseTarget`,
`FuzzAuditFields`, `FuzzLoglintSource`; the decoder each one covers in section 11.2); `FuzzShortenLine` found a fault (a
line of only `cut` became `{,"cut":1}`), its input is kept in `testdata/fuzz`. Every function within 50 lines, every
file within 500, nesting at most 3, gocyclo at most 15 (no `nmb:allow-long`).

### 1.1 The API the later packages use (as built)

- `log.NewCore(Options{Clock, PID, Scrubber, Synced, Events, Stdout, Journal, Remote, Settings})`; `Core.Register(comp,
  ComponentOptions{Run, Log, Persist, LogFS, Writers, TailKeepers, UID, GID, Purges}) (*Logger, error)` (a second
  writer of a component's file fails here, the error names the folder); `Core.Apply(Settings)`, `SetScrubber`,
  `SetRemote`, `RemoteFailed` (the remote sink's hook), `Details()` (members of the `log` status details), `Tail`,
  `Follow`, `Close` (clean stop), `CrashFlush` (C-03c's crash path calls it).
- `Logger`: `Trace`, `Debug`, `Info`, `Warn(event, msg, fields…)`, `WarnErr`, `Error`, `Crit(event, msg, err,
  fields…)`, `Sub`, `Once(key, period)`, `Enabled`, `SetLevel(level, ttl, by)`, `LevelInForce()` (for
  `status.Options.Level`), `Purge(scope)`, `Verbs(specs)`, `StdWriter()` (for `http.Server.ErrorLog`),
  `StateFileNotice`, `IPCNotice`. Fields: `Str`, `Int`, `Uint`, `Bool`, `Dur`, `TS`, `Code`, `Iface`, `Group`, `Ev`,
  `Maybe(field, known)`.
- Components: `log.CompNetd()` … one function per code of `spec/log/components.json`; `ComponentByCode` for codes that
  arrive as data.
- Shared pure functions for P-11 and C-08: `log.Budget`, `log.MixedShare`, `log.TailCap`, `log.FsSizeOf`.
- `log.DirFolder(*statefile.Dir)` adapts a checked folder; `log.ParseJournalStream`, `log.JournalMatches(env,
  os.Stdout)` for P-10's wiring.
- `logclient.New(sources…)`, `Client.Next(ctx, Args)` → `Batch{Records, Lost, NewInstance}`; `IPCSource{Comp, Clock,
  Target, Specs}`; `ToCompat`, `NewIDMap(epoch)`, `IDMap.Add`, `IDMap.Since`.
- `remote.ParseTarget`, `remote.New(Options{Clock, Target, Level, Hostname, PID, Dialer, RootCAs, Confirm,
  PlainConfirmed, Failed})`; the sink is the core's `RemoteSink` (`Offer`, `MinLevel`, `Details`) and P-05's audit path
  (`AuditEnqueue(seq, line, final)`, `WaitDelivered(ctx, seq)`, `AuditFacts()`), `Close`.

## 2. Test ids and the tests that prove them

Each test was made to fail by a planted fault, one at a time, the file restored after each run (65 plants, the runner in the scratchpad; every one failed its test). The first round showed two tests that could not fail (`TestJournalStream` against a 21-digit part, `TestConformance7D` against a level that survives a reboot); both were made strict and failed in the second round. Three plants of the first round did not compile and were planted again. The resume (2026-11-13) planted 14 faults for the checks it added (runner `scratchpad/c03b-impl/plant.py`, the file restored from `HEAD` after each run, the tree clean after every round); every one failed its test. `TestPagingBounded` could not fail at first against a lost count that overflows (its moving cursor restarted at seq 1 and the read ended after one page); it was made strict and failed; two plants did not compile and were planted again. "Unit tier" = `go test` on the PC (amd64).

| Test id | What it proves (test) | Planted fault → how it failed |
| :--- | :--- | :--- |
| T-C03-01 | line shape, key order with `cut`, UTC `Z` ms, escaping, each byte that starts no valid UTF-8 sequence one U+FFFD (vector `log.line.invalid-utf8-bytes`, added by the resume), no unknown key, trace (`TestLineVectors`, 11 vectors `log/line`); the adapter at info, warn only for `http: panic serving`, 50 client addresses in 60 s one line with `repeated` and no address (`TestStdlibAdapter`) | HTML escaping of < as encoding/json does → `vector_test.go:231: only what JSON requires is escaped (\", \\, \n, \r, \t, lower-case \u00xx); <>& U+2028 DEL`; a run of invalid bytes as one U+FFFD (resume) → `vector_test.go:231: each byte that starts no valid UTF-8 sequence becomes one U+FFFD: a6 c0 …`; the adapter's repeat key keeps the client addresses → `settings_test.go:99: waiting for the flush: context canceled` |
| T-C03-02 | absent unknown value, measured 0, 2^53 as a string, `boot`/`mono` of an unknown boot (B24) (`TestLineVectors`: `absent-optional`, `every-key`, `unknown-boot`) | an unknown optional value is written (Maybe ignores known) → `vector_test.go:231: an unknown optional value is absent, a measured 0 is 0 (Maybe)`; integers above 2^53 - 1 written as numbers → `vector_test.go:231: sub, values of every type, err, stack, src, clock, ev in order; 2^53 as a string, -(2^53-1` |
| T-C03-03 | `Error`/`Crit` with `err` and the caller's stack, ≤ 32 frames; `WarnErr` without a stack (`TestErrorCarriesStack`) | the stack starts above the caller's frame → `logger_test.go:27: schedule_failed: err cron: bad field, first frame "runtime.goexit runtime/asm_amd64.s:1264"` |
| T-C03-04 | default info; invalid → info and one `config.invalid_value`; a deliberate DEBUG kept with `level_note` (Q1); `NOTSET` alias line; `log_started` names level, sinks, why off (`TestDefaultAndConfiguredLevel`) | an invalid level name gives DEBUG (Python's PF-02) → `logger_test.go:57: an invalid level gave debug` |
| T-C03-05 | debug 10 min on netd only, back on the fake clock, both events with `by`, a restart in the window keeps the end (`level.json`, one `boot`), `StepWall` ±2 h changes nothing (`TestRunTimeLevel`); another boot ends it (`TestLevelOfAnotherBoot`); `level.json` read back: an end more than 24 h ahead (one that overflowed the duration included) or in the past ends the level and removes the file, 10 minutes ahead is resumed (`TestLevelFileReadBack`, `FuzzRunFiles`) | a level.json of another boot is taken → `levelctl_test.go:108: a level of the boot before was taken`; level.json never written: a restart inside the window loses the level → `levelctl_test.go:45: level.json:`; the stored window not bounded (the code before the resume) → `readback_test.go:68: until_mono 25h0m0s ahead: resumed true (want false), level debug, file <nil>` |
| T-C03-06 | `log.level` over the component's socket, answer with the end, `*` as the API's loop, a caller outside the list refused, `log.purge` refused for the API (`TestLogLevelVerb`; one process, real socket) | log.level open to any component → `verbs_test.go:119: a caller outside the list: <nil>, level debug` |
| T-C03-07 | compatibility record with Python's fields in order and `ts_iso` with the offset (`TestCompatRecordVectors`, `log/compat-record`); `log/compat-id-two-processes` with an API restart (`TestCompatIDVectors`); `IDMap.Since` with the caller's limit below 0, 0 or above the map, ids rising and above since_id unless lost (`TestSinceLimitBounds`, `FuzzIDMapSince`) | the limit not clamped (before the resume) → `panic: runtime error: slice bounds out of range [5:4]`; ts_iso without the offset (Python's form) → `compat_test.go:61: log.compat.error-line:`; a since_id of another epoch is read as this epoch's → `compat_test.go:133: log.compat-id.two-processes step 8: got null null last 6 lost false, want {Messages:[a1 b1` |
| T-C03-08 | strict `$JOURNAL_STREAM`, the prefix only for the matching device and inode, none for a pipe or another inode, `<3>`, `<4>`, `<6>` written (`TestJournalStream`, `FuzzJournalStream`) | parts of more than 20 digits accepted → `stream_test.go:22: "000000000000000000001:2" was accepted`; the inode is not compared → `stream_test.go:47: a pipe or another inode got the prefix` |
| T-C03-09 | fixed 60 s window, flush at its end and at a stop, suppressed lines in no sink (contiguous `seq`, the stream), `repeated` refused from a caller (`TestRepeatSuppression`); `Once(key, 6 h)` against a wall step (`TestOncePerPeriod`); the 512-key bound (`TestRepeatTableBound`) | a repeat extends the window (not fixed) → `logger_test.go:107: waiting for the flush line: context canceled`; pending counts are not written at a clean stop → `logger_test.go:122: the pending count at a clean stop: 4 lines, last map[boot:00000001 comp:netd event:link_fl`; the table of open windows is not bounded → `extra_test.go:55: waiting for the early flushes: context canceled` |
| T-C03-10 | the 12 `log/budget` vectors with Python's cases (`TestBudgetVectors`); rotation with the stable names, oldest the highest number (`TestFileRotation`) | the budget ignores the other writers (Python's PF-08) → `budget_test.go:33: log.budget.16mib-12-writers: 16 MiB shared by 12 writers: 279,620 bytes with 1 copy`; an unknown size keeps the configured rotation (Python's PF-32) → `budget_test.go:33: log.budget.unknown: size unknown: off with fs_unknown; Python keeps (1000, 3) (test_log_bud`; rotation keeps no copies → `file_test.go:63: files: map[netd.jsonl:65418]` |
| T-C03-11 | full disk (`ENOSPC`) and a closed stdout at once: no block, one `sink_failed` a minute per sink to the others, the ring holds them, no loop, the status codes (`TestFullDiskAndClosedStdout`); files within their budget and 40 % of a 16 and a 48 MiB RAM disk with 12 writers at debug (`TestFilesWithinShare`) | sink_failed not rate-limited → `file_test.go:141: sink_failed lines per sink: map[file:601 stream:601] (1202 lines), want 3 each`; the budget ignores the other writers → `extra_test.go:40: 16 MiB: the log files hold 9902645 bytes, more than 40 % (6710886)` |
| T-C03-12 | a second writer refused at start, after a rotation and after a purge, the error naming `LOG/netd` (`TestSecondWriterRefused`; the folder opened afresh in one process) | a second writer is not refused → `file_test.go:175: at start: a second writer got <nil>` |
| T-C03-13 | F-04a's defaults; level, `max_bytes`, `backup_count`, `file_enabled`, `console_enabled`, `debug_ttl_min` applied live (`TestSettingsLive`) | max_bytes, backup_count and file_enabled not applied live → `settings_test.go:36: rotation not applied: {FileBytes:5242880 Backups:2 Enabled:true OffReason:}` |
| T-C03-14 | 5,000 / 2 MiB, reserved share under a debug flood, debug at info, trace only at trace (`TestRingLimitsAndReservedShare`); filters, `q` not over keys or stamp, merge by `seq`, paging with `more` both ways (`TestRingReading`); `lost` by `seq` gaps, filtered lines not lost (`TestRingLost`, since the resume without a stream: under load the stream's queue filled during its flood and the `sink_failed` line, rightly written, broke its counts in 8 of 40 runs at `991c17a`; 25 of 25 runs of every `TestRing*` passed after) | no reserved share: info lines go first → `ring_test.go:41: after a debug flood: 5000 lines, 0 of info and above`; lost counts held lines too → `ring_test.go:123: lost 5900 with 200 records (more true), want 901 and a full page`; q searches the whole line, key names and stamp included → `ring_test.go:93: filter {MinLevel:info LevelSet:false Comp: Sub: Q:boot Limit:0 After:0x8872211a4c0}: 4 record` |
| T-C03-15 | seeded secrets (12 kinds) never in the stream, ring, file or tail, the stack scrubbed, names refused, a private address kept (`TestSecretsNeverInALine`, fake scrubber); remote lines (`TestCoreToRemote`); loglint on the module and on planted call sites (`TestModulePasses`, `TestPlantedCallSites`) | Str values not scrubbed → `secrets_test.go:49: host.Secrets: secret #1 appears in stream`; secret-named fields not refused → `secrets_test.go:62: a password field was not refused by its name: [map[boot:00000001 comp:netd event:named_pas`; msg not scrubbed: the remote line carries the secret → `core_test.go:60: host.Secrets: secret #1 appears in remote`; loglint misses a reserved key → `main_test.go:35: exit 1, findings:` |
| T-C03-16 | two processes merged by time then `seq`, each record once, `lost` after an overflow (`TestMergeTwoProcesses`); over the socket with `log.follow` (`TestIPCSourceAndFollow`); pages of a source that always says more end the read: a cursor that does not move, a page without records, `RingLines` records, `RingBytes` of large records; a lost count stops at the largest int64 (`TestPagingBounded`, `FuzzMergePages`) | the sources are concatenated, not merged → `merge_test.go:47: merged: [a1 a2 a3 b1 b2 b3] <nil> lossy false`; each bound left out alone → `bounds_test.go:83: a cursor that does not move: 5000 calls (at most 1)`, `… a page without records: 100001 calls (at most 1)`, `… a moving cursor: 17477 calls (at most 5000)`, `… large records: 5000 calls (at most 132)`; the plain sum → `… a moving cursor: 5000 calls (at most 5000), 5000 records, lost -5000` |
| T-C03-17 | warn+ and `component_start`, every 15 min only with new lines, two generations within the cap of 32 keepers, `info` of `update` (B7) (`TestTailContentAndTimer`); stop bounds (`TestTailStopBounds`); caps 1..32 and 33 refused (`TestTailCapVectors`); `tail.pending` read back: only lines of the library reach the buffer, a damaged line, one with a raw escape sequence, one over 16 KiB and a part line dropped and counted into `tail_dropped` (`TestPendingReadBack`, `FuzzPendingLines`) | the tail takes info lines of every component → `tail_test.go:64: tail after 15 minutes:`; one generation that grows past half the cap → `tail_test.go:81: generations: active 16230 bytes, .1 0 bytes, each at most 16 KiB`; every byte of tail.pending taken (before the resume) → `readback_test.go:46: taken from tail.pending: "…not a line\n{\"msg\":\"\x1b[2J\"}…` |
| T-C03-18 | no LOG/PERSIST root: no file anywhere; LOG on a persistent file system: off with `persistent_fs` and one `log_file_off` (`TestSinksWithoutRoots`) | a log file on a persistent file system → `file_test.go:205: /tmp/t458485599/g/TestSinksWithoutRoots1011451696/001/log/netd holds map[probe.jsonl:532]` |
| T-C03-19 | RFC 5424 vectors (`TestRFC5424Vectors`); 2,048-byte datagrams (`TestUDPDatagram`); octet counting, MSG byte for byte, `last_delivered_ts`, plain only when confirmed (`TestTCPLogPath`); queue bound, debug/info first, never blocks (`TestLogQueueBounds`); every message and datagram of any line, level, time, host, component, event and pid parses with a strict reader of RFC 5424 6 written from the grammar (`FuzzRFC5424`), frames back to back read back by a strict RFC 6587 3.4.1 reader (`FuzzOctetFrame`); a time not in the library's form is the NILVALUE, no BOM before a MSG that is not UTF-8 (`TestRFC5424Strict`) | datagrams above 2,048 bytes → `message_test.go:68: 10228 bytes: <nil>`; plain syslog to an unconfirmed target (Q2) → `sink_test.go:84: an unconfirmed plain target: map[audit:map[encrypted:false queued:0 queued_bytes:0 usable:tru`; the log queue drops warn lines like debug → `sink_test.go:114: queue 1024 lines, 204 warn, 3976 dropped`; the time copied as printable text (before the resume) → `message_test.go:121: time "2026-11-12T10:00:00,123Z": … not RFC 5424, want "-"`; the BOM always → `message_test.go:126: a line that is not UTF-8 got the BOM` |
| T-C03-40 | C-03b's half on the unit tier: structured lines, debug for one component with an end, one PERSIST write at the clean stop, the tail kept and the ring and the raised level gone after a reboot (`TestConformance7D`) | a raised level survives the reboot → `conformance_test.go:52: a raised level survived the reboot` |
| T-C03-41 | a simulated day: 135 writes, 70,333 bytes to PERSIST, limit 142; boot partition empty (`TestSimulatedDayFlashBudget`) | 60 clean-stop flushes an hour → `day_test.go:80: 160 writes to PERSIST in a simulated day, more than 142` |
| T-C03-42 | lines, rotations, drops per sink, persistent ops and bytes (`TestStatusCounters`) | persistent writes not counted → `settings_test.go:69: waiting for the tail flush: context canceled` |
| T-C03-52 | scope all item by item, foreign files left, `tail.pending` removed, the ring emptied, a purge marked while not running done at the next start (`TestPurgeAll`) | tail.pending not purged → `purge_test.go:49: cleared: [{Item:ring Bytes:218148 Count:602} {Item:rotated Bytes:130680 Count:2} {Item:file `; a purge marked while not running is not done at start → `purge_test.go:69: the purge marked while netd was not running was not done at its start` |
| T-C03-53 | rotated first (two copies), then oversized only over 1 MiB, the writer keeps writing (`TestGuardOrder`) | oversized empties an active file of any size → `purge_test.go:100: oversized with a small active file: [{Item:file Bytes:356 Count:1}]` |
| T-C03-62 | the vector tests of all three packages under `qemu-aarch64-static` and `qemu-arm-static` before the gate; `FsSizeOf` with the 32-bit field types (`TestFsSizeOf`); the whole packages in the gate's runs C-F | not planted again: the same vector tests as T-C03-01, -02, -10, -68, -87, -88, whose planted faults are listed there (planted on amd64 only) |
| T-C03-63 | `BenchmarkDebugLineAtInfo`, `BenchmarkDisabledTrace`, `BenchmarkRingParallel`, `BenchmarkErrorWithStack`, `BenchmarkTailFlush` (figures in section 9; not pass/fail) | — (benchmarks) |
| T-C03-64 | (a) `TestAuditResendAfterCut` (since the resume per connection and deterministic: nothing is acknowledged while the first connection lives, so the next must begin again at record 1; each connection's records consecutive; the gate's self-test run hung in the earlier form, section 10); (b) `TestAuditQueueNeverDrops`; (c) unit tier `TestAuditConfirmModes`; (d), (f) `TestAuditRefusals`; (e) `TestRFC5424Vectors` (`log.rfc5424.audit`), and `FuzzAuditFields` parses the message of every accepted record with the strict reader (PRI 109, `maint`, MSGID the action, MSG the record byte for byte); (g) `TestAuditClosingOrder` | (a) no resend after a reconnect → `audit_test.go:70: waiting for the last record read: context canceled` (2026-11-12; in the earlier form a planted "no resend" also passed when nothing was lost at the cut, so the resume made the test deterministic and planted again: no resend → `audit_test.go:83: 2 connections with records; the cut one must carry 200 and the next begin at 1`; two records swapped at the resend → `audit_test.go:81: connection 1, message 1: seq 1 (highest before 200): a gap or a record out of order`); (b) no place for the closing record → `audit_test.go:109: the closing record: remote: audit_queue_full`; (c) acknowledged confirms at the write → `audit_test.go:158: acknowledged mode without acknowledgement: <nil>`; (d) UDP usable for audit records → `audit_test.go:179: UDP: <nil> usable true`; (f) a gap in seq accepted → `audit_test.go:196: a gap in seq: <nil>`; (e) the audit facility → `message_test.go:49: log.rfc5424.audit:`; (g) the closing record sent first → `audit_test.go:224: waiting for the closing record: context canceled` |
| T-C03-67 | no scrubber: free text withheld, `withheld` counted, codes and numbers written, the scrubber back at run time (`TestNoScrubberFailsClosed`); loglint's `scrubber` rule (`TestPlantedCallSites`) | free text passes without a scrubber → `secrets_test.go:91: without a scrubber: map[boot:00000001 comp:web err:test-token-0000000000000001 event:login`; a pass-through Scrubber outside C-04 not found → `main_test.go:35: exit 1, findings:` |
| T-C03-68 | the 11 `log/cut` vectors with the invariants of 3.1.9 (`TestCutVectors`), the hand-computed case (`TestCutByHand`), `FuzzLineEncode` (its oracle since the resume per byte, as the encoder: the gate's fuzz run found `"\xa6\xc0"`, which `strings.ToValidUTF8` made one U+FFFD; the input is kept in `testdata/fuzz/FuzzLineEncode`) | the marker does not count toward the limit → `cut_test.go:77: msg is 1041 bytes, limit 1024` |
| T-C03-69 | the same pid and a seq past the cursor: read from the oldest with `NewInstance`; a broken connection continues without a duplicate (`TestCursorAcrossRestart`) | a new instance read with the old cursor → `merge_test.go:96: a new instance: [new instance new instance new instance new instance new instance new instan` |
| T-C03-74 | a pipe nobody reads: no block, drops counted, one `sink_failed` a minute (`TestStalledStream`) | the caller waits on a full stream → `panic: test timed out after 3m0s` |
| T-C03-86 | Go table = `spec/log/components.json`, every work-plan package mapped once, `Component` not constructible outside (`TestComponentsMatchSpec`) | the Go table differs from spec/log/components.json → `registry_test.go:94: row 31: Go {comp:{code:update} fileSink:true persistLevel:4}, spec {Code:update FileSink:` |
| T-C03-87 | the 19 `log/level-config` vectors (`TestLevelConfigVectors`; the resume added `log.level.non-ascii-invalid`); any name: a valid level, ASCII case only, the written name reads back exact (`FuzzLevelInput`) | CRIT runs at DEBUG (Python's PF-34) → `budget_test.go:112: log.level.crit-alias: "CRIT" → debug DEBUG alias, want {Level:crit Written:CRITICAL Note:a`; Unicode case folding (before the resume) → `budget_test.go:125: log.level.non-ascii-invalid: "warnıng" → warn WARNING exact, want {Level:info Written:INFO Note:invalid}` |
| T-C03-88 | the 13 `log/level-ttl` vectors, `warn` with 0, `debug` with 0 refused (`TestTTLRules`); `log.level`'s args from another process, decoded strictly: an accepted one has an actor, a level and a ttl in range (`FuzzLevelInput`) | ttl 0 accepted for debug → `levelctl_test.go:132: log.level-ttl.debug-0: debug ttl 0: <nil>, want accepted false` |
| T-C03-89 | default ports, encrypted only for TLS, invalid targets, `remote_level` any case (`TestTargets`, `FuzzParseTarget`); IP SAN accepted, missing IP SAN and wrong name refused with nothing sent (`TestTLSTargets`) | the TLS default port 514 → `sink_test.go:34: "syslog+tls://syslog.example.com": {Kind:tls Host:syslog.example.com Port:514 IP:false} <nil>`; the certificate not verified → `sink_test.go:157: waiting for the refusal: context canceled` |
| T-C03-92 | 20 clean restarts in 40 min: 6 writes, 14 lines in `tail.pending`, all 20 written an hour later; a 20-minute crash loop: one or two writes (`TestTailStopBounds`); `flush.json` read back: a stamp after now or below 0 makes it no record, so a planted file cannot hold back the crash flushes (`TestFlushFileReadBack`, `FuzzRunFiles`) | clean stops not bounded → `tail_test.go:113: 20 writes to PERSIST in 20 clean restarts within 40 minutes, want 6`; crash flushes not bounded → `tail_test.go:136: 20 writes in a 20-minute crash loop, want one or two (at most one per 10 minutes)`; stamps not checked (before the resume) → `readback_test.go:88: last 14831000 clean 11231000 (now 11231000): record true, crash flush allowed false` |
| T-C03-93 | `MixedShare` (`TestMixedShare`) | 20 % without one shared file system → `budget_test.go:68: python units 1, one file system false: 20, want 40` |
| T-C03-94 | the 14 `log/actor-by` vectors over the socket, refused values in no event, line or stream (`TestActorByVectors`) | upper-case hex accepted in by → `verbs_test.go:152: log.actor-by.maint-0123456789ABCDEF: by "maint:0123456789ABCDEF": <nil>` |
| C-03a request 9 | `statefile.Notice` and `ipc.Notice` as lines with repeat suppression (`TestNoticeAdapters`) | an absent_normal file reported at warn → `extra_test.go:83: state file lines: [map[boot:00000001 comp:netd event:state_file_absent level:warn mono:1.123` |

## 3. Open items settled here, with their tests

The brief settled them in its text (13.1, 13.4); this part builds them. Items of C-03a (O-F04-340 … -355, -425, -652 …
-654), of C-03c (O-F04-290, -335 … -339, -361) and of C-03d are not repeated here.

| Item | S | Built as | Test |
| :--- | :--- | :--- | :--- |
| O-F04-037 | **S** | `byOK`: `^(owner\|cli\|bot\|collector\|box\|maint:[0-9a-f]{16})$` checked before anything else; refused with `invalid`, issue `by`, never echoed, level unchanged | `TestActorByVectors` (`log/actor-by`), `TestRunTimeLevel` |
| O-F04-038 | | ring at `debug`+, `trace` only while the component is at trace; reserved share 1,000 lines / 512 KiB | `TestRingLimitsAndReservedShare` |
| O-F04-043, O-F04-364 | | `CheckTTL`: 0 only with info+, else 60..86400; `limits.json` states the 0 case | `TestTTLRules` (`log/level-ttl`) |
| O-F04-044 | | `cut` in the key table, last | `TestLineVectors`, `TestCutVectors` |
| O-F04-158, O-F04-366 | | default ports 514/514/6514; TLS verified for the name or the IP SAN, never a plain fallback; plain shown `encrypted: false`; `remote_level` any case | `TestTargets`, `TestTLSTargets`, `FuzzParseTarget` |
| O-F04-295, O-F04-323 | **S** | the `Scrubber` interface in C-04's terms; no default implementation; fail closed (`withheld: no scrubber`, `values.withheld`); loglint refuses a non-test implementation outside `internal/redact` and the test bed | `TestNoScrubberFailsClosed`, `TestLineVectors` (`no-scrubber`), loglint `TestPlantedCallSites` |
| O-F04-296 | | registry with the codes and the package mapping of 3.11.8; generated functions; `Component` has only an unexported field | `TestComponentsMatchSpec` |
| O-F04-297, O-F04-322 | | encoded-byte limits, field markers, values members dropped from the last back, line `cut` | `TestCutVectors` (`log/cut`), `TestCutByHand`, `FuzzLineEncode` |
| O-F04-298 | | `sink_failed` once a minute per sink and component to the other sinks; internal lines never reported again | `TestFullDiskAndClosedStdout`, `TestStalledStream` |
| O-F04-299 | | `FATAL` → crit, `NOTSET` → trace, any case, written back as `CRITICAL`, `TRACE` | `TestLevelConfigVectors` (`log/level-config`) |
| O-F04-319 | | the client keeps a cursor with the instance stamp; a changed stamp reads the new instance from its oldest record with the batch marked | `TestCursorAcrossRestart` |
| O-F04-320 | | two queues merged by `seq`; `lost` by `seq` gaps of either queue; filtered lines not lost | `TestRingLost`, `TestRingReading` |
| O-F04-321 | | fixed window from the written line; flush at its end and at a stop; suppressed lines in no sink; `repeated` reserved | `TestRepeatSuppression` |
| O-F04-325 | | RFC 5424 mapping, UDP ≤ 2,048 with the shortened line, octet counting, a non-blocking bounded queue, "default sink" never a built-in target | `TestRFC5424Vectors`, `TestUDPDatagram`, `TestTCPLogPath`, `TestLogQueueBounds`, `TestCoreToRemote` |
| O-F04-326 | | tail cap `TailCap(n)`, two generations by append, clean-stop flushes ≤ 6 an hour, crash flushes ≤ 1 per 10 min, the rest in `tail.pending` | `TestTailContentAndTimer`, `TestTailStopBounds`, `TestTailCapVectors` |
| O-F04-327 | | `Budget`: copies reduced, then one file ≥ 256 KiB, else off with `too_small` | `TestBudgetVectors` |
| O-F04-328 | | default ttl from `debug_ttl_min`; the socket names the component; `*` is the API's loop | `TestLogLevelVerb`, `TestSettingsLive` |
| O-F04-353 (C-03b's half) | | `log.tail` pages by the payload limit with `more` both ways | `TestRingReading` |
| O-F04-359 | | the stream's goroutine and bounded channel; drops counted | `TestStalledStream` |
| O-F04-363 (C-03b's half) | | persistent writes counted per component in the status | `TestSimulatedDayFlashBudget`, `TestStatusCounters` |

## 4. Where the code differs from the contract or the brief, and why

1. **Rotation without a rename of statefile** (brief 3.5.2-3.5.4: `rename(2)` inside the folder descriptor).
   `statefile.Dir` at `ec18be2` has no rename. `log.DirFolder` uses one as soon as `statefile.Dir` has
   `Rename(from, to string) error` (request R1, picked up by an interface check, no change here); until then a file is
   moved by a strict read, an atomic write of the copy (`fsync`, folder `fsync` on PERSIST) and the removal of the
   original. Cost: memory of one file at rotation (≤ `max_bytes`, 5 MiB by default) and, for the persistent tail, the
   generation is written twice (≤ 128 KiB, once per generation change; counted in the status and in T-C03-41).
2. **Emptying a file is remove and create** (brief 3.5.3: `ftruncate` of the own `O_APPEND` descriptor). `Appender`
   has no truncate (request R2). The file sink's own goroutine removes the file and creates it at the next line;
   nothing is cut under another writer, but a reader that holds the old file open keeps its bytes until it closes it.
3. **No `O_EXCL` on the new active file** (brief 3.5.3): `statefile.OpenAppend` creates with `O_CREAT`. Under the
   folder lock no other writer exists, so the difference is only a planted name between rename and open, which
   `OpenAppend`'s checks (regular, one link, owner) refuse.
4. **Sizes of files from an earlier run** are measured by opening them for append (statefile's `Entry` has no size,
   request R3); the name is checked with `Lstat` first, so nothing is created.
5. **`flush.json` has `last_flush_mono`** besides `clean_flush_mono` (brief 3.5.4 names only the latter): the crash
   bound "only when the last persistent flush of that component is older than 10 min" needs the time of the last flush
   across processes of a crash loop. Optional member; a register row change of this part's own file (B23).
6. **A tail flush larger than half the cap keeps the newest lines**: with n = 32 the generation is 16 KiB and the
   buffer 64 KiB; the lines left out are counted into the next `tail_dropped` line.
7. **`log.follow` events have the shape of the `log.tail` result** (`{records, cursor, lost, more}`, one page per
   event); F-04c 3.10.2 says "stream of records". So `lost` reaches the follower in the stream.
8. **`log.tail`/`log.follow` filters**: `level` is a record code (`debug` …), not a configuration name; `comp` and
   `sub` are prefixes of the key grammar; `q` folds ASCII letters only (other bytes exact); default `limit` 200.
9. **The adapter for standard-library output** covers the `log` package (`StdWriter`); no `slog.Handler` was built:
   no NMB code may use slog's default logger (loglint), and no standard-library package this module uses logs through
   slog.
10. **`plain_unconfirmed`** is a new state of `details.remote.state` (owner question Q2, section 5); `collector` is
    `target_invalid` for log lines until B14 exists (brief 3.5.5 names only the audit path's `usable = false`).
11. **The remote sink reads its connection** (a reader goroutine per TCP or TLS connection) to see a peer that closed
    or reset it while nothing is written; then it reconnects and resends from the oldest unconfirmed audit record.
12. **B19 (b) found a limit of *acknowledged***: a receiver that closes its connection with unread data loses records
    its TCP had acknowledged (seen in this part's test with a receiver that cut after 200 records; the test now cuts on
    the writer's side). *Acknowledged* proves that the peer's kernel took the bytes, not that the receiver read them;
    only a receiver's own acknowledgement per `seq` (the collector's, B14) closes that. For the orchestrator with B19.
13. **`sink_failed` lines** carry `comp: log` and go through the failing component's own sinks (its tail and file), or
    the process sinks for a stream or remote failure. They are written by a goroutine of their own, because the
    failure may be seen while the Core's lock is held.
14. **`refused_field`** holds the refused names comma-joined (cut to 200 bytes); a caller's reserved key and a key
    outside the grammar are refused the same way. The logger's own members come first in `values`, so the value rule
    (members dropped from the last back) keeps them longest.
15. **The line rule never reaches `stack` or `msg`** with the limits of F-04c 3.12: everything but `values` is at most
    about 11.6 KiB, so dropping `values` members always fits a line (vector `log.cut.line-values-enough`). The order
    values, stack, msg is still built for both code bases.
16. **`message` of the compatibility view** is the event code when `msg` is empty (F-04c 3.6.6 "and ` <event>` when
    `msg` is empty" read without the space); `last_id` of an answer cut by `limit` is the id before the first record
    left out, so polling from it leaves no gap.
17. **Brief 3.4 "the download … plus the tail of the component files, read from the end"**: the ring part is
    bounded; the file part needs a read from the end in statefile (request R4) and is not built.
18. **`tail.pending` read back** (brief 7: "log file tails at the next start … treated as untrusted text, scrubbed"):
    each line is checked by its form (`pendingLines`: a JSON object within 16 KiB with its `"\n"`, no byte below
    U+0020) and dropped and counted when it is no line of the library; the kept lines are not scrubbed again: each was
    scrubbed when it was encoded, `RUN/<comp>/` is written only by the component's own user (statefile's owner
    check), and a scrub of a whole JSON line could break it (a match across a quote). (resume)
19. **Level names in ASCII case only**: F-04a 3.5.14's "any case" is read as ASCII case (as C's `toupper`), so both
    code bases agree; Go's `strings.ToUpper`, like Python's `str.upper`, read `warnıng` (U+0131) as `WARNING`
    (vector `log.level.non-ascii-invalid`, marked `python_wrong`). Spaces and tabs around the name are trimmed as
    before; other Unicode spaces are no longer trimmed (the name is then invalid: info and one warn line). (resume)
20. **RFC 5424 TIMESTAMP and BOM**: TIMESTAMP is the NILVALUE when the line's time is not the library's form (it
    always is; the check makes the message valid for any input); MSG gets the BOM only when it is UTF-8 (RFC 5424
    6.4; the library's lines always are, so the vectors are unchanged). (resume)
21. **The merge client reads at most a ring's worth per source and call** (`RingLines` records or `RingBytes`) and
    ends a read at a page that says more without a record or without moving the cursor (brief 3.4: pages until no
    more); the rest is read by the next call from the cursor kept, so nothing is lost. (resume)
22. **`level.json` and `flush.json` are checked beyond their members** (brief 3.3 and 3.5.4 name the members only):
    `until_mono` at most 24 h after now, flush stamps in [0, now] of the boot; anything else counts as no file.
    (resume)

## 5. Owner questions still open: the provisional behaviour (a setting, not a redesign)

- **Q1** (a migrated `DEBUG`): a configured `DEBUG` or `TRACE` is kept; the `log` status details show `level_note:
  debug_configured` for that component; nothing changes silently (`levelNote`, `TestDefaultAndConfiguredLevel`). A
  different answer changes `levelNote` and `Core.Apply` only.
- **Q2** (plain syslog off the box): `remote.Options.PlainConfirmed(Target) bool` is the owner's confirmation that a
  plain target is on the box's own network or reached through the box's VPN, never decided from the address; without
  it a `syslog+udp`/`syslog+tcp` target sends nothing (`plain_unconfirmed`). TLS works without it. Who keeps the
  confirmation (P-05, N-18, the settings) is open; P-10 wires the function (`TestTCPLogPath`).
- **Q4** (file on a persistent file system): the file sink is off there with `file: {on: false, off: persistent_fs}` in
  the status and one `log_file_off` line; no new key (`TestSinksWithoutRoots`).
- Q3 (kernel buffer, system syslog files) and Q5 (system log view) are C-03c's and P-06's; this part's purge never
  touches either.

## 6. Not done, and why

1. **Namespace and QEMU-guest tiers** (F-06b, F-06c not on this branch): T-C03-06 and T-C03-12 run in one process
   (the socket and the folder lock opened afresh), not across processes with second users; T-C03-11 on the unit tier
   with an injected `ENOSPC` instead of `host.SmallFS`; T-C03-64 (c) on the unit tier with a fake `SIOCOUTQ` instead
   of `tb.Impair`; T-C03-40 on the unit tier.
2. **T-C03-15 against C-04's real scrubber**: C-04 does not exist; the test runs against a fake that masks the seeded
   values. The gate must refuse a release while only this ran (request R6). loglint's `name` rule waits for C-04's
   `spec/redact/names.json` (it runs with `-names` when given).
3. **T-C03-62**: the vector tests of this part ran under QEMU user mode on arm64 and arm v7 on 2026-11-12 (first
   implementer; not repeated by the resume); the whole packages ran there in the gate's runs C, E and F; run D did not
   reach them, and the same run of the four packages afterwards passed (section 10).
4. **T-C03-07 against F-05's goldens**: no golden of `/api/dev/logs` or `nmb-cli logs --json` exists yet; the field
   set is written from `devlog.py@ad3758c:88-102`.
5. **`SIOCOUTQ` in the kernel source**: `tcp_ioctl` in `net/ipv4/tcp.c` of the image kernels (6.12.107, 6.12.112) was
   not read (no kernel source on the PC, no network for tests). *Acknowledged* is not the mode in force (B19 (b)
   open), and its test checks the logic with a fake count; on the real loopback socket the ioctl answered.
6. **The B21 (d) copy bit** is stored per ring entry (`written`) but not offered as a filter member until B21 is
   accepted.
7. **Not this part**: crash records, restart reasons, stacks on request, slow parts, the system log view (C-03c), the
   USB copy (C-03d), the API routes (S-08), the `debug.*` verbs.

## 7. Requests to the orchestrator

1. **C-03a** (its folders are not changed here): R1 `(*statefile.Dir).Rename(from, to string) error` (renameat on
   single names, folder `fsync` on a persistent root); R2 `(*Appender).Truncate() error`; R3 `Entry.Size int64`; R4 a
   bounded read from the end of a file (`ReadTail(name, rule, n)`), for the download of 3.4. R1-R3 are taken up
   without a change of this part (R1 by an interface check; R2, R3 replace the interim of section 4).
2. **Shared files**: none changed. `CHANGELOG.md` (Unreleased, Added): "Native build: the structured log of every
   component (one JSON line, a run-time debug level per component that ends by itself, a RAM ring, the journal with
   priorities, a log file that fits its RAM disk, warnings kept across a reboot at most every 15 minutes), the merge of
   the component logs with the compatibility view, the remote log sink (syslog over TLS, or plain TCP or UDP only to a
   confirmed network) and the audit path of maintenance mode (C-03b)." Changed: "The developer log is JSON in UTC;
   `[logging] level = CRIT` runs at critical (it ran at DEBUG), `FATAL` and `NOTSET` are read as `CRITICAL` and
   `TRACE`; a purge of the logs no longer deletes events." `WORK_STATUS.md`: C-03b implemented, waiting for the
   verifier. `go.mod`, `go.sum`, `docs/DEPENDENCIES.md`: nothing.
3. **Gate (`tools/*.sh`)**: run `tools/loglint` in `analyse.sh` (with `-names spec/redact/names.json` once C-04 has
   it) and make it part of the gate's self-test; refuse a release while T-C03-15 ran only against the fake scrubber
   (R6).
4. **Integrator, `spec/`**: rows of `spec/ipc/verbs.json` for `log.tail`, `log.follow` (stream), `log.level` (callers
   `web`) and `log.purge` (`storage`) as `log.VerbSpecs()`; `spec/status/log.schema.json` from `Core.Details` and
   `remote.Sink.Details` (members in section 1.1; `state` with `plain_unconfirmed`); the register rows of
   `RUN/<comp>/level.json`, `flush.json` (with `last_flush_mono`), `tail.pending` (0600; 4 KiB, 4 KiB, 64 KiB); the
   meta-schemas `log-components`, `log-levels`, `log-limits` and the vector ops `line`, `budget`, `tail_cap`,
   `level_config`, `level_ttl`, `actor_by`, `compat_record`, `compat_id`, `rfc5424` (F-07); F-07's `specgen` to
   generate `components_gen.go` (written by hand, checked by `TestComponentsMatchSpec`). New log event codes of this
   part: `log_started`, `log_level_changed`, `log_level_restored`, `log_file_off`, `sink_failed`, `tail_dropped`,
   `config.invalid_value`, `config.level_alias`, `lib_log`, `lib_log_raw`, `bad_event`.
5. **F-06**: adopt the syslog receiver of `internal/obs/remote/main_test.go` (TCP with octet counting, TLS with a test
   CA made at run time, UDP; the writer-side cut `cutDialer`) as `fakes/syslog`; F-06b's `netns.Users` and `tb.Impair`
   and F-06f's `FailFS` for the tiers of section 6.1.
6. **P-10** (wiring): one `log.Core` per process (`PID`, `Synced` from `ClockSync`, `Stdout` and `Journal` from
   `log.JournalMatches(os.Getenv("JOURNAL_STREAM"), os.Stdout)`, read once at start); per component the folders from
   the path table (`log.DirFolder`), `LogFS` from `Mounts` and `Statvfs` (`log.FsSizeOf`), `Writers` and
   `TailKeepers` from the unit list (refuse more than 32 tail keepers); `status.Options.Level` = `Logger.LevelInForce`;
   `remote.Options.Failed` = `Core.RemoteFailed`; `Core.Apply` from C-01's change notice; `ipc.Config.Notice` =
   `Logger.IPCNotice`; statefile readers with `Logger.StateFileNotice`.
7. **C-04**: `redact.Live` implements `log.Scrubber`; `spec/redact/names.json` for loglint.
8. **C-07**: an adapter from `log.EventSink.AddEvent(kind, fields…)` to its typed constructors of `log_level_changed`
   and `log_level_restored`.
9. **C-08**: `log.PurgeMarker` (`PendingPurge`, `PurgeDone`) over its purge marker verb; `log.Budget` and
   `log.MixedShare` for the guard.
10. **P-05**: `remote.Sink.AuditEnqueue` takes the record with `ts` (int ms) and `action` members (both required, for
    the header); errors `ErrAuditQueueFull`, `ErrAuditInvalid`, `ErrAuditUnconfirmed`, `ErrAuditNoTarget`.
11. **B19 (b)**: section 4 point 12.
12. **C-03a's fix round renamed `ipc.Verb.Stream` to `HandleStream`** (`pkg/C-03a` at `b19ac39`). When this branch
    is rebased on or merged with C-03a after that round, `internal/obs/log/verbs.go:43` needs `HandleStream:` in place
    of `Stream:`. Checked in a scratch copy (this branch's tree with `internal/statefile`, `internal/ipc` and
    `internal/status` of `b19ac39`): with that one change `go vet` of the four packages is clean, and their tests
    (section 11.4). Nothing in C-03a's folders is changed here; the line stays as it is until the base moves.

## 8. Security review (Quality Bar 7, the implementer's own pass)

- **Secrets**: every free-text field (`msg`, `err`, `stack`, `Str` values, a refused event code) passes the scrubber
  once, outside every lock; without one it is withheld (fail closed); secret-named fields are refused by name; the
  remote and the datagram lines are the scrubbed lines; stack file names keep only their last two elements (no build
  folder with a user name). Tested with `host.Secrets` (T-C03-15, T-C03-67, `TestCoreToRemote`).
- **Log injection**: JSON escaping of every control character; invalid UTF-8 replaced; RFC 5424 header fields
  printable US-ASCII only, cut to their limits; `FuzzLineEncode`, `FuzzRFC5424`.
- **Bounds**: line 16 KiB and every field; ring 5,000 lines / 2 MiB; repeat table 512 keys and 1 MiB kept; once table
  256 keys; stream and file queues 1,024 lines; tail buffer 64 KiB; remote log queue 1,024 lines / 1 MiB; audit queue
  1,000 records / 1 MiB plus one; IPC arguments checked by type and length (`FuzzTailArgs`).
- **Never block the caller**: every sink has its own goroutine with a bounded channel; a stuck stream write stops only
  the stream; a remote write is bounded by 15 s and closes its connection (T-C03-11, -74, `TestLogQueueBounds`).
- **Remote targets**: outward only, nothing listens; TLS 1.2+ with ECDHE AEAD suites, certificate verified for the
  host name or the IP SAN against the system's trust store, `Time` from the clock; a refused certificate is never
  retried in plain; plain transports only to a confirmed target (Q2); UDP never carries audit records.
- **Files**: only through checked folder descriptors of statefile (single names, `O_NOFOLLOW|O_NONBLOCK`, owner and
  link checks); one writer per log folder by its lock; nothing outside the folders P-10 gives (KF-0290); the purge
  removes only this library's own names (`<comp>.jsonl`, `.1`…`.10`, the tail's two generations, `tail.pending`).
- **IPC**: callers per verb from the table; `by` checked before anything else and never echoed; `log.purge` only for
  `storage`; the client checks the server's user before it sends (C-03a's `ipc.Dial`).
- **Environment**: none read by this part; `$JOURNAL_STREAM` is read by P-10's wiring and parsed strictly here.
- **Read back at the next start, and other processes' answers** (resume): `level.json` (an end within 24 h),
  `flush.json` (stamps of this boot not after now) and `tail.pending` (lines of the library only) are checked beyond
  their JSON form; the merge client bounds the pages of another process; the API's `limit` is clamped; level names
  are ASCII. Fuzz targets `FuzzRunFiles`, `FuzzPendingLines`, `FuzzMergePages`, `FuzzIDMapSince`, `FuzzLevelInput`;
  the remote messages against a strict reader (`FuzzRFC5424`, `FuzzOctetFrame`, `FuzzAuditFields`).
- `unsafe` once, for the `SIOCOUTQ` ioctl's out parameter (`#nosec G103` with the reason).

## 9. Figures (2026-11-12, not rerun by the resume; PC, amd64, `GOMAXPROCS=2`, under a load of about 10 on 4 threads: upper bounds, not the Pi 4's)

| Benchmark (T-C03-63) | ns/op | B/op | allocs/op |
| :--- | ---: | ---: | ---: |
| a debug line with the component at info (encoded, scrubbed by the fake, into the ring) | 112,640 (38,514 in a profiled run of 3,000) | 2,634 | 34 |
| a disabled trace line | 64 | 0 | 0 |
| an info line from 8 goroutines | 22,096 | 1,796 | 19 |
| an error line with its call-site stack | 55,233 | 4,910 | 42 |
| a tail flush of 32 KiB to PERSIST (append, `fsync`, `flush.json` on RUN) | 53,511,159 | | |

The PC was shared with four other builds while these ran (the profile of 3,000 debug lines sampled 130 ms of CPU in
164 ms), so the line costs are far above the brief's estimate of 1-3 µs and say little about the Pi 4; T-C03-61 and
P-15 record the device's figures. The disabled trace line is one atomic load and a comparison. Simulated day
(T-C03-41): 135 writes and 70,333 bytes to PERSIST for one component (96 timer flushes, 36 clean-stop flushes in six
bursts, one crash flush, the rest generation changes and the `flush.json` rewrites on RUN, which are tmpfs and not
counted). Memory: the ring is at most 2 MiB of lines per process; the repeat table at most 512 keys and 1 MiB of kept
lines; each sink queue at most 1,024 lines; the remote queues at most 1 MiB each (log) and 1 MiB plus one record
(audit). Binary size: no binary links these packages yet (`cmd/nmbd` is F-00's skeleton), so the delta of `dist/` is 0.

## 10. The package gate (`NMB_GATE_JOBS=1 tools/gate.sh`, PC)

**One full run** (the only valid one of this branch; the runs of 2026-11-12 overlapped a kill by pattern): 2026-11-13
03:56:31 to 04:44:40 UTC, commit `f3a2985`, tree clean; PC x86_64, 4 threads, 1,841 MiB RAM, go1.27.4, jobs 1, fuzz
time 30 s, private list not used; `nice -n 10`, `GOMAXPROCS=2`, a load of about 10 from other agents' builds. Its
folder `build/gate/20261113T035632Z-gate-315167/` is not committed (a copy of `summary.tsv` in the scratchpad).
**Exit 1: 7 failed entries of 87** (78 steps: 74 passed, 4 failed; 9 script lines: 6 passed, 3 failed because a step
of theirs failed).

| Step | Where | Result |
| :--- | :--- | :--- |
| prepare (toolchain, modules, tools, gosecvet, record) | PC, network (proxy and checksum DB) | 5 passed |
| deps (tidy, depcheck) | PC, `GOPROXY=off` | 2 passed |
| build linux-amd64, arm64, armv7, mips, mipsle; sizes | PC, cross build, `CGO_ENABLED=0` | 6 passed |
| analyse: gofmt, vet (amd64, arm64, arm, mips), staticcheck (amd64, arm), gosec, govulncheck (source and the 5 binaries), gocyclo, cleancode, shellcheck, scriptrules, nosec, gosecvet-module | PC amd64; govulncheck with network (vuln.go.dev) | 11 passed |
| test A (`-race`, UTC), B (shuffled, Pacific/Chatham) | PC amd64, offline | passed (all 25 packages) |
| test C (UTC), E (UTC), F (shuffled, Chatham) | QEMU user mode arm64 (C), arm v7 (E, F) on the PC, offline | passed (all 25 packages each) |
| test D (shuffled, Chatham) | QEMU user mode arm64 on the PC, offline | **failed** in `internal/ipc` (C-03a), see below; run D stops at the first failing package, so 4 of its 25 packages ran and **21 never ran in D**, this part's four among them |
| test G | PC, compile only (mips, mipsle) | passed |
| fuzz: 28 targets, 30 s each | PC amd64, offline | 27 passed; **`internal/obs/log.FuzzLineEncode` failed** after 0.3 s (this part's test oracle, below) |
| register check, test | PC, Python repository at the register's source commit | 2 passed |
| scan tree, dist (privscan) | PC | 2 passed |
| self-test: 15 cases on copies of the repository | PC | 13 passed; **`clean` and `offlinevar` failed** (below) |

Binary sizes (stripped, `-trimpath`): linux-amd64 1,630,368, arm64 1,573,024, armv7 1,638,560, mips and mipsle 1,835,199
bytes. No binary links this part's packages yet (`cmd/nmbd` is F-00's skeleton), so they add 0 bytes.

The failures:

1. **test D, C-03a's `TestAnswerLimitPerVerb`** (`internal/ipc`, at `ec18be2` on this branch): it hung for its 60 s
   (`timeout_test.go:51: the server did not answer timeout`, then `Dial: ipc unavailable: no connection within the
   connect limit`), under QEMU arm64, `TZ=Pacific/Chatham`, `-test.shuffle 1794543029697913648`. Not this part's code
   (its folders are not changed here). Run once again afterwards under QEMU arm64 with the same seed: passed at
   `ec18be2` (6 s) and at C-03a's `b19ac39` (8 s, scratch copy). It depends on timing under load; for C-03a's
   verification round 2.
2. **`FuzzLineEncode`**: the test's oracle was wrong, the encoder right (section 11.3 point 8; fixed in `187349f`).
3. **self-test `clean`**: its `tools/test.sh B` on a copy of the tree failed in `internal/obs/log` (the copy carried
   the failing input of 2, then untracked) and in `internal/obs/remote`: `TestAuditResendAfterCut` hung (section 11.3
   point 9; fixed in `e5a8dff`).
4. **self-test `offlinevar`**: the failing input of 2 in its copy.

**Never ran in this gate**: run D for 21 packages (above); the tests of mips and mipsle (compiled only); the gate's own
"not done" list (clock shifting, ICMP in the namespace, the history scan, which runs before a push); the namespace and
QEMU guest tiers (F-06b, F-06c are not on this branch, section 6.1).

**After the gate** (not a full gate run: the task allows one, and the two fixes change only test code, a vector and a
comment), at `e5a8dff`:

| What | Where | Result |
| :--- | :--- | :--- |
| `tools/gate-selftest.sh clean offlinevar` (`clean`: test.sh B of the whole module on a copy, analyse gofmt cleancode scriptrules gosec, scan tree, deps, build linux-arm64, register check) | PC, copies of the repository | both passed (152 s, 96 s) |
| `tools/fuzz.sh nmb/internal/obs/log` (its 7 targets, 30 s each) | PC amd64, offline | all passed, `FuzzLineEncode` with the kept input |
| run D's part for this part: the four packages' arm64 test binaries under `qemu-aarch64-static`, `-test.shuffle=on`, `TZ=Pacific/Chatham`, fresh `HOME` and `TMPDIR` as `cross_run` does | QEMU user mode arm64 on the PC | all 4 passed (seeds 1794546126784883719, …215262477405, …224982323417, …232704129098) |
| `TestAuditResendAfterCut` 30 times; the two plants of section 2 | PC amd64 | 30 of 30 passed; both plants failed it |
| gofmt, vet (amd64, arm), staticcheck, gosec `-test`, gocyclo, cleancode on the four packages | PC amd64 | no finding |

## 11. Resume of 2026-11-13: what was checked, found and changed

The first implementer was stopped on 2026-11-12 at about 17:00 after `991c17a` (tree clean); its gate runs of that day
overlapped a kill by pattern on the PC and do not count. The resume checked the state against the task:

### 11.1 Checked

- **Test ids**: every id of this part (T-C03-01 … -19, -40 … -42, -52, -53, -62 … -64, -67 … -69, -74, -86 … -89,
  -92, -93, and -94 of the brief) has a test in section 2 and a planted fault that failed it (the 65 plants of
  2026-11-12, recorded with their failure lines; not planted again). The resume's own checks got 14 plants of their
  own (section 2).
- **Analysers on the four packages** (amd64 unless named; `nice -n 19`, `GOMAXPROCS=1`, `GOFLAGS=-p=1`): gofmt (84
  files), `go vet` for amd64, arm64, arm v7 and mips, staticcheck 0.8.2 `-checks all` for amd64 and arm v7,
  gosec through `tools/gosecvet -test`, gocyclo 0.6.0 `-over 15`, `tools/cleancode`: all exit 0, no finding.
- **Race detector, once**: `go test -race -count=1` of the four packages, exit 0, no data race (log 87.5 s,
  logclient 9.5 s, remote 6.4 s, loglint 6.0 s).
- **A flaky test**: `TestRingLost` failed in 8 of 40 runs at `991c17a` under the PC's load (section 2, T-C03-14);
  fixed in the test. The gate (section 10) found two more test faults of this part: `FuzzLineEncode`'s oracle and a
  hang of `TestAuditResendAfterCut` (section 11.3, points 8 and 9).
- **The new and changed fuzz targets, 20 s each before the gate** (`-parallel 1`, PC amd64): `FuzzPendingLines`
  39,955 execs, `FuzzRunFiles` 9,652, `FuzzLevelInput` 45,970, `FuzzMergePages` 25,158, `FuzzIDMapSince` 29,389,
  `FuzzRFC5424` 12,201, `FuzzOctetFrame` 29,244, `FuzzAuditFields` 11,847: no failing input. The gate fuzzes all 15
  for 30 s each (section 10).
- **hermeticcheck** (`tools/hermeticcheck .`, F-06a's tool, not run by a gate script yet): no finding in the four
  packages (its 10 findings are in packages of other parts, e.g. `cmd/nmbd`, `internal/buildinfo`).
- **privscan** over the 16 files the resume changed: 0 hits.

### 11.2 Decoders of untrusted input and their fuzz targets

| Input | From | Fuzz target |
| :--- | :--- | :--- |
| `log.tail`, `log.follow` args | another process (IPC) | `FuzzTailArgs` |
| `log.level` args | another process (IPC, `web`) | `FuzzLevelInput` (new) |
| `log.purge` args | `storage` (IPC) | none of its own: one string compared with three scopes, after the IPC server's strict decode (C-03a's `FuzzIPCFrame`, `FuzzAnswerDecode`) |
| `[logging] level`, `remote_level` | settings (C-01) | `FuzzLevelInput` (new) |
| `remote_target` | settings | `FuzzParseTarget` |
| `$JOURNAL_STREAM` | the environment (P-10's wiring) | `FuzzJournalStream` |
| `RUN/<comp>/level.json`, `flush.json` | read back at the next start | `FuzzRunFiles` (new) |
| `RUN/<comp>/tail.pending` (log lines read back) | read back at the next start | `FuzzPendingLines` (new) |
| a line for a datagram | the core's own lines | `FuzzShortenLine` |
| audit records | P-05 | `FuzzAuditFields` (now with the strict reader of the message) |
| `log.tail` pages of another process | IPC answers | `FuzzMergePages` (new), `FuzzToCompat` |
| `since_id`, `limit` of the API's caller | S-08 | `FuzzIDMapSince` (new) |
| remote framing | the sink only sends; what the receiver sends is read to `io.Discard` (to see a closed connection) and never decoded | `FuzzRFC5424`, `FuzzOctetFrame` (new): the encoder's output against a strict reader written from RFC 5424 6 and RFC 6587 3.4.1 |
| Go source for loglint | the repository | `FuzzLoglintSource` |
| loglint's `-names` | `spec/redact/names.json` of the repository | none: one `json.Unmarshal` into a list of strings |
| field values of a line | callers | `FuzzLineEncode` |

### 11.3 Found and fixed (each with a test that failed on the code before; section 2)

1. `tail.pending` was taken into the persistent tail byte for byte at the next start: a damaged or planted line, one
   with a raw escape sequence or a part line went to PERSIST. Now `pendingLines` (`1ef8d0f`).
2. `level.json`: an `until_mono` far ahead overflowed the duration and was cut to 24 h, so a planted file raised the
   level for a day. Now refused (`1ef8d0f`).
3. `flush.json`: a `last_flush_mono` in the future held back every crash flush of the boot. Now no record
   (`1ef8d0f`).
4. Level names were folded with Unicode case (`warnıng` read as `WARNING`), unlike C's `toupper`. Now ASCII
   (`1ef8d0f`, vector `log.level.non-ascii-invalid`).
5. `Client.Next` read without end when a source always answered `more` (with a cursor that did not move, a page
   without records, or a cursor that kept moving), and the lost count could overflow to a negative value. Now bounded
   (`5f53ea0`; the test made strict in `e10d2b3` and `37d320e`).
6. `IDMap.Since` panicked on a negative `limit`. Now clamped (`5f53ea0`).
7. RFC 5424: a time not in the library's form went into TIMESTAMP as printable text, and the BOM preceded a MSG that
   was not UTF-8. Now the NILVALUE and MSG-ANY (`4322950`); neither happens with the library's own lines.
8. Found by the gate: `FuzzLineEncode`'s oracle (`strings.ToValidUTF8`) replaced a run of invalid bytes with one
   U+FFFD, the encoder one per byte (as `encoding/json`). The encoder is right; the oracle is now `string([]rune(msg))`
   (the Go specification's rule), and vector `log.line.invalid-utf8-bytes` states the rule for the C code base
   (`187349f`).
9. Found by the gate's self-test: `TestAuditResendAfterCut` hung (`waiting for the last record read`). The receiver
   kept the records of all connections in one list filled by one reader per connection, so the cut connection's
   records could land after record 500 of the next. The receiver now keeps each connection's records and end. The
   test was also weaker than it said: with a writer-side cut nothing written before the cut is lost, so a sink that
   resent nothing passed; now nothing is acknowledged while the first connection lives and the next must begin at
   record 1. Its loop moves the fake clock so fast that, under load, a dial's connect limit (on that clock) ended
   before the loopback connect returned: 27 dials were cancelled in one run and the receiver kept 13 empty
   connections; these are skipped (`e5a8dff`). The sink is unchanged; on a real clock the connect limit is 5 s (`ConnectTimeout`).

### 11.4 Not done by the resume

- The benchmarks (section 9) and the QEMU user mode vector runs of T-C03-62 before the gate were not repeated; the
  gate's runs C, E and F ran the whole packages under QEMU user mode, run D's part separately (section 10).
- No second full gate after the two test fixes of section 11.3 points 8 and 9 (the task allows one run); the parts
  they touch were run again with the gate's scripts (section 10).
- The resume did not rebase on C-03a's fix round (`b19ac39`): the branch stays on `ec18be2` as the task says. A
  scratch copy of this branch's tree with C-03a's three packages of `b19ac39` needs one change (`ipc.Verb.Stream` →
  `HandleStream`, `verbs.go:43`, section 7 request 12); with it `go vet` is clean and `go test -count=1` of the four
  packages passes (log 33.4 s, logclient 1.1 s, remote 1.6 s, loglint 2.4 s).
