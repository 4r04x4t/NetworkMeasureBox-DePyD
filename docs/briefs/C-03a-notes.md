# C-03a implementer's notes: foundation libraries (statefile, ipc, status)

Part C-03a of the accepted brief C-03 (`git show cde5573:docs/briefs/C-03.md`, section 11 Split, accepted by the
orchestrator as O4 on 2026-11-12): `internal/statefile`, `internal/ipc`, `internal/status`. Branch `pkg/C-03a` from
`pkg/F-06a` at `14f0ab4`. Contracts: F-04 on `pkg/F-04` at `11f8cd9` (K-c8 F-04c 3.9.1-3.9.2, K-c9 3.9.3-3.9.4, K-c10
3.10-3.12, K-d10 F-04d 4.9.2; F-04d 4.9.5, 4.16 for the clock; F-04e 4.8 for the error body; F-04f 4.2.2-4.2.3 for
the key `ipc.error.<code>`). The brief was written against `90871b7`; the changes of contract rounds 2 and 3 (`1425c30`,
`11f8cd9`) touch none of these libraries (checked with `git diff 90871b7 11f8cd9` of F-04c, F-04d, F-04.md: only key
families of F-04f 4.2.3, and `<namespace>.error.<code>` stays).

Written 2026-11-12 on the development PC (Windows with WSL2 Ubuntu 24.04, 4 threads, about 1.8 GB RAM, Go toolchain
go1.27.4 fixed by `go.mod`); the box (Raspberry Pi 4, Debian 13) was not touched. Standard library only: no new
dependency, `go.mod` and `go.sum` unchanged (decision 5: `golang.org/x/sys` was not needed, see 4 point 3).

## 1. What was built

| Package | Files | Content |
| :--- | :--- | :--- |
| `internal/statefile` | `doc.go`, `errors.go`, `name.go`, `sys.go`, `dir.go`, `write.go`, `read.go`, `append.go`, `sweep.go`, `reader.go`, `folder.go`, `row.go`, `lock.go` | checked folder descriptor (`OpenRoot`, `OpenRootWith`, `Sub`, `DirRule`), the system-call seam `Ops`/`SystemOps` (review round 1), `WriteAtomic`, `Read`/`ReadJSON` (strict), `OpenAppend`/`Appender`, `Sweep`, `Remove`, `TryLock`, `OpenLock`/`LockFile` (Python's measurement lock, review round 1), the absent-line `Reader` with `Notice`, the folder thread (`Lstat`, `ListenUnix`, `DialUnix`), the register `Row` with `Check` and `FileRule`; `Reason` codes and `*Error` |
| `internal/statefile/strictjson` | `strictjson.go`, `decode.go` | `Check`: one strict JSON value (UTF-8, no duplicate member names, no lone surrogate escapes, depth ≤ 32, integers within ±(2^53 − 1)), its errors without any input byte; `Decode` (review round 1): `Check`, then a decode by exact member names (unknown members refused or ignored, null only where Go has an absent form); used by all three libraries for every input from other processes and files |
| `internal/statefile/pyjson` | `pyjson.go` | `Encode`, `EncodeIndent`, `Object`/`Member`, `Float`: Python's `json.dumps` byte form for the bridge files (O-F04-347) |
| `internal/ipc` | `limits.go`, `errors.go`, `frame.go`, `decode.go`, `spec.go`, `peer.go`, `server.go`, `conn.go`, `dispatch.go`, `stream.go`, `listen.go`, `client.go`, `watch.go`, `text.go` | frame codec and strict decoder, `Spec`/`Callers`/`ValidateSpecs`, `Server` (per-peer read limit, caps, idle rule, per-verb answer limit, streams, slow-reader drop, accept retry), `Listen`, `Client` (`Dial` with the peer check, `Call`, `Stream`/`Events`), the one error body (`Error`, `NewError`, `CheckErrorBody`), `TextArg`/`Text.Bytes`, `Credentials` |
| `internal/status` | `record.go`, `encode.go`, `publisher.go`, `subscribe.go`, `verbs.go`, `reader.go` | `Record` (F-04c 3.10.4 order plus `details_cut`), `Publisher` (`Publish`, `Touch`, `Record`, `Subscribe`), `GetVerb`/`WatchVerb`, the reader's rule `Judge`, `Get`, `Decode`, `Instance` |
| `spec/vectors/files/` | `pyjson-separators.json`, `pyjson-indent.json`, `pyjson-float.json`, `pyjson-ascii.json` | the `files/pyjson-*` vectors of T-C03-85 (20 vectors), in F-07's proposed vector file form |
| `spec/vectors/ipc/` | `config-import-escape.json`, `fixtures.json`, `fixtures/quotes-1mib.txt` | the vector `ipc/config-import-escape` of 3.11.3 (4 vectors) and its generated fixture with its SHA-256 |

Size after review round 1: product code 1,615 lines (`statefile`), 565 (`strictjson`, the exact decoder included),
231 (`pyjson`), 1,698 (`ipc`), 726 (`status`), about half of it comments (round 0: 1,453, 197, 226, 1,627, 681); the
brief estimated 550, 800 and 300. Every function within 50 lines, every file within 500 lines, nesting at most 3,
gocyclo at most 15 (no `nmb:allow-long` exception). 80 `Test`/`Fuzz` functions (round 0: 58), 9 fuzz targets, 3
benchmarks.

### 1.1 The API the later packages use (as built)

- `statefile.OpenRoot(label, path, DirRule)` opens a root of the path table (absolute, clean path; no fallback);
  `statefile.OpenRootWith(ops, label, path, DirRule)` the same with other system calls (`statefile.Ops`, the seam of
  K-d10 that F-06's `FailFS` and `Recorder` wrap; `statefile.SystemOps()` are the real ones); `(*Dir).Sub(name,
  DirRule)` a folder below it, with the parent's `Ops`. `DirRule{UID, GID (AnyGroup), Mode (exact, 0: not writable by group
  or others), Persistent}`. `FileRule{UID, GID, Mode, MaxBytes, AbsentNormal}`, built from a register row by
  `Row.FileRule(uid, gid)`.
- `(*Dir).WriteAtomic(name, data, FileRule)` (since review round 2 it sets the rule's owner too, `fchown(uid, gid)`, and
  checks it: a written file always passes the strict read of its rule), `Read`, `ReadJSON(name, rule, &v)` (v changed
  only on success; `MaxBytes` from 1 to `MaxFileBytes`, 16 GiB),
  `OpenAppend` → `(*Appender).WriteLines(p)` (whole lines, one write, never past `MaxBytes`), `Sweep()`,
  `Remove(name)`, `TryLock()`, `Lstat(name)`, `ListenUnix`, `DialUnix`; `OpenLock(name, owner)` → `(*LockFile).TryLock`,
  `Unlock`, `Close` (an existing lock file opened read-only, never created, never read).
- `strictjson.Decode(data, &v, strictjson.RefuseUnknown | strictjson.IgnoreUnknown)`: the one way bytes of another
  process or a file become Go values.
- `statefile.NewReader(func(Notice))` → `(*Reader).ReadJSON(dir, name, rule, &v)`: the "absent" lines (events
  `state_file_absent`, `state_file_present`, level `info`/`warn`) for the component's logger (C-03b adapts them).
- `ipc.NewServer(Config{Clock, Self, Verbs, Peers, Notice})`, `(*Server).Serve(ipc.Listen(dir, ipc.SocketName,
  gid))`; a `Verb` is a `Spec` plus `Handle` or `HandleStream` (renamed in review round 1: `Stream` hid
  `Spec.Stream`); `Request.Decode(&args)` reads by exact member names and refuses unknown members;
  `Request.Peer` has the uid and the components it hosts.
- `ipc.Dial(ctx, clock, Target{Dir, Name, Owner, UID}, specs)` → `Call(ctx, verb, args, &result)`, `Stream(...)` →
  `Next(ctx, &event)`. Every error is `*ipc.Error` with `Code`, `Key`, `Detail`, `Params` (`reason`). Since review
  round 2 `Owner` (the socket's owner, lstat through the handle) and `UID` (the server's user, `SO_PEERCRED`) are two
  fields: `ipc.ComponentTarget(dir, uid)` for a component's own socket, `Target{Owner: 0, UID: <bridge writer>}` for
  the init system's `RUN/db-bridge/ctl.sock`; a server given a socket by socket activation calls `ipc.Activated(ln)`
  before `Serve` (11, B5).
- `status.NewPublisher(Options{Clock, Component, MaxAge, Version, LastRestart, Level})`, `Publish(Update{State,
  Errors, Details})`, `Touch()` (since review round 2 it also sends the confirmed record to the subscribers),
  `GetVerb(spec)`, `WatchVerb(spec)`; readers `status.Get(ctx, clock, client, component)` (round 2: the asked
  component, compared with the record's) → `View{Known, Reason, Record}`. While the clock does not know the boot, `Record` is `ErrBootUnknown` and
  `status.get` answers `unavailable` with reason `boot_unknown` (review round 1).

## 2. Test ids and the tests that prove them

Each test was made to fail once by a planted fault (one fault at a time, the file restored after each run, the
runner in the scratchpad; the line it failed on is in the last column). "PC" = `go test` on amd64; every test also
passed under the race detector and under QEMU user mode (arm64 in UTC, arm v7 in `Pacific/Chatham`, shuffled) before
the gate.

| Test id | Test (package) | Planted fault → how it failed |
| :--- | :--- | :--- |
| T-FILE-1 (atomic write, kill between steps) | `TestKilledWriterThenSweep` (statefile; `host.ReExec` with `KillAt` after create, write, fsync, rename, folder fsync) | write in place with `O_TRUNC` instead of a temporary name → "after a kill at create the file holds """ |
| T-FILE-1 (failed step keeps the old file) | `TestFailedStepKeepsOldFile` | temporary file not removed on failure → "the folder holds [.box.json.….tmp box.json]" |
| T-FILE-1 (unique temporary name) | `TestTempNamesUnique` | random part constant → "made twice" |
| T-FILE-1 (planted links; `..` refused) | `TestPrimitiveRefusesPlantedEntries` (with T-C03-76) | see T-C03-76 |
| T-FILE-1 (the measurement lock of F-04c 3.9.1 exception (2): refused as a link, a FIFO, a file of another owner or with two links, never created; review round 1) | `TestMeasurementLock` (`OpenLock`, also: opened read-only, never read, exclusive) | 10.1 B6 |
| T-FILE-2 (strict read: oversized, owner, not regular, broken JSON) | `TestStrictReadRefuses`, `TestPrimitiveRefusesPlantedEntries` | strict JSON check removed → "want reason bad_json"; both size checks (fstat and the read limit) removed → "want reason oversized" (either one alone is enough: removing only one was not caught, by design) |
| T-FILE-6 = T-C03-44 (no fallback) | `TestNoFallbackForAMissingOrUnwritableRoot` (with `host.Guard`), `TestUnsafeRootsRefused` | a fallback write into `os.TempDir()` after a refused create → `host.Guard: the test left …/box.json` |
| T-C03-45 (kill never leaves a partial file; unique names; oversized, owner, not regular, broken JSON → absent plus the line) | `TestKilledWriterThenSweep`, `TestStrictReadRefuses`, `TestAbsentLinesPerChange`; the libraries run as the unprivileged test user (the gate refuses root). Its half "kernel lines only via the fake root action" is C-03c's (the system log view), not this part's | as above |
| T-C03-76 (O-F04-340) | `TestPrimitiveRefusesPlantedEntries`: link at the name, at the temporary name and as the folder; hard link; other owner; FIFO (bounded by `tier.RealDeadline`); `/`, `..`, `.`, a leading dot, NUL, 129 bytes, non-ASCII; for append (review round 1) `TestAppendRefusesWhatTheOpenLetsThrough`: hard link, other owner, over `max_bytes`, a FIFO with a reader; folders writable by others or of another group (`TestUnsafeRootsRefused`) | `O_NOFOLLOW` removed → "want reason not_regular"; link-count check removed → same; owner check removed → "want reason wrong_owner"; round 1: 10.1 S2, S4 |
| T-C03-77 (O-F04-343) | `TestKilledWriterThenSweep` (kill after each step, then the next start's sweep; another component's folder untouched), `TestSweepBoundedAndExact` (64 per start, exact pattern, a link removed itself, a folder left), `TestSweepReportsFailure`, `TestFailedStepKeepsOldFile` (the fault-injection half, local `failOps`) | sweep disabled → "want 1 removed"; bound doubled → "{Removed:71 …} want 64 removed and more" |
| T-C03-78 (O-F04-344) | `TestExactModeAndGroup`: 0640 under umask 077; a 0664 bridge-form file with the rule's group in a setgid 2775 folder made by the test; through the seam (review round 1) `rule-group` (`fchown(-1, gid)` before the rename), `lying-fchown` and `mode-not-set` (the `fstat` check refuses, old file kept); `setgid-inheritance` with a second group of the test user, else `tier.NotRun`; the same for append (`TestAppendModeAndGroup`) and the socket (`TestSocketModeAndGroup`) | `fchmod` and its check removed → "own-folder file mode 0600 under umask 077, want 0640"; round 1: 10.1 B4, G3 |
| T-C03-79 (O-F04-345) | `TestAbsentLinesPerChange`: 1,000 reads of a missing `absent_normal` file → one `info` line; without the mark one `warn`; disappear and come back → two lines; a change of reason → one line | change detection removed → "notices [… 1,000 lines …]" |
| T-C03-84 (O-F04-348), the library's half | `TestRegisterRowsCarryOwnerKind`: `RUN/db-ctl/`, `RUN/db-bridge/` (`init`), `STATE/web/tls/`, `PERSIST/audit/`, `STATE/secrets/`, `STATE/update/` (`root`) pass; rows without `owner_kind`, without `owner_component`, without a group, with a mode writable by others, without `max_bytes` are refused | `owner_kind` check removed → "a row with no owner_kind was accepted" |
| T-C03-85 (part of T-FILE-10; O-F04-347) | `TestPyJSONVectors` (20 vectors of `spec/vectors/files/pyjson-*.json`), `TestPyJSONRefuses`, `FuzzPyJSON` | exponent switch at 17 → `float-exponent-boundaries`; upper-case `\uXXXX` → `ascii-controls` |
| T-IPC-1 (frame limits, unknown verb, bad JSON, slow reader, timeouts, `answer_timeout_s`, own-action callers, fuzz) | `TestBadFramesAnsweredAndConnectionKept`, `TestReadLimitPerPeerBeforeParsing`, `TestSlowStreamReaderDropped`, `TestAnswerLimitPerVerb`, `TestCallerAllowList`, `FuzzIPCFrame`, `FuzzAnswerDecode` | error key `api.error.` → "key api.error.invalid"; the 5 s write bound ×1000 → "the handler did not end"; see the rows below |
| T-IPC-2 (`SO_PEERCRED`, uid outside the list refused), unit tier | `TestCallerAllowList` (the real `SO_PEERCRED` uid; the components it hosts from the test's Resolver, which answers that uid only and was asked for no other), `TestPeerResolvedFromCredentials` (the credential seam's uids 4242 and 4243; review round 1) | caller check made "any" → "want error refused"; round 1: 10.1 B2 |
| T-IPC-3 (status unknown on no answer or too old; O-F04-362's other boot) | `TestNoAnswerIsUnknown`, `TestFreshness`, over IPC `TestGetJudgesFreshness` (review round 1) | answer limit ×1000 on both sides → "test hung" (the client's limit alone was not caught: the server's own limit answers `timeout`, which the client turns into unavailable) |
| T-C03-80 (O-F04-352, O-F04-365) | `TestReadLimitPerPeerBeforeParsing` (64 KiB + 1 cut before parsing with id 0, exactly 64 KiB parsed, the root peer's 1,536 KiB to `config.import`, a frame over `status.get`'s own limit refused after parsing), `TestConnectionCaps` (9th per uid, 33rd per socket through the credential seam), `TestStreamCapPerUID` (5th stream busy, the place freed), `TestIdleRule` (open at 29.999 s, closed at 30 s, `speed.hold` and a stream kept), `TestHungHandlerHoldsItsPlace`, `TestContractFigures`, `FuzzIPCFrame` at both limits (the figures written out since review round 1) | read limit always 1,536 KiB → "want error invalid"; per-uid cap → "want error busy"; stream cap +1 → "want error busy"; idle rule off → "0 timers scheduled, want 1"; held exemption removed → "1 timers scheduled, want 0" |
| T-C03-81 (O-F04-353, -354, -293) | `TestPayloadInsideTheFrame`, `TestTextArgVectors` (vector `ipc/config-import-escape`), `TestConfigImportCarriesTheEscapedText`, `TestCheckErrorBodyRefuses`, `TestHandlerErrorTextHidden`, `TestRecordCutAndServed` (status), and `checkError` on every error answer of the IPC tests | answer limit ×10 → a 64 KiB result sent; `TextArg` without the size rule → "text of 2097154 bytes, want text_b64"; status cut off → "cut record (82261 bytes)" |
| T-C03-82 (with T-IPC-3; O-F04-355, O-F04-362) | `TestFreshness` (Touch keeps it fresh, a hung loop stale, another boot, a restart within the boot: new instance, seq 1, fresh; reader without its boot; a record ahead), `TestJudgeBoundary`, `TestGetJudgesFreshness`, `TestUnknownBootIsUnknown` (no record without the stamp), `TestDecodeMembers`, `TestPublisherRefuses` | age rule ×100 → "a hung loop after max_age_ms: {Known:true …}"; boot comparison removed → "a record of the boot before was not unknown" |
| T-C03-83 (O-F04-425), unit tier | `TestClientChecksTheServersUser`: (a) an impostor of another owner refused by the check through the handle, before any connection (its listen queue read empty; review round 1); (b) a socket swapped in after the check refused by `SO_PEERCRED`, the impostor receives no byte; the genuine server accepted | peer check removed → "(b) swapped socket: <nil>"; check through the handle removed: 10.1 S3 (the round-0 entry here, "the impostor saw 2 connections", did not reproduce and is withdrawn) |
| T-C03-95 (O-F04-653; not in section 11's list of C-03a, but the IPC library's) | `TestCallerAllowList` with the F-04c 3.10.2 table written out, and the own source by its exact member name (`{"source":"web","Source":"netd"}` from netd refused; review round 1), `TestRequestDecodeExact` | own-source check removed → "want error refused"; round 1: 10.1 B1 |
| (review round 1: exact member names, every decoder) | `TestDecodeExactNames`, `TestDecodeNull`, `TestDecodeAsEncodingJSON`, `TestDecodeEmbedded`, `TestDecodeRefusesTargets`, `FuzzDecodeExact` (strictjson); the case vectors of `TestBadFramesAnsweredAndConnectionKept`, `TestCheckErrorBodyRefuses`, `TestClientCallAndStream`, `TestStrictReadRefuses/case-variant`, `TestDecodeMembers` | 10.1 B1 |
| T-C03-96 (O-F04-654; as T-C03-95) | `TestAnswerLimitPerVerb` (`status.get` after 3 s unavailable, `debug.stacks` after 4 s answered, `speed.hold` after 3 s answered, `ValidateSpecs` refuses 3,601 s), `TestValidateSpecs` | the verb's limit ignored → "debug.stacks after 4 s: ipc unavailable" |
| (security review, below) | `TestAcceptFailureDoesNotEndTheServer` | the old `return err` → "no notice of the failed accept" |

Also run without a planted fault: `TestWriteAtomicReplaces`, `TestWriteRefusesBadRules`, `TestAppendWholeLinesOneWriteEach`,
`TestTryLockOneWriterPerFolder` (KF-0254's mechanism; C-03b proves the fault), `TestFolderThreadSockets`,
`TestListenReplacesStaleSocket`, `TestCheck`, `TestClientCallAndStream`, `TestClientSeesBusy`, `TestDecodeRefuses`,
`TestSlowSubscriberDropsCounted`, `TestOpsSeamFromOutside`. Fuzz targets (brief 6.2, every decoder of input from
another process or a file): `FuzzStateRead`, `FuzzTempName` (the sweep's matcher against the brief's regular
expression), `FuzzStrictJSON`, `FuzzDecodeExact` (round 1), `FuzzPyJSON`, `FuzzIPCFrame` (at 64 KiB and at 1,536 KiB,
next to each limit since round 1), `FuzzAnswerDecode`, `FuzzTextBytes` (round 1), `FuzzStatusDecode`; each ran
15-20 s on the PC before the gate without a finding. Writing `FuzzTextBytes`' invariant (the bytes re-encode to
exactly the member) showed that `text_b64` with line breaks was accepted, since Go's base64 decoder skips `\r` and
`\n`; its seed `eA==\n` fails without the fix (10.2 g3).

Review round 2 (11) added, by test id: T-C03-78 `TestWriteGivesTheRuleOwner`, `TestAppendGivesTheRuleOwner`;
T-C03-81 `TestRecordBoundAt63KiB`, `TestDetailsCutByTheValuesRule` (and `TestRecordCutAndServed` to the values rule);
T-IPC-1 `TestServerTimeoutIsUnavailable`, `TestClientRefusesWhatBreaksTheProtocol`, `TestEventIsAnObject`; T-C03-83
`TestBridgeSocketOwnedByTheInitSystem`, `TestActivatedListenerShowsItsServer`; T-C03-77 `TestSweepLeavesWritesInFlight`,
`TestTempNamePatternEdges`; T-FILE-2 `TestStrictReadBoundsEach`, `TestRuleLimits`; T-C03-82 `TestTouchReachesWatchers`,
`TestUnknownVersionLeftOut`, the other component in `TestGetJudgesFreshness`; the namespace halves as not-run tests (5).
101 `Test`/`Fuzz` functions, 9 fuzz targets, 3 benchmarks; product code 1,669 lines (`statefile`), 569 (`strictjson`),
231 (`pyjson`), 1,765 (`ipc`), 807 (`status`), every function, file, nesting and gocyclo figure within the limits.

Requirement and fault ids of this part: REQ-AR-0049 and KF-0290 by T-C03-44; category KF-0267 by T-C03-45, T-C03-76,
T-C03-83; KF-0214's mechanism (sockets only for the components that need them) by T-IPC-2 (N-12 proves KF-0214);
REQ-RM-1466 (contributing) by T-C03-85 and T-C03-78; REQ-RM-1259, REQ-WP-0173 (contributing, the one error object) by
T-IPC-1 and T-C03-81. The other ids of brief section 2 belong to C-03b, C-03c, C-03d.

## 3. Open items settled here, with their tests

| Item | Settlement as built | Test |
| :--- | :--- | :--- |
| O-F04-340 (S) | checked folder descriptor, `*at` calls on single names, `O_NOFOLLOW\|O_NONBLOCK\|O_NOCTTY` and fstat checks (for append too); `os.Root` not used for state files; the measurement lock through `OpenLock` (round 1) | T-C03-76, T-FILE-1 |
| O-F04-343 | sweep of the own folder by pattern through the descriptor, `unlinkat`, at most 64 per start | T-C03-77 |
| O-F04-344 | create 0600, then `fchown(uid, gid)` (round 2: the rule's owner too, F-04c 3.9.4; `gid` −1 for `AnyGroup`) and `fchmod(mode)` on the descriptor, owner, group and mode checked by fstat before the rename (one function for the write and the append; the socket by name on the folder thread) | T-C03-78 |
| O-F04-345 | one notice per change of state or reason; `absent_normal` missing → `info` | T-C03-79 |
| O-F04-347 | `pyjson` (separators, float repr, ensure_ascii) | T-C03-85 |
| O-F04-348 | `Row` with `OwnerKind` and `Group`, refused without them | T-C03-84 |
| O-F04-352 (S) | read limit per peer, 32/8/4 caps with `busy`, 30 s idle rule, `holds_connection` | T-C03-80 |
| O-F04-353 | 1 KiB envelope reserve, status ≤ 63 KiB with `details_cut`, cut by brief 3.1.9's values rule (round 2: texts over 2 KiB first, with the marker, then members from the last back); an answer over its frame is `internal` | T-C03-81 (`TestRecordBoundAt63KiB`, `TestDetailsCutByTheValuesRule`; `log.tail` paging is C-03b's) |
| O-F04-354 (C-03's half) | encoder without HTML escaping, size after encoding, `TextArg`; `Text.Bytes` for C-01/P-06 | T-C03-81 |
| O-F04-355 | `as_of` = last `Publish`/`Touch`, `max_age_ms` ≥ 5 s from the component, `seq` per instance | T-C03-82 |
| O-F04-362 | other-boot vector | T-C03-82 |
| O-F04-365 | frame reader and fuzz target at both limits; `ValidateSpecs` refuses `max_frame` over 1,536 KiB | T-C03-80, `FuzzIPCFrame` |
| O-F04-425 (S) | lstat through the handle (the socket's owner, `Target.Owner`), connect by the name through the handle, `SO_PEERCRED` before the first frame (the server's user, `Target.UID`); an activated socket listened on again by its server (`ipc.Activated`, round 2) | T-C03-83 |
| O-F04-293 | `CheckErrorBody` on every error answer | T-IPC-1, T-C03-81 |
| O-F04-047 (fixed item) | `MaxBytes` from the row in every read | T-C03-45 |
| O-F04-652 (fixed item, S) | the library P-06's `bridge-file-write` uses: setgid 2775 folder, planted links, and (round 2) Python's owner set by `fchown` on the descriptor and checked | T-C03-78 (`TestWriteGivesTheRuleOwner`), T-C03-76 |
| O-F04-653 (fixed item, S) | callers written out; `OwnSource` by the exact member `source`, the same one the handler's `Request.Decode` reads (round 1) | T-C03-95 |
| O-F04-654 (fixed item) | `AnswerTimeout` per verb, ≤ 3,600 s | T-C03-96 |

## 4. Where the code differs from the contract or the brief, and why

1. **`os.Root` (F-04c 3.9.1, F-04d 4.9.2) → checked descriptors** (brief 3.11.4, B20; orchestrator decision 2). The
   contract's `OpenDir` is not implemented here; `statefile.OpenRoot` and `(*Dir).Sub` are what N-01/P-10's `OpenDir`
   (and `Paths.Root`) should return (request 6.6).
2. **Created with 0600, then the exact mode** (F-04c 3.9.1 says "create … with the final mode"; brief 3.11.4 and
   O-F04-344 set it with `fchmod`). The window between create and `fchmod` is stricter than the final mode.
   **The owner** (review round 2): brief 3.11.4 says `fchown(-1, gid)`; F-04c 3.9.4 (the contract wins) says the
   bridge writer sets Python's owner with `fchown` on the open descriptor, so every write and every new append file
   gets `fchown(uid, gid)` with the rule's owner and is checked (for the writer's own file the call changes nothing
   and needs no privilege; systemd's `@system-service` holds `@chown`, checked with `systemd-analyze syscall-filter`).
3. **No path for sockets** (brief 3.11.3 connects "by the socket's path from Paths", checked against sun_path's 108
   bytes; F-04d 4.9.2 "fstat of the path through the handle"). Go's `syscall` has neither `fstatat` (only on arm64)
   nor `O_PATH` (not on amd64 and arm) on every target, and Linux has no `connectat`/`bindat`. The library runs the
   lstat, the bind and the connect on an OS thread of its own whose working folder is the checked descriptor
   (`unshare(CLONE_FS)`, `fchdir`), with the relative name; the thread ends with its goroutine (O-F04-425 names
   "fchdir plus a relative name"). So the name is resolved through the checked handle, no path is built and the
   108-byte limit does not apply (host.Layout's RUN root in the gate is over 100 bytes long, so a path connect would
   not even fit there). `golang.org/x/sys` was not needed. Proved on amd64, arm64 and arm v7 (QEMU user mode) and in a
   user namespace (`unshare -rn`). Consequence for sandboxing: request 6.7.
4. **The listening socket is bound under a temporary name** (`.ctl.sock.<pid>.<hex>.tmp`), given its mode and group,
   checked, then renamed over `ctl.sock`, so a client never sees it with another mode and a stale socket is
   replaced in one step. The socket's own address (getsockname/getpeername) therefore shows the temporary name; no
   reader uses it. Since review round 1 `Listener.Close` leaves the name (10.2 g4): a stale socket answers
   "connection refused", which a client takes as unavailable, as a missing one.
5. **Temporary-name stem** (brief 3.11.4): `.<name>.<pid>.<16 hex>.tmp` with `<name>` in lower case and cut to 64
   bytes, so that every temporary name matches the sweep pattern `^\.[a-z0-9_.-]{1,64}\.…` while register names may
   hold upper-case letters (`nmb.conf.<seq>.<…T…Z>.<reason>`) and be up to 128 bytes (`file_name`).
6. **The name grammar of a single component** is the named type `file_name` of F-04e 4.6.4 (1-128 of `A-Z a-z 0-9 . _
   -`, not starting with `.`); a register row's name pattern (`*`, `<…>`) is checked by speccheck, not here.
7. **"Absent" reasons**: the brief's five (`missing`, `oversized`, `not_regular`, `wrong_owner`, `bad_json`) plus
   `io` (a failed system call). A hard-linked file is `not_regular`.
8. **Frame length counts the newline** (F-04c 3.10.1 "≤ 64 KiB" does not say). A frame cut before parsing, a busy
   refusal at accept and any other answer before an id is known carry `"id":0`; the client accepts id 0 only for an
   error answer.
9. **A client treats a `timeout` answer as `unavailable`** (F-04c 3.10.1 "a client treats a timeout as unavailable"):
   the server answers `timeout` when its handler passes the verb's limit, and then closes the connection, so one
   request at a time stays true.
10. **The 5th stream of a uid is answered `busy`** (T-C03-80 says "refused"); the connection goes on. `busy` is the
    code the brief gives every other cap.
11. **`holds_connection`**: after a successful answer the connection is exempt from the idle rule until it closes (the
    library does not know `speed.release`; the hold itself is M-04's).
12. **`own_action.end` cannot use the own-source rule**: its args `{id, result}` carry no `source`. The table row is
    "components that do not hold the store"; the store (C-07) checks that the window's source is one of
    `Request.Peer.Components` (note 6.5).
13. **Status record**: `details_cut` added (brief 3.11.3, B23); while `Boot()` is unknown there is no record (review
    round 1, against round 0's placeholders `00000000` and 0): `status.get` and `status.watch` answer `unavailable`
    with reason `boot_unknown`, which `status.Get` shows as unknown with that reason, so B24 does not reach status
    records; unknown top-level members, null members and an empty `version` are refused by the reader (every
    component is built from one tree); `errors` is always a list (`[]`). The reader also says `ahead` when
    `as_of_mono` is later than its own clock in the same boot (`clock.Age` is unknown then).
14. **The IPC frame encoder** is `encoding/json` with `SetEscapeHTML(false)` and, since review round 1, U+2028 and
    U+2029 written as they are, which is the byte form of the log encoder of brief 3.1.1 as far as frames use it
    (C-03b writes that encoder; the frame encoder may then switch to it).
15. **Brief 3.11.4 lists `Fstatat` and `Fchown`/`Fchmod` on the folder descriptor**: files are checked after their
    open with `fstat` on their own descriptor, folders likewise; sockets through the folder thread (point 3).
16. **Exact member names** (review round 1, B1; F-04.md 1.3 point 1 and the strict reads of F-04c 3.9.1 and 3.10.1
    say "strict", not how names match): every decoder matches a member to a field only by its exact name, as the C
    code base of 6B.8 will. A member that differs only by case is unknown: refused where unknown members are refused,
    ignored where F-04c 3.9.1 ignores them. Stricter than encoding/json also in one more way: a JSON null where Go
    has no absent form (a number, a text, a bool, an object) is an error, never the zero value.
17. **F-04d 4.9.2's "thin, documented wrappers"** are `statefile.Ops`, given to a root by `OpenRootWith` (the contract
    names no type; request 6.3). The folder thread's name calls are in it; `socket(2)`, `listen(2)`, `unshare` and
    `fchdir` are not (they touch no name).
18. **`text_b64`** is refused with line breaks (F-04c 3.10.1 says standard base64; Go's decoder skips `\r\n`).
19. **The measurement lock** (F-04c 3.9.1 exception (2)) is `LockFile`; how long a caller tries `TryLock` again is
    its own (Python waits up to 600 s, `runner.py@ad3758c:880-905`; M-04 and P-06 decide, on their `Clock`).
20. **The status cut** (review round 2): brief 3.11.3 cuts `details` "by the `values` rule of 3.1.9". As built: only a
    record that would pass 63 KiB is cut; then every member whose value is a text of more than 2 KiB (encoded, between
    the quotes) is cut as a text field (at a character boundary, never inside an escape, marker `…[cut <n> bytes]`
    with the encoded bytes removed, the marker within the 2 KiB), and then members are dropped whole from the last
    back. A text nested inside an object or a list is not cut (3.1.9's `values` hold one level; such a member is
    dropped whole). Whether a long text is cut also in a record that fits is for the orchestrator to confirm (the
    security lens asked the same); as built it is not, so a record that fits is never changed.
21. **`status.watch` sends touched records** (review round 2): F-04c 3.10.2 says "on change"; a `Touch` changes
    `as_of`, and without it a watcher could not tell a healthy idle component from a hung one by the reader's rule.
    S-01 confirms (6.12).
22. **`status.Get` takes the asked component** and refuses another one's record as `invalid` (review round 2).
23. **F-04c 3.10.3's `Subscribe(filter) → channel`** is `(*Publisher).Subscribe(buf) *Subscription` with `C()` of
    encoded records: one publisher per component, so the publisher is the filter; C-07's event bus has its own.
24. **`statefile.Roots()` holds `BOOT`** for the boot partition (F-04c 3.9.3 has rows there, `nmb.conf` and
    `nmb_credentials.txt`; F-06a's accepted `host.Layout` names it `host.RootBoot`); the code is the integrator's for
    `spec/files/` (6.2).
25. **An activated socket** (review round 2): F-04c 3.9.3 and F-04d 4.9.2 make `RUN/db-bridge/ctl.sock` by the init
    system (root-owned, socket activation); the kernel's `SO_PEERCRED` names the process that called `listen(2)`,
    so `ipc.Activated` listens on it again in the serving process (checked first: a listening Unix stream socket).
    A connection queued before that carries the init system's credentials and is refused by its client.

## 5. Not done, and why

- **Namespace-tier halves** (two real users; F-06b's `netns.Users` is not on this branch): T-IPC-2 with a second uid,
  T-C03-83 with an impostor of another uid swapped in after the check, T-C03-76 and T-C03-45 with a file of another
  real owner, T-C03-78 with root writing for another real user. The unit-tier tests above prove the same checks with
  an expected uid that is not the test user's. Since review round 2 each half is a test that ends with
  `tier.NotRun` (tier `netns`, feature `users`, reason `tier-not-in-run`), so every run prints its `NMB-NOT-RUN`
  line: `TestPeerCheckWithTwoRealUsers`, `TestImpostorOfAnotherRealUser` (ipc), `TestOwnerOfAnotherRealUser`
  (statefile). They are not `tier.Need(t, tier.Netns)` tests yet because a netns test must be `tier.Need` and one
  `netns.Run` (main's `hermeticcheck`, rule `netnsshape`), and `netns` is F-06b's.
- **T-C03-78's setgid-inheritance half** needs a second group of the test user: it runs in plain `go test` on the PC
  (groups mapped); in the gate's user namespace no second group is mapped and the subtest ends with `tier.NotRun`
  (`NMB-NOT-RUN`, reason `no-subordinate-ids`; since review round 1, never a silent pass). The group itself is proved
  there through the seam (`rule-group`, `lying-fchown`, and the socket's `TestSocketModeAndGroup`).
- **F-06's `fakesys.FailFS`** is not in F-06a: T-C03-77 and the round-1 seam tests use the local `failOps`,
  `shortWrite` and `groupOps`, which implement the exported `statefile.Ops`, as `FailFS` will (request 6.3).
- **T-C03-84's generator half** and **T-SPEC-1 for `spec/ipc/`, `spec/status/record.schema.json`, `spec/files/rules.md`**:
  there is no `spec/meta/`, `speccheck` or `specgen` yet (F-07, F-04's spec step); the data rows are listed for the
  integrator (6.2).
- **T-C03-85 against F-05's capture**: the expected texts were made with CPython 3.12.3's own `json.dumps` on the PC
  (the generator script is not committed; the vectors say so); F-05's `pyreadfile` capture is still to come.
- **`log.tail` paging with `more`** (O-F04-353's second half) is C-03b's; the IPC side gives it `MaxPayload`.
- **C-03b, C-03c, C-03d** (log, crash, system log view, USB copy) are not part of this package.

## 6. Requests to the orchestrator

1. **Shared files**: none changed. `go.mod`, `go.sum`, `docs/DEPENDENCIES.md` need nothing (standard library only).
   `CHANGELOG.md` (Unreleased, Added): "Native build: the state-file library (checked folder descriptors, atomic
   replacement with the exact mode, strict reads, the start-up sweep), the local IPC between components (peer checks
   both ways, frame, connection and stream limits) and the status record of every component (C-03a)." No `Security`
   entry: the one hole the review found (an accept failure ended the socket) was in this package's own new code
   before it was merged, and so were the holes of review round 1 (10). `WORK_STATUS.md`: C-03a fix round 2 done,
   waiting for the verifier. For the integrator's record (contract minor 12): T-C03-95 and T-C03-96 are in no row of
   brief section 11; they are built here (2).
2. **`spec/` rows for the integrator** (B23, decision 3; this part does not write `spec/ipc/`, `spec/status/` or
   `spec/files/`): `spec/ipc/verbs.json` columns `max_frame` (64 KiB..1,536 KiB), `answer_timeout_s` (1..3,600),
   `holds_connection` (bool), `stream` (bool) and the callers written out per row as `components`, `any_component`,
   `not_self`, `own_source` (the meaning of `ipc.Callers`); `own_action.end` without `own_source` (4 point 12);
   `spec/ipc/frame.schema.json` with id 0 for answers before an id is known; `spec/ipc/` (and the C code base):
   member names match exactly, `text_b64` is standard base64 without line breaks, U+2028 and U+2029 are written as
   they are (round 1); `spec/status/record.schema.json` with `details_cut` (bool, optional), `errors` required as a
   list, no null member, `version` absent or non-empty, and no record while the boot is unknown (`status.get`
   answers `unavailable` with reason `boot_unknown`; round 1, replacing round 0's `00000000`);
   `spec/files/registry.json` columns `owner_kind` (`component`, `root`, `init`), `group`, `owner_component`
   (required for `component`), `max_bytes` (required), `absent_normal`; the rows of 2 (T-C03-84) as the first
   content for `RUN/db-ctl/`, `RUN/db-bridge/`, `STATE/web/tls/`, `PERSIST/audit/`, `STATE/secrets/`, `STATE/update/`
   (the group names in the test are examples, P-10 names them). New log event codes these libraries hand to the
   logger: `state_file_absent`, `state_file_present`, `ipc_busy`, `ipc_refused`, `ipc_frame_refused`,
   `ipc_idle_closed`, `ipc_stream_dropped`, `ipc_answer_timeout`, `ipc_peer_unknown`, `ipc_accept_failed`.
   F-07's vector meta-schemas need the areas `files` (op `pyjson`: input `{value: text, indent?}`, output `{text}`)
   and `ipc` (op `text_arg`: input `{text_fixture | text_hex, max_frame}`, output `{member, encoded_bytes}` or error).
3. **F-06**: `netns.Users` (F-06b) for the namespace-tier halves of 5. `fakesys.FailFS` and `fakesys.Recorder`
   (F-06f) wrap `statefile.Ops` and reach a folder through `statefile.OpenRootWith` (round 1, contract finding 7);
   C-03b's T-C03-11 (ENOSPC into the file sink) and T-SPEC-2's recorder can use them. Then the local `failOps` can go.
   A `host.Layout` RUN root of at most about 60 bytes would help other packages that still connect by path (this one
   does not need it).
4. **F-00 / gate**: `tools/fuzz.sh` finds the 9 fuzz targets by itself. The two `hermeticcheck` findings on this
   branch are F-00's (`cmd/nmbd`, `internal/buildinfo`, already F-06a's request 1); no gate script runs
   `hermeticcheck` (contract minor 11), so a step for it is asked for here (F-00's `tools/analyse.sh` is shared).
5. **C-07**: `own_action.end` (and any verb whose args carry an id rather than a `source`) checks the row's source
   against `Request.Peer.Components` in its handler.
6. **N-01 / P-10 (B20 as an open item)**: F-04d 4.9.2's `OpenDir(root)` and 4.9.6's `Paths.Root(name)` return
   `*statefile.Dir` (opened by `statefile.OpenRoot` with the root's owner, uid 0 on the box), not `*os.Root`; the
   test bed's `host.Paths.Root` returns `*os.Root` today, so the tests here open roots by `host.Paths.Dir` and
   `statefile.OpenRoot`.
7. **P-04 / P-10 (sandboxing)**: the units' system-call filter must allow `unshare(CLONE_FS)` and `fchdir` (both in
   systemd's `@system-service`; `RestrictNamespaces=` does not cover `CLONE_FS`, which is no namespace). Without
   them the folder thread fails closed: no socket can be made or reached, with an error, never by a path.
8. **C-01 / P-06** (O-F04-354's other half): accept `text_b64` for any bytes with `ipc.Text.Bytes(limit)` and check
   UTF-8 after decoding; decode args with `Request.Decode` only (exact member names; an args struct may embed
   `ipc.Text`, as config.import's does).
10. **M-04 / P-06 (the measurement lock)**: Python's `/run/nmb/speedtest.lock` is taken through
    `statefile.OpenLock` on the checked descriptor of Python's folder (`DirRule` with Python's `nmb` as owner and its
    mode 2775) and `LockFile.TryLock`, retried on the caller's `Clock`; never created, never read (4 point 19).
11. **Every later package**: input from another process or a file is decoded with `strictjson.Decode` (or through
    `Request.Decode`, `Client.Call`, `statefile.ReadJSON`), never with `encoding/json` directly (exact member names,
    4 point 16); a `go/analysis` check for it would fit C-03's lint of brief 3.11.6.
9. **C-03b**: the logger adapts `statefile.Notice` and `ipc.Notice` to lines with its repeat suppression; the frame
   encoder may switch to the log encoder of 3.1.1 (4 point 14).

12. **S-01 (review round 2)**: `status.watch` now also sends the record a `Touch` confirmed (same `seq`, later
    `as_of`), so the API can judge a watched component by the reader's rule without polling `status.get` (4 point
    21); S-01 confirms the form or asks for the old one (one line in `Touch`).
13. **C-02 (review round 2)**: the bridge writer serves the handed-over `RUN/db-bridge/ctl.sock` through
    `ipc.Activated(ln)` then `Serve`; its clients dial `Target{Owner: 0, UID: <bridge writer's uid>}` (4 point 25).
    `Listen` is for a socket the component makes itself.
14. **P-06 (review round 2)**: `bridge-file-write` uses `WriteAtomic` with `FileRule{UID: <Python's nmb>, GID: <its
    group>, Mode: <bridge.json's mode>}` on a folder opened with `DirRule{UID: <nmb>, Mode: 0o2775}`: the library sets
    and checks the owner; P-06 runs as root, which may give it.
15. **F-00 (shared `tools/test.sh`, review round 2 gate minor 2)**: the test steps run `go test` without `-v`, so no
    `NMB-NOT-RUN` line reaches a log and `testbed.tsv` cannot list the not-run tests of this package (the
    setgid-inheritance and kernel-group subtests in the gate's namespace, and the three namespace halves of 5): run
    them with `-json` (or `-v`) into `tools/testbed-report`, as F-06 5.7.3 says.
16. **F-00 (shared `tools/fuzz.sh`, gate minor 3)**: bound `-fuzzminimizetime` (for example `200x`): with Go's 60 s
    default against a 30 s fuzz time most targets stand still at 0 execs/s after the first seconds (the gate lens's
    counts).
17. **F-06 (`host.Start`, found while fixing)**: the child's `Pdeathsig` follows the OS thread that started it, and a
    goroutine that ends while locked to a thread ends that thread (statefile's folder thread does, by design): a test
    that starts a child and then makes or dials a socket lost its child to SIGKILL in about one run of two until it
    locked its own thread (`TestActivatedListenerShowsItsServer`). A note in `host.Start`'s documentation, or a
    locked thread inside it, would spare the next package.
18. **Integration (gate lens minor 6)**: on main, `hermeticcheck` (built from `main` at `7ad9401`) reports nothing in
    `internal/statefile`, `internal/ipc` or `internal/status` since round 2; its three other findings on this branch
    are files main has in newer versions (`cmd/nmbd`, `internal/buildinfo`, `internal/testbed/host`).

## 7. Security review (Quality Bar 7, the implementer's own pass)

Inputs: IPC frames (bounded before parsing by the peer's limit, strict JSON, exactly the members v, id, verb, args by
their exact names since review round 1, ids and verb codes typed, args decoded by exact names with unknown members
refused, the own source read by the same exact name as the handler reads it), state files (checked descriptor, no
link, one link count, owner, size, strict JSON by exact names), folder entries in the sweep (exact pattern,
`unlinkat` never follows), status records from other processes (≤ 63 KiB, strict, every member required, typed and
not null), error bodies and results (exact names), the server a client connects to (owner through the handle, then
`SO_PEERCRED`), Python's measurement lock (read-only, never created, never read). No error text carries a byte of
the input (round 1). No command is run, no path is taken from input, nothing listens on a network, nothing
is logged but codes and uids (a handler's error text is never answered: `internal error`). Timers and deadlines are
on the component's `Clock`. Found and fixed: an accept failure (EMFILE) ended `Serve`, so exhausting the server's
descriptors stopped the socket until a restart (`TestAcceptFailureDoesNotEndTheServer`); in review round 1 the
case-insensitive member match of encoding/json (B1, a peer could make the own-source check and its handler read two
different sources), handlers that outlived their timeout without holding a place (s3), and the torn line on a full
disk (s1). Known limits: a handler that ignores its context holds its connection's place until it returns (bounded
by the caps; `Close` waits for it); a FIFO or device node in a component folder needs that folder's owner or root to
plant (`O_NONBLOCK`, `O_NOCTTY` and the fstat check refuse it). Review round 2 (11): a write sets and checks the
rule's owner (a root writer never leaves a root-owned bridge file, and a written file always passes its own strict
read); the socket's owner and the server's user are checked against two fields, and an activated socket shows its
server, not the init system, to `SO_PEERCRED`; the client's own protocol checks (answer id, event id and form, error
body, answer limit) are pinned by tests; `max_bytes` is bounded (16 GiB), so no rule overflows the read; a sweep
leaves the temporary names of its own handle's writes in progress.

## 8. Figures (PC, amd64, `GOMAXPROCS=2`)

`BenchmarkWriteAtomic` (1 KiB, persistent root: two fsyncs on the WSL2 ext4 disk) 34.8 ms, 320 B, 7 allocations;
`BenchmarkReadJSON` 36.5 µs, 6.1 KB, 25 allocations; `BenchmarkCallRoundTrip` (one small call over the socket) 210 µs,
8.2 KB, 148 allocations. After review round 1 (the exact decoder reads each object level once more, as a map of
members): `BenchmarkReadJSON` 7.2 KB, 45 allocations; `BenchmarkCallRoundTrip` 12.2 KB, 262 allocations; their times
(117 µs and 587 µs) were taken at a load average of 12.7 on the 4 threads (three other agents building) and are not
comparable with round 0's. Memory per IPC connection: at most the peer's read limit (64 KiB; 1,536 KiB for the root
peer) plus 4 KiB of read buffer; at most 32 connections per socket. Review round 2: a request frame is checked once
(`strictjson.Decode`'s own `Check`): decoding a 64 KiB frame of 32,000 array elements took 31-34 ms before and 16-17 ms
after (scratch benchmark through `-overlay`, `GOMAXPROCS=2`, 30 iterations × 3, load average 4.4). Binary size of `nmbd`: unchanged (no command uses
these libraries yet). Not measured on the Pi 4.

## 9. The package gate (`NMB_GATE_JOBS=1 tools/gate.sh`, PC)

- **Run 1** on `ecad105` (2026-11-12 10:49 UTC): exit 1. One step failed, `analyse:staticcheck` (and with it
  `script:analyse.sh`): the gate runs staticcheck with `-checks all`, and ST1003 refused the field names `AsOfTs`,
  `LevelUntilTs`, `SinceTs`, `Restart.Ts`, `RestartTs` of `internal/status` (the targeted runs before had used the
  default checks). Every other step passed, the tests A-G and all fuzz targets included.
- **Run 2** on `a617bfd` (the renames; JSON member names unchanged), 2026-11-12 11:25 UTC, tree clean, go1.27.4, 4
  threads, 1,841 MiB: **exit 0, 0 failed entries** (72 rows of `summary.tsv`). Where each part ran: prepare
  (network: proxy, checksum database), deps (module cache, `GOPROXY=off`), build matrix (PC cross builds, `CGO_ENABLED=0`:
  amd64, arm64, arm v7, mips, mipsle), analyse (PC amd64; govulncheck with vuln.go.dev), test A (amd64, race
  detector) and B (amd64, `Pacific/Chatham`, shuffled) on the PC offline, C and D under QEMU user mode arm64, E and F
  under QEMU user mode arm v7 (offline), G compile only (mips, mipsle), 13 fuzz targets 30 s each on the PC offline
  (the 7 of this package among them), the register check and its self-test against the Python repository, the
  privacy scans of the tree and `dist/`, and the gate self-test on a copy of the repository.
- **Run 3**, after review round 1, on `e6c9824` (round 1's `c84bcc3`, `0240ce6`, `313a614` and the resumed fixer's t1 test), 2026-11-13 01:09-01:33 UTC, tree clean, go1.27.4, 4 threads, 1,841 MiB, `NMB_GATE_JOBS=1`: **exit 0, 0 failed entries** (74 rows of `summary.tsv`: round 1's two new fuzz targets `FuzzTextBytes` and `FuzzDecodeExact` added). The same places as run 2 (A, B and the 15 fuzz targets on the PC offline, C and D under QEMU user mode arm64, E and F under QEMU user mode arm v7, G compile only). No gate run of the earlier fixer after round 1 is counted: that agent was stopped at about 17:00 on 2026-11-12, possibly during a gate run that overlapped a kill by name of other agents' processes. Binary sizes unchanged.
- **Run 4**, after review round 2, on `844d10c` (the round-2 fix commit; this notes change is the only change after
  it), 2026-11-13 04:52-05:17 UTC, tree clean, go1.27.4, 4 threads, 1,841 MiB, `NMB_GATE_JOBS=1`
  (`build/gate/20261113T045203Z-gate-432565`): **exit 0, 0 failed entries** (74 rows of `summary.tsv`, every one rc 0).
  The same places as run 3: A (race) and B (`Pacific/Chatham`, shuffled) on the PC offline, C and D under QEMU user
  mode arm64, E and F under QEMU user mode arm v7 (the two-process `TestActivatedListenerShowsItsServer` among them),
  G compile only (mips, mipsle), the 15 fuzz targets 30 s each on the PC offline (the 9 of this package among them),
  the analysers (staticcheck `-checks all` on amd64 and arm v7, gosec, gocyclo, cleancode, nosec), the scans and the
  gate self-test. Binary sizes unchanged (amd64 1,630,368, arm64 1,573,024, arm v7 1,638,560, mips and mipsle
  1,835,199 bytes). The run's logs hold no `NMB-NOT-RUN` line (`go test` without `-v`, request 6.15). Before it, on
  the PC: `go vet` for amd64, arm64, arm v7, mips, mipsle; `go test -race` and `-shuffle=on` of the three packages;
  main's `hermeticcheck` (6.18); and every plant of 11 one at a time.
- **Never ran**: the tests on mips and mipsle hardware or emulation (compile only), anything on the Pi 4, the
  namespace tier with two users (5), the QEMU system guests (no test of this package needs one), the history scan
  (before a push, not per package). Binary sizes (stripped): amd64 1,630,368, arm64 1,573,024, arm v7 1,638,560, mips
  and mipsle 1,835,199 bytes, as before (no command links these libraries yet).

## 10. Review round 1

Findings of the three independent verifiers (lenses contract, security, gate) of 2026-11-12, one row each, in their
order; a finding two lenses gave is one row with both. "Fix" is the change at the cause; "proved by" names the test
that failed on the planted fault (the runner in the scratchpad puts each fault in through `go test -overlay`, so no
tracked file was changed; one fault at a time; the line it failed on is quoted). Every finding was taken as right:
none is answered with "no change" except where the row says why.

### 10.1 Blocking

| # | Lens | Finding | Fix | Proved by (planted fault → how it failed) |
| :--- | :--- | :--- | :--- | :--- |
| B1 | contract 1, security 1, gate 1 (**S**) | the strict decoders take a member whose name differs only by case (or by Unicode folding) as the field, and the later one wins: `Request.Decode`, the frame, `ownSource`, `CheckErrorBody`, `status.Decode`, `ReadJSON`, the client's results | `strictjson.Decode`: `Check`, then a decode by **exact** member names (encoding/json's struct matching is not used for member names at all; embedded structs as encoding/json reads them); unknown members refused (frames, args, error bodies, records) or ignored (state files, F-04c 3.9.1; results); null only where Go has an absent form. Every decoder of the three libraries uses it; `ownSource` and the handler's `Request.Decode` read the same exact `source`. The fuzz oracle the gate lens missed: `FuzzDecodeExact` compares with an exact-name reader built on encoding/json's generic maps | per call site, the old encoding/json decode put back: F1a `TestBadFramesAnsweredAndConnectionKept` (the case frame answered ok, "want error invalid for id 0"), F1b `TestCallerAllowList` ("…ok:true… want error refused for id 21"), F1c `TestRequestDecodeExact` ("…ok:true… want error invalid for id 4"), F1d `TestCheckErrorBodyRefuses`, F1e `TestDecodeMembers` ("Seq after seq accepted: seq 77"), F1f `TestStrictReadRefuses/case-variant`, F1g `TestClientCallAndStream` ("{Seq:2} … want seq 1"); F1h (the decoder falls back to a case-insensitive match) `TestDecodeExactNames`, and with the fuzz seeds alone (F1i) `FuzzDecodeExact` ("input {\"ſeq\":1}: Decode {Seq:1 …}, exact reader {Seq:0 …}") |
| B2 | contract 2 (**S**) | T-IPC-2 did not show that the components are looked up by the `SO_PEERCRED` uid: the test Resolver answered any uid | the test Resolver answers only for its uid (the test user's, from `SO_PEERCRED`) and records what it is asked; `TestCallerAllowList` checks it was asked for the peer's uid only; new `TestPeerResolvedFromCredentials` hands out uid 4242 and 4243 through the credential seam (the Resolver knows 4242 only) | F2 (`ComponentOf(0)`, the verifier's plant I1): `TestCallerAllowList` ("[netd] calling status.get … refused … want an answer": the Resolver knows no uid 0), and `TestPeerResolvedFromCredentials` |
| B3 | contract 3 | nothing tested that `status.Get` judges freshness | new `TestGetJudgesFreshness` over IPC: fresh, stale after a hung loop whose `status.get` still answers, fresh after `Touch`, other boot | F3 (`Get` without `Judge`, plant T7): `TestGetJudgesFreshness` ("a hung owner's old record over IPC: {Known:true …}") |
| B4 | contract 4 (**S**), gate 2 | T-C03-78: the group half was a silent `t.Logf` in the gate's namespace, and the `fstat` check before the rename was not proved | (a) through the seam (B7): `TestExactModeAndGroup/rule-group` (a group the test user is no member of, set by `fchown(-1, gid)` before `renameat`, the order checked), `/lying-fchown` (the call answers success and changes nothing: refused `bad_mode`, old file kept, no temporary name, no rename), `/mode-not-set` (the same for `fchmod`); the kernel's setgid inheritance runs where a second group exists and is otherwise reported with `tier.NotRun` (`NMB-NOT-RUN`, reason `no-subordinate-ids`), never a silent pass; (b) the shared `setModeAndGroup` of the write and the append | F4a (`fchown` removed): first `TestAppendModeAndGroup` ("OpenAppend with the rule's group: … bad_mode: the group is not the rule's"), and `rule-group` the same way; F4b (mode check `if false`, plant S7b): `mode-not-set` ("error <nil>, want reason bad_mode"); F4c (group comparison off, plant S7): `lying-fchown` of the append ("error <nil>, want reason bad_mode") |
| B5 | contract 5 | the cap and timer tests took their figures from the package's constants | the behaviour tests use the contract's figures written out (8, 32, 4 streams, idle 30 s with the edge at 29.999 s, the slow reader at 5 s with the edge at 4.999 s, frames of 64 KiB and 1,536 KiB, 63 KiB payload, 1 KiB detail, 3,601 s refused) and `TestContractFigures` pins every constant of `limits.go` | F5a idle 60 s (I8): `TestIdleRule` hung ("tier: test hung after 1m0s": the idle connection stayed open at 30 s), and `TestContractFigures`; F5b 16 per uid (I9): `TestConnectionCaps` hung (the 9th connection was admitted and waited for a frame), and `TestContractFigures`; F5c 50 s (I11): `TestSlowStreamReaderDropped` hung (no drop at 5 s); F5d 64 per socket: `TestConnectionCaps` hung (the 33rd admitted); F5e 5 streams: `TestStreamCapPerUID` ("…ok:true… want error busy for id 3"); F5f answer 3 s: `TestContractFigures` ("answer 2 s: 3000000000, want 2000000000"); F5g connect 2 s: `TestContractFigures` ("connect 1 s: …"); F5h max_frame 2 MiB: `TestReadLimitPerPeerBeforeParsing` (1,536 KiB + 1 answered) |
| B6 | contract 6 (**S**) | T-FILE-1's measurement-lock half had neither a primitive nor a test | `(*Dir).OpenLock(name, owner)` → `LockFile` (`TryLock` = `flock(LOCK_EX\|LOCK_NB)` as Python's runner takes it, `Unlock`, `Close`): `O_RDONLY\|O_NOFOLLOW\|O_NONBLOCK\|O_NOCTTY\|O_CLOEXEC`, `fstat` regular, one link, the owner; never created, never read (no fallback file, against Python's `tempfile` fallback); `TestMeasurementLock` (missing and not created, a 0444 file opened, exclusive between two holders, no read call, another owner, a link, two links, a FIFO without blocking, `../`) | F6a (link count): "error <nil>, want reason not_regular" (two links); F6b (owner): "error <nil>, want reason wrong_owner"; F6c (`O_CREAT`): "error <nil>, want reason missing" (the lock was made); F6d (no `O_NOFOLLOW`): "error <nil>, want reason not_regular" (the link) |
| B7 | contract 7 | the seam K-d10 asks for (`sysOps`) was unexported: no package could fail or record a call | exported `statefile.Ops` (the descriptor calls and, new, the folder thread's name calls `Lstat`, `Lchown`, `Chmod`, `Rename`, `Unlink`, `Bind`, `Connect`, and `Ftruncate`), `SystemOps()`, `OpenRootWith(ops, …)`; `Sub` keeps the parent's `Ops`. `TestOpsSeamFromOutside` (package `statefile_test`) fails the first `fsync` with `ENOSPC` from outside the package | the test does not compile against the round-0 API (no `Ops`, no `OpenRootWith`) |
| S2 | security 2 (**S**) | `OpenAppend`'s `fstat` check of the opened file was not proved | `TestAppendRefusesWhatTheOpenLetsThrough`: a hard link (its other name unchanged), another owner, a file over `max_bytes`, a FIFO that has a reader (the non-blocking open succeeds, only the check refuses) | S2 (the check removed, the verifier's plant): "error <nil>, want reason not_regular" (the hard link) |
| S3 | security 3 (**S**), contract minor 1 | T-C03-83 (a) did not show that the owner check through the handle refuses before connecting: `SO_PEERCRED` gave the same answer, and the impostor's count was read after one signal | the impostor no longer accepts during (a); after the refusal its listen queue is read with a non-blocking `accept4` (a Unix `connect` returns once queued, so no wait is needed): it must be empty. The round-0 notes' claim ("the impostor saw 2 connections") was not reproducible and is withdrawn | M1 (`e.UID != owner` → `false`): "(a) the client connected to a socket of another owner before refusing it", 3 of 3 runs |
| S4 | security 4 (**S**) | a folder writable by others with a rule of mode 0 was not proved refused | `TestUnsafeRootsRefused` → `othersWritable`: 0757, 0703, 0702 refused; a folder of another group than the rule's refused (security minor 6) | S4 (the others-write case removed): "error <nil>, want reason bad_folder"; S5 (the group case off): "error <nil>, want reason bad_folder" |
| G3 | gate 3 (**S**), contract minor 4 | the socket's client group: removing the `Lchown` passed every test | `bindSocket` makes its name calls through `Ops`; `TestSocketModeAndGroup`: `lchown -1 <gid>`, `chmod 0660`, `rename` in this order for a group the test user is no member of; a lying `lchown` or `chmod` is refused `bad_mode` and nothing is renamed into place; the kernel case with a second group (or `tier.NotRun`) | M4 (`Lchown` removed): "ListenUnix with the client group: … bad_mode" (lstat shows no group); M4b (group not compared): "error <nil>, want reason bad_mode" (the lying `lchown`) |

### 10.2 Minor

| # | Lens | Finding | Fix or answer | Proved by |
| :--- | :--- | :--- | :--- | :--- |
| c1 | contract | T-C03-83 (a) claim not reproducible | see S3 | M1 |
| c2 | contract | `requiredMembers` not proved | `TestDecodeMembers` removes each of the 12 members in turn | M2 (the loop off): "a record without as_of_ts accepted" |
| c3 | contract | `Judge`'s edge not tested | `TestJudgeBoundary`: exactly `max_age_ms` fresh, 1 ms more stale | M3 (`>=`): "exactly max_age_ms: {Known:false Reason:stale …}" |
| c4 | contract | socket group not proved | see G3 | M4, M4b |
| c5 | contract | `Verb.Stream` hid `Spec.Stream` | the handler field is `Verb.HandleStream`; `v.Stream` is the spec's column again | compile-time (every use changed) |
| c6 | contract, gate minor 1 and 8 | `wg.Add` after `admit` outside the lock, concurrent with `Close`'s `Wait`; handlers and stream finishers not in the wait group, so `Close` returned while a handler ran | `admit` adds to the wait group under the lock `Close` takes to set `closed` (a closed server closes the connection instead); every other goroutine is added from a goroutine the group already counts; `call` waits for its handler after a timeout (see s3), so `Close` waits for every goroutine it started, as its doc says. The gate lens's unattributed race report between `Close` and `Serve` fits the `Add`/`Wait` race (the race detector reports `WaitGroup` misuse as a data race); after the fix (and the `Serve` fix of the last paragraph) the lens's stress form (60 servers closed while 6 clients connect and call, a scratch test through `-overlay`, `-race`) passed 7 of 7 runs (4 inlined, 3 with `-gcflags=all=-l`) without a race report | M6 (`<-done` removed): `TestHungHandlerHoldsItsPlace` ("…ok:true… want error busy for id 0"); M6b (also the handler out of the wait group) `TestCloseWaitsForHandlers` ("Close returned while a handler still ran") |
| c7 | contract, gate minor 5 | a record written while `Boot()` is unknown carried the placeholders `boot` `00000000` and `as_of_mono` 0 (F-04c 3.1 point 3); `"version":""` and `"level_until_ts":null` were accepted | there is no record without its stamp: `Record` answers `ErrBootUnknown`, `status.get` and `status.watch` answer `unavailable` with reason `boot_unknown`, and `status.Get` shows unknown with reason `boot_unknown`; `UnknownBoot` is gone. `Decode` refuses a null member, an empty `version`, and (through `strictjson.Decode`) a null in place of a number, a text or an object (round 0 read `"as_of_ts":null` as 0) | B1 (the check removed): "a record without its boot stamp: {…\"boot\":\"\"…}"; B2 (the reason not mapped): "status.get: {Known:false Reason:no_answer …}"; G1 (`version` ""): "empty version accepted"; G2 (null): "a record with level_until_ts null accepted"; N1 (decoder: null as zero): `TestDecodeNull` ("Decode({\"seq\":null}) = <nil>, want refused") |
| c8 | contract | the frame encoder escaped U+2028 and U+2029 | `Marshal` writes them as they are (an escape found by walking encoding/json's backslash pairs, so a text holding ` ` as six characters stays `\\u2028`); 4 point 14 updated | G5: "Marshal(\"a\u2028b\u2029\") = \"\\\"a\\\\u2028…" |
| c9 | contract | T-C03-45's half "kernel lines only via the fake root action" not mapped | it is C-03c's (system log view); mapped in 2 | — |
| c10 | contract | T-C03-85 checked with CPython 3.12.3: 20 of 20 equal | no change; F-05's `pyreadfile` capture still to come (5) | — |
| c11 | contract | `hermeticcheck` reports 2 findings (`cmd/nmbd`, `internal/buildinfo`) and no gate script runs it | outside C-03a; request 6.4 (F-00 and the orchestrator); `hermeticcheck .` on this branch after round 1 still reports exactly those two | — |
| c12 | contract | T-C03-95 and T-C03-96 are in no row of brief section 11 | request 6.1 (for the integrator's record) | — |
| s1 | security | a torn write on a full disk stayed and glued the next line to it | `WriteLines` cuts a short write back with `ftruncate` to the last whole line; when that fails, the writer refuses every later write (`ReasonIO`); `TestAppendTornWriteTakenBack` | S6 (no `ftruncate`): the file held `{"a":"first"}` then `{"b":"tor{"c":"next"}` |
| s2 | security | the strict read accepts a file writable by group or others | **no change**: F-04c 3.9.1's reading rules have no mode check; a component folder is 0750, so "others" cannot reach its files, and the group's write right is the register's mode, which every writer here sets exactly (T-C03-78); the reader that meets other writers' modes is rule (5) of F-04c 3.9.1 (Python-written files in Python's 2775 folders, `0664` by Python's umask), which takes nothing from them as trusted. Refusing group-writable files would break that rule; refusing only `o+w` there is the bridge reader's (P-13) decision | — |
| s3 | security | handler goroutines unbounded: 200 timed-out calls left 200 handlers with 0 connections | the connection's place stays taken until its handler has ended (after the timeout answer and the close), so the caps (8 per uid, 32 per socket) bound the handlers too; `TestHungHandlerHoldsItsPlace` (8 hung handlers, the 9th connection busy, free again after they end), `TestCloseWaitsForHandlers` | M6: `TestHungHandlerHoldsItsPlace` ("…ok:true… want error busy for id 0"); M6b (also the handler out of the wait group) `TestCloseWaitsForHandlers` ("Close returned while a handler still ran") |
| s4 | security | the publisher accepted details a reader refuses (`uint64(1)<<60`) | `encodeMembers` runs `strictjson.Check` on each value with the depth left inside the record; `TestPublisherRefuses` (2^60, 31 levels) | S7: "update {… big 1152921504606846976} accepted" |
| s5 | security | the stream event size check was untested | `TestStreamEventOverTheLimit` | S8: "an event over 64 KiB: <nil>" |
| s6 | security | the folder group check was untested | see S4 | S5 |
| s7 | security | strict-read errors quoted one byte of the file | `strictjson`'s syntax errors say "syntax error at byte N", never the byte; `noContentInErrors`, `TestDecodeRefusesTargets` | S9: "the error quotes the file's content: … invalid character 'h' …" |
| s8 | security | `OpenRoot` refuses a link only as the last component | **no change**: within the contract (F-04d 4.9.2: the root "opened through a handle … `O_DIRECTORY\|O_NOFOLLOW`, owner and mode checked"); the root's path comes from the path table (P-10, root-owned parents), and the root itself is checked as root-owned and not writable by others, so a link in a parent can only be made by root | — |
| s9 | security | T-C03-78's setgid half passed silently | see B4 (`tier.NotRun`) | — |
| s10 | security | the namespace-tier halves are unit-tier only | still open, 5 (F-06b's `netns.Users`) | — |
| s11 | security | the notes claimed exact members | true now (B1); 7 rewritten | — |
| g2 | gate | `FuzzIPCFrame` never reached either frame limit by fuzzing | a third fuzz argument puts the input's first frame within 255 bytes of the limit (leading JSON whitespace), with seeds on both sides of 64 KiB and of 1,536 KiB; the target also checks that a decoded request passes the own-source check only with its exact `source` | — (fuzz) |
| g3 | gate | `Text.Bytes` and `ownSource`'s decode had no fuzz target | `FuzzTextBytes`; `ownSource` in `FuzzIPCFrame` (g2). The new target found that `text_b64` with line breaks was accepted (Go's decoder skips `\r` and `\n`): now refused, the form is exactly standard base64 | G6 (the refusal off): the seed `eA==\n`: "text_b64 … is not the standard form of what it gave" |
| g4 | gate | `Listener.Close` lstat then remove by name could remove a newer instance's socket | `Close` no longer removes the name: Linux cannot remove a name only if it is still this socket's; a stale `ctl.sock` answers "connection refused" (unavailable, as a missing one) and the next `Listen` replaces it in one step (rename) | — (no race left to test) |
| g6 | gate | `pyjson.Encode` wrote a key twice | refused (no Python dict holds a key twice); `TestPyJSONRefuses` | G3: "Encode(Object{a: 1, a: 2}) accepted" |
| g7 | gate | a refused new append file was left empty | `OpenAppend` opens an existing file, or creates one with `O_EXCL`, and removes a file it created and then refused; `TestAppendModeAndGroup` | G4: "a refused new file was left: [new.jsonl]" |
| t2 | gate run of round 1 | (found by the gate itself, step F, arm v7 under QEMU, shuffled; reproduced once in about eight runs with the gate's seed under QEMU at a load average of 12) `TestSlowStreamReaderDropped`: "the handler did not end". A test fault, present since round 0: a stream handler opens its stream before the server's goroutine has made the stream's opening limit, so the test's "no timer scheduled" could be seen before that limit existed, the next timer counted was the opening limit instead of the blocked write's, and the write's own 5 s were made after the clock had moved | the test waits until the server holds both streams as open (`bed.streaming`) before it counts timers; the product is unchanged | 8 of 8 runs with the gate's seed under QEMU arm v7 passed after the change (a race of the test, so no planted fault) |
| t1 | gate run of round 1 | (found by the gate itself, step D, arm64 under QEMU, shuffled) `TestAnswerLimitPerVerb/status.get-after-3s`: "the server did not answer timeout". When the connection's goroutine reaches its select only after the limit passed, the handler's end (it returns `ctx.Err()`) and the limit are both ready, and the select took the handler's error, answered `internal`. Present since round 0 | `call` answers `timeout` when the handler returns an error after its ctx ended, whichever case the select takes (`timedOut`); `TestGivingUpAtTheLimitIsTimeout` (20 calls) | T1 (the new check off) survived 3 of 3 runs of `TestGivingUpAtTheLimitIsTimeout` on the PC (the order needs a slow machine). Resumed fixer (2026-11-13): `TestLateSelectIsTimeout` forces that order without a product seam: the bed's clock is wrapped (`lateClock`; the server's only `WithTimeout` is a call's answer limit) so the limit has ended already and its `Done`, which only the connection's select calls, waits until the handler has returned, so both cases are ready, 32 calls; T1 → "code internal key ipc.error.internal, want timeout", 3 of 3 runs |

Re-check by the resumed fixer (2026-11-13, on `313a614`, the PC, one plant at a time through `go test -overlay`, no tracked file changed): the verifiers' own plants put back against the round-1 code, and each failed the suite: I1 (`ComponentOf(0)`), T7 (`Get` without `Judge`), S7b, S7, S6 (`fchown` off), I8, I9, I11 (each hung to the 120 s limit and failed `TestContractFigures`), the append's `checkOpenFile` off, M1 (`e.UID != owner` off, `TestClientChecksTheServersUser`), S4, S5, M4 (`Lchown` off), M2, M3, S8, the lock's link count off, and encoding/json put back in `ownSource` (F1b) and in `status.Decode` (F1e). One row was not proved by a failing test: t1; `TestLateSelectIsTimeout` was added for it (row t1). Every finding of the three lenses has its row above: contract blocking 1-7 → B1-B7; security blocking 1 → B1, 2-4 → S2-S4; gate blocking 1 → B1, 2 → B4, 3 → G3; contract minors 1-12 → c1-c12; security minors 1-11 → s1-s11; gate minors 1 and 8 → c6, 2-4 → g2-g4, 5 → c7, 6, 7 → g6, g7.

Also found while fixing: (1) the decoder change makes a null in place of an integer of a status record an error
(round 0 read `"as_of_ts":null` as 0, a value that was never measured); covered by B1's and c7's tests. (2) A stress
run of the gate lens's form (60 servers closed while 6 clients each connect and call, in a scratch test given through
`-overlay`) hung: a server closed before its `Serve` began returned `ErrClosed` but left the listener open, so queued
clients waited for an accept that never came (on the box until their own answer limit). `Serve` now closes a
listener it is given after `Close`; `TestServeAfterClose` (L1, the close removed: "the listener is still open").

## 11. Review round 2

Findings of the three independent verifiers (lenses contract, security, gate) of 2026-11-13 on `b19ac39`, one row
each in their order; a finding two lenses gave is one row, named by both. "Cause" is where the fault was, "fix" the
change at that cause, "test" the test that failed on the planted fault (put in through `go test -overlay` from the
scratchpad, one at a time, no tracked file changed; the failing line quoted). Every blocking finding was taken as
right. Where a row says "no change", it says why.

### 11.1 Blocking

| # | Lens | Cause | Fix | Test (planted fault → how it failed) |
| :--- | :--- | :--- | :--- | :--- |
| B1 | contract 1 (**S**) | `setModeAndGroup` (`write.go`) made only `fchown(-1, gid)`, as brief 3.11.4 words it, and `FileRule.UID` was read by reads only: a root writer left a root-owned bridge file, and `WriteAtomic` reported success for a file its own strict read with the same rule refused (`wrong_owner`). F-04c 3.9.4 (the contract wins) sets Python's owner with `fchown` on the descriptor (O-F04-652) | every write, and every file `OpenAppend` creates, gets `fchown(uid, gid)` (`gid` −1 for `AnyGroup`) before `fchmod`, and fstat checks owner, mode and group before the rename (`bad_mode`, old file kept, no temporary name left); an existing append file of another owner is still refused, never taken over; `FileRule.UID` documented as the owner a write sets (4 point 2) | `TestWriteGivesTheRuleOwner`: (a) real kernel, a writer that may not give the owner is refused; (b) a kernel that may (root's `CAP_CHOWN`, through the seam: the owner is kept per inode, so the next descriptor sees it): calls `fchown <uid> -1`, `fchmod 0644`, `renameat`, and the strict `Read` of the same rule takes the file; (c) an `fchown` that answers success and changes nothing is refused before the rename. `TestAppendGivesTheRuleOwner`. O1 (round 1's `fchown(-1, gid)`, no owner check): "write_test.go:205: error <nil>, want reason bad_mode" and "append_test.go:222: error <nil>, want reason bad_mode"; O2 (only the owner comparison off): "write_test.go:221: error <nil>, want reason bad_mode" (c). The verifier's scratch test `TestScratchWriteIgnoresOwner`, run on the fix: the write is refused and no file is made, so its own `stat` of the file stops it ("no such file or directory"), as it should |
| B2 | contract 2 | the only test of the 63 KiB bound (`TestRecordCutAndServed`) compared with the package's own constant, with a record of about 41 KiB | `TestRecordBoundAt63KiB` with the figures written out: a record of exactly 64,512 bytes is not cut, 64,513 is, and a record that would be 65,530 bytes (inside 64 KiB, not inside 64 KiB with its envelope) is cut and served by `status.get` over IPC as known | S1 (`MaxRecordBytes = ipc.DefaultMaxFrame`, the verifier's plant `81-record64k`): "cut_test.go:111: a record of 64513 bytes, over 63 KiB" |
| B3 | contract 3 | in `TestAnswerLimitPerVerb` the client's own 2 s ended the call first, so the server's `timeout` answer never decided; no test could fail on F-04c 3.10.1's "a client treats a timeout as unavailable" (`client.go` `exchange`) | product unchanged (the mapping was right); `TestServerTimeoutIsUnavailable`: the client's table gives `status.get` 5 s, the server's row the default 2 s, the fake clock moves 2 s: the server answers `timeout` (its notice seen) and the client returns `unavailable` | T1 (`case e != nil && e.Code == CodeTimeout:` → `case false:`, the verifier's plant): "timeout_test.go:92: the server's timeout answer: ipc timeout: no answer within the verb's limit (code timeout), want unavailable" |
| B4 | contract 4, security minor 12 | `encodeRecord` only dropped whole members, so one long text dropped itself and every member after it; brief 3.11.3 cuts by 3.1.9's values rule, which cuts a text over 2 KiB first | `encode.go`: when (and only when) the record would pass 63 KiB, every member whose value is a text over 2 KiB is cut as a text field (`cutText`: at a character boundary, never inside an escape, marker `…[cut <n> bytes]` with the encoded bytes removed, all within 2 KiB), then members are dropped whole from the last back; `details_cut` set for either (4 point 20, with the open point for the orchestrator: as built a record that fits is never cut) | `TestDetailsCutByTheValuesRule` (a 65 KiB text, texts of quotes, of control characters and of two-byte characters, a member after them kept; a 3 KiB text in a record that fits kept whole), `TestRecordCutAndServed` (now: the 40 KiB text cut with its marker, the lists that are no text dropped from the last back). S2 (`cutTexts` off, round 1's rule): "cut_test.go:142: one long text dropped the members after it: <nil>, 0 members" and "status_test.go:204: cut record (41309 bytes) …"; S3 (cut inside an escape): "… not strict JSON: no complete value"; S6 (the marker counts the whole text): "marker says 66560 bytes cut, 64532 were"; S7 (texts cut also when the record fits): "… 0 members" (no `details_cut`) |
| B5 | security 1 (**S**), contract minor 3 | `ipc.Target` had one `UID` for both the lstat owner of the socket (`DialUnix`) and the `SO_PEERCRED` check, and `Serve` served an activated listener as given: for `RUN/db-bridge/ctl.sock` (root-owned, made by the init system, F-04c 3.9.3, F-04d 4.9.2) no target could be right, and the kernel shows a client the credentials of the process that called `listen(2)`, the init system's | `Target{Dir, Name, Owner, UID}`: `Owner` checked by lstat through the handle, `UID` by `SO_PEERCRED`; `ipc.ComponentTarget(dir, uid)` for a component's own socket; `ipc.Activated(ln)` checks a handed-over socket (listening, `SOCK_STREAM`, Unix) and calls `listen(2)` on it again, so clients see the serving process (4 point 25; requests 6.13 to C-02) | `TestBridgeSocketOwnedByTheInitSystem` (a seam kernel shows the socket root-owned: `Owner 0, UID me` connects and calls; `Owner me` and `UID me+1` are refused `peer_mismatch`), `TestActivatedListenerShowsItsServer` (two processes: the test is the init system, makes the listening socket and lets a re-executed child inherit it as socket activation does; the child serves it after `Activated`; a second connection shows the child's pid, not the parent's), `TestClientChecksTheServersUser` (a) now with `Owner`. A1 (`Activated` without `listen`): "SO_PEERCRED shows pid 382217 (this process 382217), want the serving child's 382228"; A2 (`DialUnix` given `t.UID`, round 1's one field): "a root-owned socket served by the writer's user: ipc refused: the socket is not the expected user's socket" and "client_test.go:163: (a) impostor of another owner: <nil>"; A3 (`SO_PEERCRED` compared with `Owner`): "… ipc refused: the server is not the expected user" |
| B6 | gate 1 | two package-level variables in `strictjson/decode.go` (`reflect.TypeFor` of `json.Unmarshaler` and `encoding.TextUnmarshaler`): F-06 5.8 refuses package initialisation outside its list; this branch's older `hermeticcheck` did not see it, and no gate step runs it | both computed inside two small functions (`decodesItself`, `decodesText`) where they are used | the test is main's accepted `hermeticcheck` (built from `main` at `7ad9401` into the scratchpad, run on this tree): before, 6 findings, 3 of them "internal/statefile/strictjson/decode.go:33/34: init: package initialisation calls reflect.TypeFor …"; after, 3 findings, none in `internal/statefile`, `internal/ipc` or `internal/status` (the other three are this branch's older `cmd/nmbd`, `internal/buildinfo` and `internal/testbed/host` files; 6.18). A gate step for `hermeticcheck` is still asked for (6.4) |

### 11.2 Minor

| # | Lens | Finding | Fix or answer | Test (planted fault → how it failed) |
| :--- | :--- | :--- | :--- | :--- |
| c1 | contract 1, security 1, gate 5 | the namespace-tier halves were only in the notes; no test declared them | three tests end with `tier.NotRun` (tier `netns`, feature `users`, reason `tier-not-in-run`): `TestPeerCheckWithTwoRealUsers`, `TestImpostorOfAnotherRealUser`, `TestOwnerOfAnotherRealUser`; not `tier.Need(t, tier.Netns)`, because main's `hermeticcheck` requires a netns test to be `tier.Need` and one `netns.Run` (rule `netnsshape`) and `netns` is F-06b's (5). Their lines reach a gate log only with request 6.15 | `go test -v`: three `NMB-NOT-RUN tier=netns feature=users … reason=tier-not-in-run` lines |
| c2 | contract 2 | `status.watch` sent only on `Publish`: a watcher could not tell a healthy idle component from a hung one | `Touch` sends the confirmed record to the subscribers when there are any (4 point 21; S-01 confirms, 6.12) | `TestTouchReachesWatchers`. P7 (the send off): "status_test.go:234: a Touch sent no record to the watchers" |
| c3 | contract 3 | `RUN/db-bridge/ctl.sock`: one uid for socket and peer | see B5 | A1-A3 |
| c4 | contract 4 | `own_action.end` carries no source; T-C03-95's ".end for another component's source refused" has no test here | no change in this part: the verb's args are `{id, result}` (F-04c 3.10.2), so only the store can match the window's source with `Request.Peer.Components` (4 point 12, request 6.5 to C-07, which writes that test) | — |
| c5 | contract 5 | `Subscribe(filter) → channel` (F-04c 3.10.3) vs `Publisher.Subscribe(buf)` | no change: one publisher per component, so the publisher is the filter; the records come encoded, as `status.watch` sends them (4 point 23) | — |
| c6 | contract 6 | `Roots()` holds `BOOT` | no change: F-04c 3.9.3 has register rows on the boot partition, and F-06a's accepted `host.Layout` names it `BOOT`; the code is the integrator's (4 point 24) | — |
| c7 | contract 7 | declared items (T-C03-84 generator half, T-SPEC-1, `log.tail` paging, F-05's capture); the lens's own CPython 3.12.3 check of the 20 vectors and a 20,000-case differential found 0 mismatches | no change (5) | — |
| c8 | contract 8 | API names and members checked against F-04c 3.9.1/3.10, no difference | no change | — |
| s1 | security 1 | namespace halves | see c1 | — |
| s2 | security 2 | `Sweep` removed the temporary names of the same process's writes in progress (the write then failed `missing`) | a handle holds the temporary names it is writing (`Dir.hold` before the create, `release` after the rename or the removal; `WriteAtomic` and `ListenUnix`), and `Sweep` leaves them; a name of the pid is not enough, since a restarted unit in a pid namespace can have the same pid | `TestSweepLeavesWritesInFlight` (a sweep between the write and the rename, and one after the socket's bind: both succeed, the stale name is removed). Q1 (the check off): "sweep_test.go:212: a write with a Sweep between its steps: statefile write STATE/speed/box.json: missing: no such file or directory" |
| s3 | security 3 | the stem's `{1,64}` bound had no test | `TestTempNamePatternEdges` (stem 64 and 65, pid 10 and 11 digits, 15 and 17 hex digits; a 65-byte stem is not swept); two fuzz seeds at the edge | Q2 (the bound off, the verifier's mutant): "isTempName(".a…(65)….1.0123456789abcdef.tmp") = true, want false" |
| s4 | security 4 | the read's two size checks were never shown each to be needed | `TestStrictReadBoundsEach`: a file that grows after fstat (a seam fstat shows it empty) is refused by the read's own bound; an oversized file is refused by fstat before any read call | Q3 (read bound off): "read_test.go:184: error <nil>, want reason oversized"; Q4 (fstat size check off): "read_test.go:189: an oversized file was read (1 read calls) before it was refused" |
| s5 | security 5 | the client's protocol checks had no tests | `TestClientRefusesWhatBreaksTheProtocol` with a scripted server of the test user: an answer to another id, an error body outside the one form, a result that is no object, an answer over the verb's frame limit, an event of another stream, an event that is a list or a text; a correct stream as the control | P1 (answer id check off): "protocol_test.go:59: other-id: <nil>, want internal"; P2 (`CheckErrorBody`'s result ignored): "bad-error-body: <nil>, want internal"; P3 (answer limit 4 × 1,536 KiB): "over-the-limit: <nil>, want unavailable"; P4 (event id off): "protocol_test.go:76: other-stream: Next: <nil>" |
| s6 | security 6 | `version` left out when unknown had no test | `TestUnknownVersionLeftOut` (no `version` member; the reader takes the record) | S4 (`omitempty` off): "a record without a known version names one: {… "version":"" …}" |
| s7 | security 7 | `status.Get` never compared the component | `Get(ctx, clk, cl, component)`; a record of another component is `invalid` (4 point 22) | `TestGetJudgesFreshness` (netd's record asked for as wifi). S5 (the comparison off): "netd's record on the socket asked for wifi (review round 2): {Known:true …}" |
| s8 | security 8 | `Stream.Send` sent events that are no object, and the client took them | `Send` refuses an event that is no object; `decodeEvent` refuses one | `TestEventIsAnObject` (a list and a text refused, the object sent first), and the event cases of s5. P5 (the client's check off): "event-no-object: Next: <nil>"; P6 (`Send`'s check off): "first event map[], ipc internal: the server's event breaks the protocol; want the object" |
| s9 | security 9 | `TestNoFallbackForAMissingOrUnwritableRoot` failed under plain `unshare -rn` (`CAP_DAC_OVERRIDE`) | when `access(2)` says the process may write the 0550 folder, the kernel's refusal comes from the seam (`EACCES` on the create), so the no-fallback check still runs; the gate's form keeps the real kernel's refusal | ran under `unshare -rn`: PASS with "the process overrides file modes: EACCES comes from the system-call seam"; plain `go test`: the real kernel's path |
| s10 | security 10 | with `O_NONBLOCK` off the FIFO case hung until `go test`'s timeout | the FIFO reads run in a goroutine; at the 10 s real deadline the test fails and opens the FIFO `O_RDWR`, which lets the blocked open go | Q7 (`O_NONBLOCK` off `readFlags`): "primitive_test.go:124: the FIFO blocked" after 10.18 s |
| s11 | security 11 | the `holds_connection` exemption is never cleared | no change: recorded in 4 point 11; only root may call `speed.hold`, and the hold lasts until the connection closes (F-04c 3.10.2) | — |
| s12 | security 12 | the values rule's text cut | see B4 | — |
| s13 | security 13 | a 0666 file in a 0750 folder is read as valid | no change: as round 1 s2 (F-04c 3.9.1's reading rules) | — |
| g1 | gate minor 1 | `MaxBytes = math.MaxInt64` overflowed the read's buffer size (panic) | `MaxFileBytes` (16 GiB: above every file the contracts name, F-04b 3.12's 2 GiB + 64 MiB backup, F-04e 4.15's 1 GiB update upload) in `FileRule.checkRead` and `Row.Check` | `TestRuleLimits` (MaxInt64, 16 GiB + 1, 0, −1 refused as rules and rows; 16 GiB taken). Q5 (`checkRead` unbounded): "panic: runtime error: makeslice: len out of range"; Q6 (`Row.Check` unbounded): "a register row with max_bytes 9223372036854775807 was accepted" |
| g2 | gate minor 2 | the not-run markers never reach a gate log | shared `tools/test.sh`: request 6.15 | — |
| g3 | gate minor 3 | fuzzing stalls on Go's default minimisation time | shared `tools/fuzz.sh`: request 6.16 | — |
| g4 | gate minor 4 | a frame was checked twice (`decodeRequest`, `decodeWire`, then `strictjson.Decode`) | each checks once: `strictjson.Decode` runs `Check`, and `errors.Is(err, strictjson.ErrNotStrict)` tells a syntax refusal from a shape one; the args are still checked once more by the handler's `Request.Decode` | the frame tests (`TestBadFramesAnsweredAndConnectionKept`, `FuzzIPCFrame`'s seeds) unchanged and passing; 64 KiB frame of 32,000 elements: 31-34 ms → 16-17 ms (8) |
| g5 | gate minor 5 | namespace halves | see c1 | — |
| g6 | gate minor 6 | the branch is not based on main's accepted F-06a | the integration is the orchestrator's; with main's `hermeticcheck` this tree has no finding in the three packages (6.18) | — |

Also found while fixing: `host.Start`'s `Pdeathsig` follows the OS thread that started the child, and statefile's
folder thread ends its locked thread by design, so a test that starts a child and then makes or dials a socket can
lose the child to SIGKILL (seen once in two runs before the fix; `TestActivatedListenerShowsItsServer` locks its own
thread, then 30 of 30 runs passed): request 6.17. And the plant of T1 also failed `TestHungHandlerHoldsItsPlace`
("call 6: ipc timeout … want unavailable") in that run: that test's client and server limits are both 2 s, so which
one ends a call depends on the order of the two timers; it is a stand-in only, B3's test is the one that decides.
