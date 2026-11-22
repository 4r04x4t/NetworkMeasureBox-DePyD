# C-04a implementer's notes: the scrubber library (`internal/redact`, `redacttest`)

Part C-04a of the accepted brief C-04 (`pkg/C-04@be73a0e`, `docs/briefs/C-04.md`, section 11 Split): sections
4.1-4.9, 5.2-5.7, 5.9-5.10, the in-process `redact.Service` and the hook adapters. Contracts read at `pkg/F-04@11f8cd9`
(5.1 only, as section 5.2 says: "nothing of F-04 is needed for it beyond 5.1"). Branch `pkg/C-04a` from `main` at
`19765bd` (C-03a, F-06a, F-05a merged). Standard library only: no new dependency, `go.mod` and `go.sum` unchanged.

Written 2026-11-18 on the development PC (WSL2, 4 threads, shared: load average 10-14 during the work, every run
under `nice -n 10`, `GOMAXPROCS=2`). The box was not touched. No QEMU guest was started.

## 1. What was built

| File | Content |
| :--- | :--- |
| `doc.go`, `kind.go`, `profile.go` | kinds and markers (the table of 4.2), the four profiles as a closed enum with the table of 4.7 as one function (`treats`, `Masks`) |
| `names.go` | the name matcher of 4.1 point 2: secret names as substrings, personal names anchored, the exempt list, the short exact names (query and header contexts only); `RefusedName` |
| `sanitize.go`, `fold.go`, `variants.go` | control characters and invalid UTF-8 to U+FFFD (4.4 point 8, 5.2); Unicode simple folding; the needle variants of 4.4 point 1 |
| `automaton.go`, `needles.go` | Aho-Corasick automaton (dense root row, sorted edge lists, fail and dictionary links, `int32` states), `Needle`, `Needles`, the limits of 4.11, `SettingsNeedles` (4.1 point 1: defaults are no needles), `Setting`, `Class` |
| `detect_*.go`, `ipv6.go` | needles (exact and folded), URL userinfo, query parameters, bot path, pairs and Bearer, PEM and OpenVPN blocks (discard mode), token shapes, WireGuard keys, e-mail, MAC (profile llm), addresses with hand-written IPv4/IPv6 parsers |
| `spans.go`, `engine.go` | spans, the overlap merge, the marker protection (idempotence), the MAC pseudonym table, the scan engine shared by `Scrub` and `Writer` |
| `scrubber.go`, `writer.go` | `BuildScrubber`, `With`, `Scrub` (pooled scratch, no allocation), `Writer` with `EndRecord` and `Close` |
| `live.go` | `Live` with the withheld state (`WithheldText`, `Ready`, `Rebuild`, one callback per entry with `too_many_needles` or `build_failed`) |
| `service.go` | `Service` (in-process scrub service): `SetSettings`, `Registrar(holder)` → `Register`, `Ready()`, `Open(profile, run, dst)` → `Session` |
| `argv.go`, `errtext.go`, `presence.go`, `hook.go`, `errors.go` | `CheckArgv` (5.7), `ErrText` (5.6), `State` (4.8), `Masker` (the runner's form), `*Error` with codes only |
| `redacttest/redacttest.go` | `NoLeak`, `Find`, `MinPart` (5.10; parts of a `host.Secrets` value from its random part only, O-F04-708) |

Product code 2,907 lines with comments, every function within 50 lines, every file within 500, nesting at most 3,
gocyclo at most 15 (checked with `tools/analyse.sh gofmt gocyclo cleancode nosec`; `vet`, `staticcheck`, `gosec` ran
on the tree before the last edits of the tests; the gate's run is in section 6). 45 `Test`/`Fuzz`/`Benchmark`
functions, 7 fuzz targets.

### 1.1 The API for the other packages (as built)

- `redact.BuildScrubber(profile, needles, opts...) (*Scrubber, error)`; `(*Scrubber).With(extra)`, `Scrub(dst, src)`,
  `RefusedName(name)`, `CheckArgv(tool, argv)`, `Profile()`. Option `WithArgvAllow(func(tool, key) bool)` (the
  `tools.json` allow-list of 4.9, default: none).
- `redact.NewWriter(dst, s)` → `Write`, `EndRecord`, `Close`.
- `redact.NewLive(profile, onWithheld func(reason string), opts...)` → `Rebuild(needles)`, `Ready()`, `Scrubber()`,
  `Scrub`, `RefusedName`, `CheckArgv`. `*Scrubber` and `*Live` satisfy C-03's `Scrubber{Scrub; RefusedName}` and B-6's
  `CheckArgv(tool platform.ToolID, argv []string) error` (compile-time assertions in `live_test.go`).
- `redact.Masker(s)` for `fakeexec.WithMasker` and the real runner until B-6; `redact.ErrText(err, s)`;
  `redact.State(key, value, weak)`; `redact.SettingsNeedles([]Setting)`; `redact.NewService(holders)`.
- `redacttest.NoLeak(t, output, planted, redacttest.MinPart)`.

## 2. Test ids and the tests that prove them

Each test below was made to fail once by the planted fault in the last column (one fault at a time, the file
restored after each run; script and its output in the scratchpad, `faults.py`, `faults.tsv`, `faults2.tsv`). Where a
first fault did not make the test fail, the test was strengthened and the fault planted again (marked "round 2").

| Test id | Test | Planted fault → how it failed |
| :--- | :--- | :--- |
| T-01 | `TestWriterEqualsScrub` (5 MB plus a 300 KiB line longer than the segment, profile llm, chunks 4096 and random up to 70,000; chunks 1 and 7 over the first 256 KiB) | `Writer.Write` sanitizes without holding an incomplete UTF-8 sequence → "chunks of 1: output differs from Scrub" |
| T-02 | `TestSecretKeysMasked` | the marker written with the span's length → "the output holds the value's length 27 (KF-0005)" |
| T-03 | `TestChatMarker` | the bot path masked as `secret` → "bot token not masked as chat: 1 markers" |
| T-04, T-05 | `TestCircuitAndDDNSMarkers` | kind `ddns` without folding → `MYHOME-Q7.duckdns.org` kept |
| T-06 | `TestUnregisteredAddressesKept` | private addresses treated as registered → "profile llm dropped the unregistered address #0" |
| T-07 | `TestMACPseudonyms` | the U/L bit ignored → the local address got a vendor-prefix form |
| T-07 (4.11 limit) | `TestMACOverflow` | limit ×4 → "[MAC-LOCAL-65537]" instead of `[MAC-OVERFLOW]` |
| T-08 (C-04a's part) | `TestServiceHolders`, `TestErrText`, `TestDaemonLines`, `TestURLTokens` | readiness check removed → "export before N-09 registered: <nil>"; others below |
| T-10 | `TestNoAllocations` (also reads the package's imports: no `regexp`) | the pooled scratch replaced by a new one → "Scrub: 2.0 allocations per run" |
| T-12 | `TestPresenceState` | the mark counted as set → "got {Set:true …}" |
| T-14 | `TestMixedTextEachMarker` | circuit marker changed → wrong text |
| T-16 (vectors per key; the `keys.json` half not built, 4) | `TestNameMatcherVectors` | anchoring removed (round 2: vectors `superuser`, `subdomain` added) → "superuser=: masked true, want false" |
| T-17 | `TestLLMSnapshot` | IPv6 groups of 4 hex digits refused → "registered value #1 kept" |
| T-18 | `TestRunTimeNeedles` | `With` drops the extra needles → leak at byte 26 |
| T-19 | `TestURLTokens`, `TestErrText` | `shortURL` returns the URL → the bot path in the `url.Error` text |
| T-20 | `TestURLTokens` | short names not checked in the query → `key=`/`sig=` kept |
| T-21 | `TestNoLeakMessageHoldsNoValue` (redacttest) | the message prints the value → "the failure message holds a part of the value" |
| T-23 | `TestInstallerLog` | run-time needles dropped by `Open` (round 2: the line no longer a `password:` pair) → leak at byte 7 |
| T-24 | `TestSelftestProfile` | `public_ip` kept in selftest → leak |
| T-27 (`CheckArgv` part) | `TestCheckArgv` | the personal check skipped → "personal: <nil>" |
| T-33 | `TestIdempotent` | marker protection off (round 2: a standalone marker and the needle `REDACTED`) → "not idempotent"; after gate run 2 (section 8) the rule "a marker beats a MAC pseudonym" off → "profile llm: not idempotent" |
| T-35 | `TestShortNames` | `key` added to the secret names → the error body's `"key"` masked |
| T-36 | `TestTokenShapes`, `TestBlocksDiscardMode` | the WireGuard last-character check off → "a 44-character token with a wrong last character was masked"; `EndRecord` not final (round 2) → the body after the `BEGIN` line leaked into the next record |
| T-37 | `TestNeedleVariants` (forms made by `encoding/json`, `strconv`, `html`, `encoding/xml`, `net/url`) | the `encoding/json` HTML variant removed → "variant json-html not masked whole" |
| T-38 | `TestNeedleLengthsAndFolding` | 3-byte boundary rule off → `Ulmer` masked |
| T-39 | `TestServiceHolders` | as T-08 |
| T-41 | `TestSystemLogView` | holders' sets left out of the session (round 2: a holder value no shape catches) → leak |
| T-43 | `TestLiveWithheldState` (and the interface assertions) | the old scrubber kept after a failed rebuild → "Ready while withheld" |
| T-44 (adapter half) | `TestRunnerMasker` (F-06a's `fakeexec` with `WithMasker`, from a `*Scrubber` and a `*Live`) | `Masker` passes the bytes through → leak at byte 41 |
| T-45 | `TestSettingsNeedlesSkipDefaults` | defaults not excluded → "needles [web.admin_username probe.targets …]" |
| T-47 | `TestProfileMatrix` | `tailnet` kept in support → "profile support, kind tailnet: masked false, want true" |
| T-48 | `TestDaemonLines` | quoted pair values not read → `psk="…"` leaked without the needle |
| 4.4 points 7, 8 | `TestEmailAndControls` | control characters other than DEL kept → "control characters left" |
| 4.11 needle limits | `TestNeedleLimits` | count limit ×4 → "err <nil>, want too_many_needles" |
| 5.3 point 5 (automaton) | `TestAutomatonFindsAll` | dictionary links off → "pattern "he" at 2: found false" |
| 5.12 (figure) | `TestAutomatonSizeAtLimits` | `MaxNeedleBytes` ×4 → 10,654 KiB, over the 8 MiB bound |
| FZ-01 | `FuzzScrub` | marker protection off → "not idempotent" |
| FZ-02 | `FuzzWriterChunks` | as T-01 → "chunks of 1 differ from Scrub" |
| FZ-04 | `FuzzMAC` | MAC detector off → "a device MAC is left in the output" |
| FZ-05 | `FuzzURL` | userinfo detector off → "the userinfo password is in the output" |
| FZ-07 | `FuzzScrubBytes` | invalid UTF-8 passed through → "output is not valid UTF-8" |
| (parsers) | `FuzzAddrParsers` (against `net/netip`) | as T-17 → mismatch on `2001:db8::1` |

Every fuzz target also ran 15 to 20 s on the PC before the gate without a finding.

## 3. Resource figures (5.12; PC amd64, shared and loaded, so lower bounds only)

- Automaton at the limits of 4.11 (1,024 random needles of 128 bytes, 128 KiB): 130,085 states, 130,084 edges,
  about 2.6 MiB (`int32` arrays, the same on 32-bit ARM). Within the brief's 4 MiB estimate; the 8 MiB bound is the
  test's. Not measured on the Pi 4.
- Throughput, `BenchmarkScrubLLM` (1 MiB of log-like text, profile llm, one core, `nice -n 10`, load average 12):
  1.26 MB/s. This is far below the 50 MB/s estimate; most of the time goes to the structural passes (pairs, shapes,
  folding), one pass each over every line. Not measured on the Pi 4 or under quiet load. A single combined lexer pass
  (5.3 point 1) is the obvious next step; recorded as request 7.3.
- No allocation in the steady state for `Scrub` (with room in `dst`) and `Writer.Write` (T-10).
- Binary size delta of `nmbd`: not measurable, `nmbd` does not import the package yet.

## 4. Not built in C-04a, and why

1. `ConfigText` (4.3, 5.4; T-09, T-11, FZ-03): C-01's `ini.Document` and schema are not on main. 
2. `spec/redact/names.json`, `markers.json`, `shapes.json`, `profiles.json`, `holders.json` (B-7) and
   `spec/vectors/redact/` (6.3): spec files are shared; the tables are Go functions in `names.go`, `kind.go`,
   `detect_shapes.go`, `profile.go` with the brief's content (request 7.1). T-47's half "profiles.json equals the
   table" therefore not built.
3. T-16's consistency rule over `keys.json`, T-02 over every `S` key of `keys.json`: `spec/config/keys.json` is not on
   main; T-02 uses the brief's named keys.
4. T-29 (B-3, the store's refusal of markers; `Markers()` is provided for it), T-40 (C-01's `Secret`), T-42 (C-03's
   `Logger` and `usbcopy`), T-27's pppd half (P-06), T-44's real-runner half (B-6), F-04c T-LOG-6 with this scrubber
   (C-03b): their other halves are missing on main.
5. The cross-process scrub service (B-9, B-10, B-12, B-14 b): a later step of C-04a, as section 11 says.
6. The event `secrets_needles_incomplete` after 5 minutes (4.7): the `Service` has no clock; the caller that owns the
   clock and the event writer reads `Ready()` (request 7.4). `secrets_scrubber_withheld` is a callback of `NewLive`
   with the reason code; the event itself is C-03's writer's (B-17 texts).
7. The `go vet` analyser for `ErrText` (5.6) and the compile-fail vector of T-40: tools are shared (request 7.2).

## 5. Where the code differs from the brief, and why

1. **Automaton form**: the brief's fallback form (sorted edge lists with binary search and a dense root row), not the
   double array. Figures in 3 are inside the brief's estimate.
2. **Folded automaton** runs over the whole text, ASCII folded byte by byte, not only from the first non-ASCII byte
   of a token (simpler; costs one more pass).
3. **Lines instead of a 4 KiB window.** The engine scans each line (up to 64 KiB, or 4 × (window + longest needle))
   as one region, so the Writer holds the current line, not 2 × 8 KiB. A longer line is cut: the region before the
   cut keeps a look-back of 4 KiB plus the longest needle, a match that crosses the cut moves the cut past it, and a
   match that reaches the region's end starts "tail" mode, which drops the rest of that token (fails closed). The
   kind `long` (a token over 4 KiB that starts like a secret form) is therefore not needed inside a line and is used
   only at such a cut. Output is the same for every split (T-01, FZ-02, FZ-07).
4. **Overlapping spans** are merged into their union and written as the winner (a discard block first, then a marker
   over a MAC pseudonym, then the longest, then the higher kind): no byte of either span leaves. The marker-first
   rule came from gate run 2 (section 8): a pair value over a MAC written as the pseudonym was read as a pair again.
5. **A raw needle with a line feed** cannot match across lines (lines are the regions); its escaped variants can.
6. **A masked IPv6 address inside a registered prefix is masked whole**, identifier included (4.6 says "the interface
   identifier follows 4.5 or stays"); masking more is the safe side.
7. **Names:** `.` is read as `_` like `-`, so `x.user` is personal too (masks more). A secret name matches as a
   substring as in Python, so flags such as `password_set=true` lose their value in free text (Python's pattern does
   the same; the API's `_set` flags are not free text).
8. **Header-like lines:** a line that starts with `Name:` where the name is secret, personal or one of the short
   names is masked to the end of the line; an unquoted cookie value too (so `Cookie: a=1; b=2` leaves nothing).
9. **E-mail inside a URL authority** (`scheme://user:pass@host`) is not taken as an e-mail address; rule 2 masks the
   userinfo and the host stays.
10. **Carriage return** becomes U+FFFD as every control character other than tab and line feed (4.4 point 8 read
    literally): CRLF text keeps a visible U+FFFD before each line feed.
11. **"A holder may set only its own set"** in-process: `Service.Registrar(holder)` hands out one handle per holder
    of the list, once; `Register` on it replaces that holder's set. `Open` builds one scrubber per session.
12. **`State(key, value, weak)`** takes the weak check as a function until `weak-values.json` and the key minimums are
    on main; `ErrText` and `Masker` take any `Scrubbing` (`*Scrubber` or `*Live`).
13. **MAC needles** change nothing outside llm (MACs are kept there) and in llm every unicast device MAC gets its
    pseudonym whether registered or not (4.5).
14. **`NoLeak`** compares the folding kinds without ASCII case, the exact kinds byte for byte; for a value that is
    not a `host.Secrets` token, parts are taken from the whole value, so such a planted value must share no 4-byte
    run with the vocabulary of the output (5.10); tests check address values whole (`minPart` 0).
15. **T-01** runs profile llm only at 5 MB, chunks of 1 and 7 over 256 KiB (time under QEMU arm); the other profiles'
    split property is FZ-02 and FZ-07's.

## 6. Open point 9.6 a) (needle limits with N-13's and N-14's key sets)

Not settled here: the limits stay at the brief's 1,024 needles and 128 KiB, every variant counted (4.11). Figure for
the decision: the automaton at those limits is about 2.6 MiB (3). The brief's proposal (holders' key material
registered raw only, a separate count for the holders' needles) needs the orchestrator's answer and N-13's and N-14's
limits; the `Registrar` is where a raw-only rule would go (request 7.5).

## 7. Requests to the orchestrator

1. B-7: add `spec/redact/{names,markers,shapes,profiles,holders}.json` and `spec/vectors/redact/` from the Go tables
   (or let C-04 write them); then a generator or a test that ties the Go tables to the files.
2. A `go vet` analyser in `tools/` that forbids `err.Error()` in log calls of outside call errors (5.6).
3. Throughput: a follow-up for one combined lexer pass, measured on the Pi 4 (5.12).
4. Who writes `secrets_needles_incomplete` (the `Service` has no clock); B-17's texts for C-04's events.
5. 9.6 a): the decision on raw-only holder keys and the limits.
6. B-13: `privscan` to know RFC 7042's documentation MAC block; until then the tests build those values at run
   time.
7. See section 8: the base's `WORK_STATUS.md` hits.

## 8. The gate (`NMB_GATE_JOBS=1 GOMAXPROCS=2 nice -n 10 tools/gate.sh`, on the committed tree each time)

| Run | Commit | Exit | Failed entries (everything else ok) | Cause and fix |
| :--- | :--- | :--- | :--- | :--- |
| 1 | `4126267` | 1 | `analyse:gosec` (G115 in `ipv6_test.go`), `test:A` (`TestNoAllocations` under `-race`), `scan:tree` (6 hits), `selftest:clean` (the same gosec finding in its copy) | `#nosec G115` with its reason; T-10's `Scrub` count not checked under the race detector, where `sync.Pool` drops items on purpose (`race_test.go`/`norace_test.go`); test literals the scan reads as personal data (a token in the benchmark, a public IPv6 seed, an e-mail seed outside the reserved domains) built otherwise, and two table names (`secretNameTable` matched the scan's assignment rule) renamed; fix commit `d8f289d` |
| 2 | `d8f289d` | 1 | `fuzz:internal/redact.FuzzScrub` (not idempotent on `000000000token.` followed by a MAC), `scan:tree` (the new crasher file holds a MAC), `selftest:clean`, `selftest:offlinevar` (their test runs read the crasher file as a seed and failed) | a real fault: section 5 point 4; crasher file removed, its input made a seed of `FuzzScrub` and a line of `TestIdempotent`; fix commit `50bd037` |
| 3 | `50bd037` | 1 | `scan:tree`, `selftest:clean` (its scan case) | two hits in `WORK_STATUS.md` line 110 (a resolver's IPv4 and IPv6 address) at the branch base `19765bd` (the orchestrator's file; main at `50114fc` no longer has the line), and one in `stream_test.go:173`, the seed written in run 2's fix with a whole MAC literal |

Run 3 is the last run the task allows. After it, the seed literal of `stream_test.go:173` was rebuilt from parts
(`strings.Repeat`) in the final commit, which also holds these notes; that commit was not gated as a whole: only
`go test ./internal/redact/ -run 'FuzzScrub$|TestIdempotent'` (ok) and `tools/scan.sh tree` (2 hits, both in
`WORK_STATUS.md` of the base) ran on it.

What ran where in run 3 (all steps of the gate ran; the summary is `build/gate/20261119T013443Z-gate-840398/summary.tsv`
in the worktree, not committed): prepare, deps, the build matrix (amd64, arm64, arm v7, mips, mipsle; stripped sizes of
`nmbd` unchanged from main, 1,630,368 bytes amd64, since `nmbd` does not import the package), every analyser, the
tests A (amd64, race, 506 s), B (amd64, shuffled, other zone, 93 s), C and D (arm64 under QEMU user mode, 631 s and
532 s), E and F (arm v7 under QEMU user mode, 584 s and 529 s), G (mips and mipsle compiled, not run), every fuzz
target 30 s (the seven of this package included), the register check and its test, the scans of the tree and of
`dist/`, the gate self-test. Never run: tests on mips and mipsle (compiled only), anything on the Pi 4 or in a QEMU
system guest (no guest was started, so `~/nmb-work/qemu.lock` was not taken), the history scan (before a push only),
clock shifting (the gate's own list).

Request 7.7: the base's `WORK_STATUS.md` line 110 fails `scan:tree` for every package branched from `19765bd`; a
rebase of `pkg/C-04a` onto current main (the orchestrator's decision) removes it.

## 9. Review round 1

### 9.1 Blocking findings

| Finding | Cause | Fix | Test | Plant (result) |
|---|---|---|---|---|
| `chat_ids` not a personal name (brief 9.6 point 5; Python PERSONAL_KEY_RE has it) | `personalNames()` was copied without `chat_ids`; the name test looped over the same list, so it could not see the gap | `chat_ids` added to `personalNames()` in `internal/redact/names.go` | `TestPersonalNamesMatchPython` (rules_test.go): Python's 19 names written out independently, each refused bare and as `telegram_<name>`, and `<name>=123456789,987654321` masked in the support profile | `chat_ids` removed from names.go via `go test -overlay`: FAIL |
| T-37 cannot fail when the xmlText variant is removed | the T-37 value had no tab/CR/LF, so the xml vector equalled the html one; percent-all upper/lower and query-lower had no vector at all | test only: value now holds `\t \r : = + /`; vectors added for `percent-all-upper`, `percent-all-lower`, `query-lower`; `TestNeedleVariantsDistinct` fails if two variants give the same vector; `TestNeedleVariantsNewline` covers `\n` (`&#xA;`, JSON `\n`) in every form that escapes it | `TestNeedleVariants`, `TestNeedleVariantsDistinct`, `TestNeedleVariantsNewline` (needles_test.go) | each of `xmlText`, `percentAll upper`, `percentAll lower`, `lowerPercent(QueryEscape)` removed from variants.go: FAIL in every case |

A raw line feed inside a needle value is not masked, because the line feed ends the record (the
same holds for html.EscapeString, which leaves `\n` alone). This is the behaviour the brief's
record model gives. It is recorded as open item 9.2 g for the orchestrator, not changed here.

### 9.2 Minors (open items unless noted)

- a) Test ids not built (T-09, T-11, FZ-03, T-16 keys.json half, T-29, T-40, T-42, T-27 pppd half, T-44 real-runner half, T-47 profiles.json half): see section 4; open for C-04a. T-22 belongs to the keep, not C-04a: request to the orchestrator to move it in the brief's section 11.
- b) 9.6 a) needle limits: still open, request 7.5.
- c) Throughput on the Pi 4: open, request 7.3.
- d) Owner of `secrets_needles_incomplete`: open, request 7.4.
- e) errtext.go:30-32: a wrapped `*url.Error` whose URL `%q` escapes is not rebuilt, so the cause text is lost (no leak). Open; planned fix: rebuild every `*url.Error` found with `errors.As`.
- f) errtext.go:41: a URL that url.Parse rejects becomes only the marker (fail closed). Noted for log readers.
- g) Raw `\n` inside a needle value (see 9.1). Open.
- h) Engine fail-closed tail (`e.tail = !done`) and the `longest` window have no test that fails under a mutant. Open.
- i) detect_wg.go:52 `peer` label unpinned (mutant masks more). Open.
- j) url_fuzz_test.go: zero `testing.T` replaced by `BuildScrubber` + `f.Fatal`. Fixed (trivial).
- k) FZ-05 `checkQueryValues` compares against `QueryEscape(v)`; should check the raw value after `name=`. Open.
- l) staticcheck/gosec in ~/go/bin fail to load packages with this toolchain: request to the orchestrator to confirm tools/analyse.sh uses rebuilt analysers.

### 9.3 Gate after fix round 1 (`NMB_GATE_JOBS=1 GOMAXPROCS=2 nice -n 10 tools/gate.sh` on cf76ce9)

Exit 1, one run (summary: build/gate/20261119T033751Z-gate-1068798/summary.tsv). Every entry ok
(build matrix 5 targets, analysers incl. staticcheck and gosec, tests A-G with QEMU user mode
arm64/armv7, all fuzz targets 30 s, register, scan:dist, selftests) except `scan:tree`, and
through it `selftest:clean` and the script line: privscan reports 2 hits, both in
`WORK_STATUS.md:110` (one ipv4-like and one ipv6-like value). That file is the orchestrator's and
is not changed by C-04a, so a re-run would give the same result and was not made. Request 7.6:
the orchestrator rewrites WORK_STATUS.md line 110 without the address-like values (or reserved
ones) and re-runs the gate.

## 10. Review round 2

| Finding | Cause | Fix | Test | Plant (fails with it) |
|---|---|---|---|---|
| B1 rule 4 (bot path) untested on its own | every bot vector had the canonical shape rule 6 also catches | none needed in code | `TestBotPathControlsPadding` vector `bot1234567:AAzzQQxxWWccEE` (no rule-6 shape) | `findBotPath` guard -> `if true {`: FAIL |
| B2 secret inside a marker lookalike left in clear | `isMarkerText` checked only the prefixes `REDACTED_` / `MAC-` | `spans.go` `isMarkerText` accepts only the exact 4.2 markers, `[MAC-OVERFLOW]`, `[MAC-NN]`, `[MAC-LOCAL-NN]`, `xx:xx:xx:[MAC-NN]`, `[xx:xx:xx:MAC-NN]` (lower-case hex vendor, two digits or more) | `TestMarkerLookalikes` (5 lookalikes leak-checked with `NoLeak`, 6 real forms kept unchanged; T-33/FZ-01 case) | HEAD `spans.go`: FAIL |
| B3 DEL and C1 replacement untested | `TestEmailAndControls` checked only NUL, CR, ESC | none needed in code | `TestBotPathControlsPadding` vector `a\u009b31mb\x7fc\u0085d` -> U+FFFD each | `isC1` -> `false`: FAIL; DEL dropped from `isControl`: FAIL |
| minor: '=' as query value end | no padded vector; `token=` is also caught by the key=value rule, so the plant hid there | none in code | vector `?x=1&sig=QUJD=xy&b=2` | `'='` added to `queryValueEnd`: FAIL |

The other minors stay open as listed by the reviewer: the EndRecord discard mutant (equivalent), test ids waiting on C-01/C-03/B-3 (section 4), open point 9.6 a) (section 6, orchestrator/owner), Writer cap on a single giant line (read, not proven; open), stale `~/go/bin` analysers (environment, not the package), T-10 under -race (by design).

Gate, round 2: `NMB_GATE_JOBS=1 GOMAXPROCS=2 nice -n 10 tools/gate.sh`, run 20261119T045944Z-gate-1212446, started on the working tree with these changes (before this commit). It got through prepare, deps, the build matrix and analyse with every step at 0. It was still in the test stages when this step had to end, so it has no exit code and the round is NOT gated. It needs one more full run on this commit.

## 11. Fix package C-04b-1 (2026-11-20, branch `pkg/C-04b-1` from main `f8d9099`)

### 11.1 The gate's finding: `FuzzScrub` "not idempotent" (input `c7e711cbb4996de0`)

Input: a MAC directly followed by the planted secret needle, profile llm. First pass: the MAC detector's boundary
check (`detect_mac.go` `bounded`) saw the needle's first letter after the MAC, took the MAC for part of a longer word
and kept it; the needle became `[REDACTED_SECRET]`. Second pass: the byte after the MAC was `[`, so the MAC was a MAC
and got its pseudonym. So rule 1 (needle) changed the context of the MAC rule of 4.5; the first output held a device
MAC in clear. The same fault existed for every detector that looks at the byte beside its match or anchors a name; with
the old code the new test also showed, in every profile: a token shape right after a needle kept, an anchored personal
name after a needle (`<needle>user=…`) kept, and the tail of a `password=` value after a needle that holds a space
kept.

**Replaced in the fix round (11.4): the stand-in text and `edgesMatter` described in the next two paragraphs no
longer exist.** What was built first: (`rescan.go`, `engine.go` `find`/`detect`) after the first detection the region is read again as a second Scrub
would read it: a copy in which every span found so far stands as its marker does (`[`, filler, `]`; a universal MAC's
and an EUI-64 address's pseudonym start with address text, so their first byte stays). What the detectors find there
and is not already covered is added and merged; repeated up to 4 rounds (`maxRescan`). A region is read again only
when a span touches a byte that can belong to another match (`edgesMatter`: not white space, not a separator of the
lexer, not a plain `=` or single `:`), so ordinary log lines cost nothing more. Spans are only added: nothing the
first detection masks is kept. The copy is pooled memory (T-10 holds).

Limits, open: a chain of more than 4 matches of which each is uncovered only by the one before is not followed to
its end (bounds the cost of one region); the stand-in cannot say `[MAC-OVERFLOW]` in advance.

| Test | Plant (rescan loop off, `go test -overlay`) |
| :--- | :--- |
| `TestIdempotentBesideSpan` (9 cases × 4 profiles: idempotent, the neighbour gone after the first pass in llm, `NoLeak`, any split equal) | FAIL: 6 of 9 cases (MAC colon, local, dotted, EUI-64 before a needle; shape after a needle; pair value around a needle with a space). This row said 7 of 9; the independent check counted 6: "MAC before a token shape", "personal pair after a needle" and "bot token after a needle" passed with the plant. They are replaced in 11.5 |
| `FuzzScrub` seeds: `f.Add` (the finding, built from parts) and `testdata/fuzz/FuzzScrub/c04b1-mac-before-needle` (the same case with a locally administered MAC, which `privscan` allows) | FAIL: both, and the saved raw input |

### 11.2 Second finding, from the 5-minute run: `FuzzURL` (input `34e0f9a0a5aea165`, `?token!=0000`)

Not an idempotence fault and older than this package (fails on main): `findQuery` read a parameter name of name
characters only, so `token!=` or `user[token]=` was no name and the value stayed. The name now runs to the `=`
(`queryNameEnd`, bounded by `maxName`+1). Every name read before is read the same (wrong for names of 129 bytes and
more, and a name could hold a marker: both corrected in 11.4 D, where `queryNameEnd` is gone). Test `TestQueryNameWithOtherBytes`
(fails with the old `detect_url.go`), the seed file is committed.

### 11.3 Figures

`BenchmarkScrubLLM` (PC, `GOMAXPROCS=2`, `nice`, 3-5 iterations, loaded machine, so rough): 8.7 MB/s before, 11.3 MB/s
after (no region of the benchmark text is read again; the difference is noise). With rescan on every region that has
a span (before `edgesMatter` was added) it was 4.1 MB/s.

### 11.4 Fix round after the independent check (2026-11-20, commit `b82e6d6` on `7ff651d`)

The check of 11.1-11.3 failed. Its two root causes: the stand-in text of 11.1 guessed what a second Scrub would read
and guessed wrong (a filler letter is a word character, the real marker's text is a name; `[MAC-OVERFLOW]` and the
rewritten form of a dashed MAC were not foreseen), and `edgesMatter` guessed which bytes beside a match no rule looks
at and guessed wrong (`:`, `=`, `)` and the other separators). Both guesses are gone; `rescan.go` of 11.1 is
replaced. Direction given by the orchestrator (points A-E); it worked as given.

**A. The first output is a fixed point (`rescan.go` `settle`).** A region in which the first detection found
something is written out exactly as it will be emitted (`render`: same markers, same MAC numbers), and `detect`, the
one function every pass uses, runs over that real text. What it finds is moved back to offsets of the region
(`toRegion`: an offset inside the written form of a span moves out to that span's bound), merged, and the region is
rendered and read again, until a pass finds nothing. That last pass is the same computation a later Scrub of the
output does on that line, so the later Scrub finds nothing either. Every pass that finds something masks at least
one more clear byte, joins two spans or turns a pseudonym into a marker, so the loop ends by itself; `maxRounds` = 8
bounds the cost. When the bound is reached the whole region becomes one `[REDACTED_SECRET]` (`giveUp`; the line feed
stays, an open block stays open): no text is emitted that a further pass would still mask, for a chain of any
length. In the check's matrix and random runs no input needs more than 3 passes and none reaches `giveUp`.

**B. Markers are opaque (`opaque.go`).** *Corrected in 11.6: the vendor prefix is no part of a unit (finding 1 of the
second check), and a name that holds a unit is judged on its own text (finding 2). The two sentences on them below
describe `0f65103`, not the code.* The structural rules (2-7 of 4.4, MAC, addresses) do not read the text
itself but a view of it in which every byte of a unit is the control byte 0x1f. Sanitized text holds no control
byte, no needle does, and it is in no character class of any rule, so marker text is never a name or part of one,
never a delimiter, a token shape, an address or a word character; a value that runs to white space still runs
through it, so masking never stops at a marker. A unit is: a marker of 4.2; `[MAC-n]`, `[MAC-LOCAL-n]`,
`[MAC-OVERFLOW]`, `[xx:xx:xx:MAC-n]`; and `xx:xx:xx:[MAC-n]` **as one piece**, vendor prefix included (when no word
character stands before the prefix, which is where the MAC rule writes it). That is the decision for the pseudonym:
the prefix that `appendMAC` writes with colons is part of the pseudonym, so `token.00-00-…` → `token.00:00:5e:[MAC-01]`
holds no `name:` pair. A quoted name or a query parameter name that holds a unit is not a name (`quotedName`,
`endsQueryName`). The needles still match the text itself (a registered value must never pass because of a
bracket); `dropProtected` drops a match that lies inside one marker, as before. A needle that the written form of a
pseudonym creates (needle `00:00:5e`, input a dashed MAC) is found in the rendered text and masks the whole address.
The IPv6 prefix before `[xx:xx:xx:MAC-n]` is ordinary text; if a later pass matches it, the whole address becomes a
marker.

**C. No edge heuristic.** A region without a match is read once, as on `f8d9099` (plus one search for `[`). A
region with a match is read at least twice. Nothing decides from the bytes beside a span whether the second read can
be skipped, so there is no per-rule look-around list to keep true.

**D. Query names (`detect_url.go` `findQuery`).** *Corrected in 11.6: a marker no longer ends a name.* One pass over the region with one state (the earliest start of a
name still open): a name starts after `&` or after the first `?` since the last end, runs to the `=`, and ends
without a match at white space, `"`, `'`, `<`, `>`, `#` or a marker. The earliest start holds every later one, so it
decides for the substring names and for "longer than 128 bytes: secret" (as on `f8d9099`; `aa82f34` had lost that for
names of 129 bytes and more); a short name (`key`, `sig`, …) is the whole name after the nearest `?` or `&`. No scan
per `?`: a line of `?` costs what it cost on `f8d9099`. **Reading through `/` is kept**: `path/a?b/c/token/d=v` is
masked. net/url reads everything from the first `?` to the `=` as the name, and FZ-05 compares with net/url; a path
with a `?` and a secret word before a `=` is masked more than needed, which is the safe side.

**E.** `findUserinfo` accepts a scheme that ends in a letter, a digit, `+`, `-` or `.` (RFC 3986 3.1).

**Also changed, found while proving A:**

- *The line around a block (`engine.go` `holdBack`, `scanHeld`).* *The rule for a line that cannot be held is in
  11.6 (finding 4).* The text after a block's END line stands on the
  output line of the BEGIN line, but was scrubbed with the END line as its context: `token=<block>value77` gave
  `token=[REDACTED_SECRET]value77`, and a second pass masked `value77` (also on `f8d9099`). Now the text before the
  block and the block's marker are held (not written) until the block ends, and scrubbed together with the text after
  the END line as one region. So the Writer holds back, besides the current line, the start of the line a block
  begins on (at most one segment), until the END line, `EndRecord` or `Close`.
- *Block label.* A span keeps its label as offsets, not as a slice of a buffer the next pass writes over, and
  `toRegion` maps them back, so a block found only after a needle in its label was masked (the label was longer than
  64 bytes before) is still ended by the END line of the input.
- *MAC numbers* follow the order in the text also when a MAC is found in a later pass, and a pseudonym that a later
  pass masks uses no number (`settle` takes the numbers of `render` back each round).

**Where the output differs from `f8d9099` on purpose** *(the second difference, the vendor prefix, was a fault and is
gone, and the first is narrowed to the name that is secret by the marker's letters alone: 11.6)* (all on input that already holds a marker or pseudonym, which
our own output is): a marker in a name position no longer makes the name secret (`"[REDACTED_SECRET]":"0000"` keeps
`0000`; that was the non-idempotence of finding 5); the vendor prefix of `xx:xx:xx:[MAC-n]` is no longer read as part
of a token, an address or a name before or after it. Everywhere else masking is a superset: over the check's corpus
(1,882 inputs), pair matrix and 60,000 random compositions no byte is "masked before, clear now" and none is "marker
before, pseudonym now" (11.5).

**Limits that remain (open):**

1. *Throughput.* Text with a match on every line is scrubbed about twice as slowly as on `f8d9099` (11.5). This is
   the price of C. A sound way to skip the second read needs a proof per rule of what it reads beside a span; the
   single lexer pass of request 7.3 would lower the cost of every pass.
2. *Lines longer than the segment (64 KiB)* (*the block cases are closed in 11.6, finding 4; what remains is listed
   there*) are cut; the passes of `settle` read the context before a cut as input
   text, and a later Scrub cuts the shorter output elsewhere, so the fixed point is not guaranteed there (the check's
   long-line set, 3,960 split checks over 792 inputs: equal for every split, idempotent for all). The same holds for
   a line whose output grows over the segment, for text after an END line that is longer than a segment, and for a
   block that starts on a cut region (it is not held).
3. *`giveUp`* loses the whole line (safe side). It needs a chain of 8 or more matches of which each is uncovered
   only by the one after it; 7 are followed (`TestChainOverTheBound`).
4. *Two records* that the caller ends with `EndRecord` without a line feed between them stand on one output line;
   each record is a fixed point for itself only.
5. A raw needle with a line feed, and 5.5 of this file, as before.

`spec/` holds nothing for this package yet (names and markers are tables in the code until B-7 is merged), so no
vector changed.

### 11.5 Proof of the fix round

**Tests** (each failed once before the fix; plants are files given to `go test -overlay`, script `plants.sh` and its
logs in the scratchpad `c04b1-fix/plant/`):

| Finding of the check | Test | Fails with |
| :--- | :--- | :--- |
| 1 marker in a query name (`?ACTED=0000`, `?<shape>=0000`, `&a://b@c=d`, `…?<needle>=value77`, `?token(zq xw)=value77`; since 11.6 the last one masks `value77`, the name's own text holds `token`) | `TestFixedPointFindings` cases "query name …" (idempotent in 4 profiles, any split, the exact output in llm), `TestMarkersAreOpaque` | the code of `7ff651d`: all 5; markers not opaque (`viewOf` returns the text): all 5 |
| 2 a rule looks past `:` (`2001:db8::1:<shape>`, `<MAC>:a@example.com`, `<MAC>:<shape>`) | `TestFixedPointFindings` 3 cases; `TestIdempotentBesideSpan` "MAC, ':', token shape" | `7ff651d`: all; `settle` off: all |
| 3 a value runs through `)` and `=` (`(user=x password=zq xw)`, `password=zq xw)tail`, `Bearer zq xw)tail`, `token=a"token":"b c"d`) | `TestFixedPointFindings` 4 cases | `7ff651d`: all; `settle` off: all |
| 4 FuzzURL `916cefadba512673` (`A+://:0000@0`) | `TestUserinfoSchemeCharacters`; `FuzzURL` seed `f.Add` and `testdata/fuzz/FuzzURL/c04b1-scheme-plus` | the old scheme check: all three |
| 5 marker as a quoted name; pseudonym as a pair (`"ACTED":"0000"`, `{"<needle>": "plainvalue"}`, `token.<dashed MAC>`, `token-<dotted MAC>`; since 11.6 the last two give `token.[REDACTED_SECRET]`) | `TestFixedPointFindings` 5 cases (the locally administered one is a control: it never failed), `TestMarkersAreOpaque` | `7ff651d`: 4 of 5; markers not opaque: the same 4 |
| 6 a chain of six bot tokens | `TestFixedPointFindings` 2 cases; `TestChainOverTheBound` (12 in a row: the line is masked whole; 7: followed) | `7ff651d`: all; `settle` off: all |
| 7 filler letter as a word (`ssh-rsa AAAA…/<MAC>`), `[MAC-OVERFLOW]`, label slice | `TestFixedPointFindings` 2 cases; `TestBlockLabelAfterSettle`; `TestNeedleInsidePseudonym`; `TestMACNumbersAfterSettle`. `[MAC-OVERFLOW]`: the check's `TestVOverflow` in the harness only (65,536 MACs then 7,956 lines: 0 not idempotent), not a committed test | `7ff651d`: all |
| 8 three cases of `TestIdempotentBesideSpan` proved nothing | replaced: "MAC, ':', token shape", "personal pair after a needle" (the needle now holds no secret word, so the name is judged alone), "bot token before a needle" | `settle` off: **9 of 9** cases fail (11.1 claimed 7 of 9 for the old plant; the check counted 6) |
| 9 throughput of `?` lines | no test (a time bound would be flaky on this PC); table below. `TestQueryNameBounds` proves the names read | `detect_url.go` of `7ff651d`: `TestQueryNameBounds` fails (names over 128 bytes) |
| block and the text after END (found in this round) | `TestTextAfterBlockIsSettled`, `TestHeldLineEndsWithTheRecord` | `holdBack` off: both |

Fuzz seeds: `fixRoundSeeds` in `stream_test.go` (14 inputs of the check, for FZ-01, FZ-02 and FZ-07); with the code of
`7ff651d` 11 of them fail in `FuzzScrub`.

**The check's harness, run again** (the check's `zz_*_test.go` against this tree, `f8d9099` as package `redactold`;
scratchpad `c04b1-fix/`):

| Run | Inputs | Result |
| :--- | :--- | :--- |
| `TestVPairs`: 39 atoms × 39 × 34 separators, bare and between words, 4 profiles; Writer splits of 1, 2, 3, 5, 64 in llm | 103,428 | 0 not idempotent, 0 weaker than `f8d9099`, 0 split differences (the check on `7ff651d`: 788 failures in 70 atom pairs) |
| `TestVRandom`: 2-6 atoms with random separators, seed 7/11, `VN=60000` | 60,000 | 0 / 0 / 0 |
| `TestVCorpus`: the check's fuzz corpus and `testdata/fuzz` | 1,882 | 0 / 0 |
| own addition: random compositions that also hold markers, pseudonyms, marker fragments, line feeds and block lines | 150,000 | 0 not idempotent, 0 split differences; 137 "weaker" reports, all of the class "vendor prefix of a pseudonym in the input" named in 11.4 |
| `TestVLongLineSplits` | 792 lines over 64 KiB, 3,960 split checks | 0 differing, 0 not idempotent |
| `TestVOverflow` (65,536 MACs, then 7,956 lines) | | 0 not idempotent |
| passes of `settle`, counted over the runs above without the long-line one | 3,136,685 regions with a match | 96.4 % settle with one more pass, 3.6 % with two, 415 regions (0.01 %) with three; `giveUp` 0 times |

Committed as a normal test: `TestFixedPointMatrix`, the same 39 atoms and 34 separators. Cut against the check's
matrix: no comparison with the old code (it needs the old package), no "between words" variant, the whole set only in
profile llm and every third separator in the other three (106,470 inputs instead of 103,428 in each of 4 profiles), the split
check on every seventh input. 5 s on the PC, inside the 3-7 minutes the package takes under QEMU.

**Throughput**, the check's table again (`TestVThroughput`: profile llm, best of 3, `GOMAXPROCS=2`, `nice`, load
average 5 from other work, so the ratio is the figure, not the MB/s; old = `f8d9099`):

| Input | old MB/s | new MB/s | time new/old |
| :--- | ---: | ---: | ---: |
| ordinary bundle text 1MB (1,048,576 B) | 6.41 | 3.19 | 2.01 |
| edge matters, nothing new: 'a.needle.b ' lines of 200B, 1MB (1,025,000 B) | 8.64 | 4.26 | 2.03 |
| edge matters, one 60KB line of 'a.needle.b ' (60,001 B) | 12.85 | 5.58 | 2.30 |
| MAC+needle each line (1 new round), 1MB (1,008,000 B) | 6.94 | 2.08 | 3.33 |
| chain of 4 bots+needle per line (4 rounds), 1MB (970,000 B) | 8.96 | 1.75 | 5.12 |
| chains of 4 bots+needle in one 60KB line (60,001 B) | 9.53 | 2.28 | 4.18 |
| one 60KB line of '?' (60,001 B) | 17.57 | 17.35 | 1.01 |
| 1MB of '?' in 60KB lines (1,020,017 B) | 12.97 | 11.92 | 1.09 |
| one 60KB line of '?a' (60,001 B) | 6.68 | 4.16 | 1.60 |
| 60KB line '&x!' units (60,001 B) | 18.00 | 17.15 | 1.05 |
| 60KB line of '?' + needle + '=' (60,001 B) | 3.52 | 2.09 | 1.68 |
| 60KB line of ':' + MAC units (60,001 B) | 4.00 | 5.69 | 0.70 |
| 60KB line needle only (60,001 B) | 9.24 | 5.36 | 1.72 |
| 60KB line needle+'.' (60,001 B) | 11.70 | 3.73 | 3.14 |
| single 4MB line of 'a.needle.b ' (4,194,304 B) | 7.10 | 2.96 | 2.40 |

Reading: a line without a match costs what it cost (the `?` and `&x!` lines of finding 9: 13× slower on `7ff651d`, now
1.0-1.1). A line with matches costs one more pass per round: about 2× for ordinary text, 3× where a second round
finds something, 4-5× for the chains. The lines `?a` and `:`+MAC moved between 0.6 and 1.6 from run to run (noise of
the loaded PC); an earlier run of the same table on the same code gave 2.4 for ordinary text.
`BenchmarkScrubLLM`: 2.9 MB/s in this round's one run (under the CPU profiler and other load; 8.7-11.3 in 11.3).

**Runs** (PC amd64 unless said; `GOMAXPROCS=2 nice -n 10`):

- `go test ./internal/redact/...`: ok (25 s); with `-race`: ok (120 s).
- QEMU user mode, the package's test binary, `-test.count=1`: arm64 ok (380 s), arm v7 ok (434 s), mips softfloat
  ok (191 s); run while the fuzz run below was going, so the times are upper bounds.
- `NMB_FUZZTIME=5m tools/fuzz.sh nmb/internal/redact`, one target at a time: all 6 ok (`FuzzAddrParsers` 283 s, `FuzzMAC` 276 s, `FuzzScrub` 280 s, `FuzzWriterChunks` 276 s, `FuzzScrubBytes` 278 s, `FuzzURL` 273 s), no new input.
- `tools/analyse.sh gofmt vet staticcheck gocyclo cleancode hermeticcheck` and `tools/scan.sh tree`: ok.
- The gate was run once after this text was committed; its result is in the hand-over message.

### 11.6 Second fix round, after the second independent check (2026-11-20, commits `cd26a69` and `c8c6bb9` on `0f65103`)

The second check failed without a blocker. This round is narrow: findings 1-6 and 11 are changed, 7-10 are recorded.

**The rule (orchestrator's decision).** On any input, also one that already holds text that looks like a marker or
a pseudonym and that this package did not write, the output never leaves clear a byte that `f8d9099` masks. One
exception: a value whose name is secret only by the letters inside a genuine marker (`"[REDACTED_SECRET]":"0000"`:
the word "secret" is the marker's). *Wording tightened in round 6 (11.9):* the exception is the whole name
read without its markers (its own text, and its text after the last marker) not being a secret name, while
`f8d9099`, which read the marker's letters as the name's, calls it secret: `"[REDACTED_SECRET]":"v"`,
`"word [REDACTED_SECRET]sig":"v"` (`sig`, `key`, `auth`, `pass`, `pwd` are secret only in a query or on a
header-like line, 4.1 point 2, never in the pairs rule). A name whose own text, or its text after the marker,
is secret is masked as `f8d9099` masks it (`"word [REDACTED_SECRET]password":"v"`). Opacity may keep marker text from creating a match; it never hides other text
from a rule. Where the two sides conflict the output is masked more, and `settle` makes that a fixed point.

**1. The vendor prefix is text (`opaque.go`).** A unit is the bracketed marker and nothing else; `unitStart` is gone.
`hh:hh:hh:` before `[MAC-n]` is read by every rule, so a forged tail `…:[MAC-01]` hides nothing:
`client 00:00:5e:00:53:01:[MAC-01]` gives `client 00:00:5e:[MAC-01]:[MAC-01]`, the registered IPv4 address, the
e-mail address, the IPv6 address and the token shape of the check's five inputs are masked as on `f8d9099`. The case
the unit was built for: `token.<dashed MAC>` is written as `token.00:00:5e:[MAC-01]` in the first pass of `settle`,
the next pass reads `token.00:` as a secret name with a value, and the line settles on `token.[REDACTED_SECRET]`
(the value's span lies in the written pseudonym, so `toRegion` takes the whole address); the pass after that finds
nothing. It is a fixed point and equals the Writer for every split (`TestPseudonymAfterSecretNameSettles`,
`TestFixedPointFindings`).
No rule treats the prefix specially. The MAC rule reads the view; since the view now differs from the text only
inside brackets, where no MAC can start, end or be bounded, reading the text instead gives the same result for every
input (the check's plant m02 is an equivalent change now; the behaviour is pinned by `TestVendorPrefixIsText`).

**2. A name is judged on its own text (`names.go` `ownText`, `classify`; `detect_pairs.go` `pairAt`, `pair.class`;
`detect_url.go` `secretParam`).** The bytes of markers are left out of a name and the rest is given to the matcher:
`"password[MAC-01]"`, `"[MAC-01]password"`, `"pass[MAC-01]word"`, `password[MAC-01]=`, `?pass[MAC-01]word=` mask
their value. This holds for quoted names, for `name=value` and `name: value` (the name now runs back through
markers) and for query parameter names (a marker no longer ends one). Three details, each on the masking side:
a name that held a marker is never one of the exempt whole names (`"share_wifi_password[MAC-01]"` is secret, as on
`f8d9099`); where the own text is plain, the text after the last marker is judged too, because it alone can be an
anchored personal name (`a1[MAC-OVERFLOW]user=`: `a1user` is none, `user` is one; `f8d9099` read `user`); a quoted
name longer than 128 bytes with its markers is secret, as on `f8d9099`. For `name=value` and query names, which
`f8d9099` never read through a bracket, the length is that of the own text (`c8c6bb9`: this round's own long-line run
showed that eight markers in a row before `:` or `=` were a name of over 128 bytes, secret by its length, and the
line was masked to its end). Kept, the permitted exception: a name whose own text is empty or
plain (`"[REDACTED_SECRET]":"0000"`, `"note1 [REDACTED_SECRET]": …`, `?[REDACTED_SECRET]=0000`).
`TestMarkersAreOpaque` pinned `{"note [REDACTED_SECRET] token": "plainvalue"}` as kept; that was wrong (`token` is
the name's own text) and is now pinned as masked, with `{"note [REDACTED_SECRET]": …}` as the kept case.
More is masked than on `f8d9099` in these forms (accepted, the masking side): `pass[MAC-01]word=…` and
`"pass[MAC-01]word"` (the parts join), `[MAC-01]sig: …` at a line start (the name starts the line),
`"user[MAC-01]": …` (personal).

**3. `FuzzURL` (`3beb3b4babe432f7`, `A://:AAAA@0#:AAAA@`): the oracle was wrong, the output is right.** Rule 2 of 4.4
masks the userinfo of a URL: a place, not a value. The fragment `#:AAAA@` is no userinfo; that its bytes equal the
password does not make them one. The other choice, masking a password wherever it stands again on the line, was
not taken: it is a new rule (a needle per line found at run time), it needs a lower bound on the password's length
to be of any use (a password `0000` or `A` would blank the line), the oracle would have to carry the same bound, and
its cost is one search of the region per userinfo (a line of 5,000 URLs: 5,000 searches) unless it is capped, which
is one more arbitrary bound. A value that must be masked everywhere is a registered needle (4.1). The oracle now
looks for `:<password>@` in the authority only (`authority`: from `://` to the first `/`, `?` or `#`, where net/url
reads it). Seeds: `f.Add` and `testdata/fuzz/FuzzURL/c04b1-fragment-repeats`.

**4. A block on a line longer than a segment (`engine.go`).** The exact rule:

- The line a block begins on is *held* (11.4) only when the region of the BEGIN line starts that line (no cut
  before it) and the text before the block plus the marker is at most one segment (65,536 bytes; 4 windows if a
  needle makes that larger).
- When the block ends, the held text and the text after the END line up to the line feed are joined and settled as
  one region only when the two together are at most one segment (so the line feed lies within it).
- In every other case (BEGIN line after a cut, held text over the segment, joined text over the segment, no line
  feed within a segment) the block's marker is written and **everything from the END line to the next line feed is
  dropped** (`dropLine`, `skipLine`): one marker stands for the block and the rest of its output line. The tail of
  such a line is never written, clear or masked.
- A BEGIN line of a private or static key inside the dropped text whose END line is not on that line starts discard
  mode again (its body lines are not written), and dropping goes on after its END line. `EndRecord` and `Close` end
  both modes.
- A cut region whose last match reaches the cut starts tail mode also when that match is joined with a closed block
  (`cutAt`; before, any block span, closed or open, switched tail mode off: the `token=<one-line block>value77<70 KB>`
  case).

Memory: at most one segment is held (`hold`), the joined region is at most one segment, the input buffer is one
segment and what the caller writes at once (`TestWriterMemoryIsBounded`: 4 MiB behind a block that never ends, and
one line of 4 MiB on which block follows block; no buffer over 4 segments).

**5. Tests that proved nothing**: table in "Proof" below.

The check's plant m08 (the unit without its "no word character before" condition) has no successor condition: there
is no unit to bound. `TestVendorPrefixIsText` holds the case with a word character before the prefix.

**6. Line start of a region in a Writer (`engine.go` `scan`, `writer.go` `compact`).** `from == 0` was taken for a
line start; after `compact` dropped written input that is false. The Writer now notes whether its buffer starts
inside a line (`midLine`) and `scan` uses it. The six cases of the sweep are equal again.

**11. A block on one line ends on its own label (`detect_shapes.go` `findBlocks`).** The END line's label is compared
in the text, as `skipDiscard` does on a later line; in the view two different markers of the same length were equal.

**Recorded, not changed:**

- *7. `giveUp` can be forced*: nine bot tokens in a row (more passes than `maxRounds`) mask the whole line. The
  output is safe and idempotent; accepted.
- *10. A BEGIN-looking line silences a Writer whose caller never ends a record.* A line
  `-----BEGIN … PRIVATE KEY-----` without its END line withholds everything after it until `EndRecord` or `Close`,
  as on `f8d9099`. **Requirement for callers: the daemon's log path must call `EndRecord` after every log line (or
  use one Scrub call per line), so that one line can never withhold the next. The brief that must carry it is
  RT-1043b** (and any other package that feeds a long-lived Writer).
- *8, 9. Constant factors* (the check's tables, PC, `GOMAXPROCS=2`, loaded): below, with this round's run beside
  them.

**Limits that remain on lines longer than a segment** (open; in the sweep nothing is weaker than on `f8d9099`): a line over
64 KiB is still read in regions with 4 KiB of context, so a rule that reads further than the context sees less than
on a short line. A value that runs to the end of the line (a header-like line, a cookie pair, a name of over 128
bytes, a quoted value without its closing quote) and starts before a cut is masked to the cut and then to the end of
its token (tail mode), not to the line feed; a name that starts more than a window before its `=` is read from the
window's start. A later Scrub reads the shorter output with other cuts, so the fixed point is not proven for such a
line. In this round's runs none was found: the sweep (16,114 inputs), the split set (792 lines) and 138 random long
lines are all idempotent; on `cd26a69`, before the length of a name was taken from its own text, 5 of the 138 runs
were not (4 lines: a name that ran back through markers and passed 128 bytes).

**Proof.** Plants are `go test -overlay` files made from the committed code (`c04b1-fix2/plant/mk.py` in the
scratchpad, one log per plant); each was run against the whole package and seen failing once, except the one marked
equivalent.

| Finding | Test | Plant | Result under the plant |
| :--- | :--- | :--- | :--- |
| 1 forged pseudonym tail | `TestVendorPrefixIsText` (the check's five inputs and three more: exact output in llm, fixed point, any split; the e-mail case in 4 profiles), `TestPseudonymAfterSecretNameSettles`, `TestFixedPointFindings`, `TestMarkersAreOpaque` | `m08_vendor_prefix_opaque`: `hh:hh:hh:[MAC-n]` one unit again (the check's m08 without its word-character condition) | FAIL: all four |
| 2 name with a marker | `TestNameWithMarker` (13 masked forms, 6 kept, 4 profiles), `TestMarkersAreOpaque` | `f2_name_with_marker_is_no_name` (own text empty) | FAIL: both, and 3 older tests |
| | | `f2_exempt_name_with_marker` (`share_wifi_password[MAC-01]` exempt) | FAIL: `TestNameWithMarker` |
| | | `f2_no_tail_name` (`a1[MAC-OVERFLOW]user=` not personal) | FAIL: `TestNameWithMarker` |
| | | `f2_marker_ends_query_name` | FAIL: `TestNameWithMarker`, `TestFixedPointFindings` |
| | | `f2_length_counts_markers` (a chain of markers is a name of over 128 bytes) | FAIL: `TestNameWithMarker` |
| | | `f2_quoted_length_is_own_text` (a quoted name of markers over 128 bytes is no name: weaker than `f8d9099`) | FAIL: `TestNameWithMarker` |
| | | `f2_plain_name_stops_at_marker` | FAIL: `TestNameWithMarker`, `TestMarkersAreOpaque` |
| 3 `FuzzURL` oracle | `FuzzURL` seed `A://:AAAA@0#:AAAA@` (`f.Add` and the seed file) | `f3_old_oracle` (the password looked for in the whole output) | FAIL: `FuzzURL` (both seeds) |
| 4 block on a long line | `TestBlockOnLongLineTakesTheLineTail` (block start at 7 offsets around the segment end; held line that passes the segment; 70 KB after the END line behind `token=`, behind a header name and inside a quoted value; one-line block with a 70 KB token, at the line start and after a cut: nothing clear after the first pass, idempotent, Writer equal for chunks of 4096 and 7), `TestBlockInDroppedTail` | `f4_no_dropline` | FAIL: both |
| | | `f4_held_line_unbounded_tail` (the joined region may pass the segment) | FAIL: `TestBlockOnLongLineTakesTheLineTail` |
| | | `f4_tail_flag_old` | FAIL: `TestBlockOnLongLineTakesTheLineTail` |
| | | `f4_dropped_tail_ignores_blocks` | FAIL: both |
| 5 m07 held line loses its line start | `TestHeldLineKeepsItsLineStart` (`sig: abcd1234 <block> tail7`) | `m07_held_not_bol` | FAIL |
| 5 m08 | see finding 1 | `m08_vendor_prefix_opaque` | FAIL |
| 5 m17 query name restarts at every `?` | `TestQueryNameWithQuestionMark` (`?token?x=hunter7x`) | `m17_query_restart_each_qmark` | FAIL |
| 5 m18 hold bound removed | `TestWriterMemoryIsBounded` (package-internal: `hold` never over one segment, `hold`, `in`, `out`, `view` under 4 segments after 4 MiB) | `m18_hold_unbounded` (both bounds off) | FAIL |
| 5 m21 `giveUp` drops the open block | `TestMaskedLineKeepsItsOpenBlock` (12 bot tokens, then a block) | `m21_giveup_drops_open` | FAIL |
| 5 m02 MAC rule reads the text | `TestVendorPrefixIsText` pins the behaviour | `m02_mac_reads_raw` | **passes: equivalent** since finding 1 (the view and the text differ only inside brackets, where the MAC rule can match or bound nothing) |
| 6 line start in a Writer | `TestWriterLineStartOnLongLine` (the header 24 bytes around "one window before the first cut", profiles log and llm, chunks of 4096) | `f6_from0_is_line_start` | FAIL |
| 11 one-line block, other label | `TestBlockLabelWithMarkerOnOneLine` | `f11_end_label_in_view` | FAIL |

**The differential against `f8d9099`, the rule as oracle** (the check's harness `zz_verify_test.go`, `zz2_*_test.go` and
its inputs against `c8c6bb9`, `f8d9099` as package `redactold`; scratchpad `c04b1-fix2/`, logs in `out2/`). "Weaker"
is a byte that a span of `f8d9099` covers and no span of the new code does, or a marker that became a pseudonym. The
permitted exception is decided mechanically: the byte is clear now, and `f8d9099` leaves it clear too once every
`[REDACTED_SECRET]` of the line is replaced by `[REDACTED_SITE]` (a marker without the word).

| Run | Inputs | Weaker | Permitted exception | Not idempotent | Writer ≠ Scrub |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `TestGen` with marker atoms, seed 32, n = 250,000 (the check's run: it counted 605 weaker) | 154,881 with marker text, 95,119 without | 0 | 0 | 0 | 0 |
| `TestGen` with marker atoms, seed 77, n = 50,000 | 31,170 with marker text, 18,830 without | 0 | 0 | 0 | 0 |
| own: `TestXMarkersRandom` (markers, pseudonyms, fragments, line feeds, block lines) | 150,000 | 0 (137 on `0f65103`) | 0 | 0 | 0 |
| `TestVPairs`: 39 atoms × 39 × 34 separators, bare and between words, 4 profiles, splits of 1, 2, 3, 5, 64 | 103,428 | 0 | 0 | 0 | 0 |
| `TestVRandom`, `VN=60000` | 60,000 | 0 | 0 | 0 | 0 |
| `TestGen` without marker atoms, seed 31 (the check's 250,000 biased) | 250,000 | 0 | 0 | 0 | 0 |
| `TestVCorpus` (the checks' fuzz corpus and `testdata/fuzz`) | 1,883 | 0 | 0 | 0 | not run by this test |
| new, directed: `TestNamesDirected`, every name of 1 to 3 parts out of 14 (4 markers, secret, personal, short and plain words, the exempt name, a space) as a quoted JSON name, `name=`, a query name, a header name and a single-quoted name | 14,770 × 4 profiles | 0 | 21,560 bytes in 770 inputs | 0 | 0 (chunks of 3) |

The check gave 185,833 inputs with marker text; its second run's size is not in its logs, so seed 77 was run with
50,000 (31,170 with marker text; 186,051 in all). The random runs never produce the permitted exception (it needs a
quoted name that holds `[REDACTED_SECRET]` and no secret word of its own); the directed run does. All 770 are quoted
names: `f8d9099` never read a `name=` or query name through a bracket. Five of them (`f8d9099` masks `v4lue7x` in
each, the new code keeps it):

- `{"[REDACTED_SECRET]":"v4lue7x"}`
- `{"[REDACTED_SECRET]noteuser":"v4lue7x"}`
- `{"pass[REDACTED_SECRET]pass":"v4lue7x"}` (own text `passpass`: no secret name of the pairs rule)
- `{" [MAC-OVERFLOW][REDACTED_SECRET]":"v4lue7x"}`
- `x '[REDACTED_EMAIL][REDACTED_SECRET]1' = 'v4lue7x'`

Passes of `settle` over the two marker runs: 2,573,200 regions with one more pass, 211,967 with two, 1,587 with three,
12 with four; `giveUp` 0 times.

**The check's long-line sweep** (`TestLongSweep`: 26 kinds of match at every offset around the cuts at 61,413,
57,290, 65,536 and 122,826 and every 6,151 bytes, four fillers, profiles llm and log, Writer chunks of 4096, 65,536,
7, random and 1; 3,651 s):

| | Inputs | Clear after the first pass, new only | Clear in both | Clear on `f8d9099` only (sampled) | Writer ≠ Scrub | Not idempotent |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| all 26 kinds | 16,114 | 0 | 1,044 | 963 | 0 (the check: 6, `authz`) | 0 (the check: 256, `tokpem`) |
| of them `tokpem` (`token=<block>value77`) | 1,170 | 0 | 0 | 237 | 0 | 0 |
| of them `pem1` | 1,020 | 0 | 0 | 0 | 0 | 0 |
| of them `chain4` | 2,244 | 0 | 2 | 450 | 0 | 0 |

The 1,044 "clear in both" are no effect of a cut (`TestSweepControl`: the same value with 300 bytes of the filler on
each side as a short line): 1,028 are clear on the short line too (the filler leaves no boundary for the rule, for
example a bot token followed by more token characters, or the profile keeps the kind), and 16 (`ip6`, profile log,
filler without spaces) are the address on the harness's second line, `next 2001:db8::77 line`, which profile log
keeps by design (checked: clear on the long line 0 of 16, on the line after it 16 of 16).
Also run: `TestVLongLineSplits` 792 lines, 3,960 split checks: 0 differing, 0 not idempotent. `TestAuthzSplit` (the six
cases of finding 6 and their neighbours): 0 differences. `TestHeldShapes` (24 shapes of the check): nothing clear,
idempotent and equal for every split, but "BEGIN END same line twice", where `value77` stands after a block with no
secret name before it and is kept, as on `f8d9099`. `TestLongRandom` (`VN=110`: 138 random lines of 66 to 206 KB): 0
not idempotent (the check: 2), 0 "more clear than `f8d9099`" (the check: 13), 0 split differences. `TestVOverflow`:
0 of 7,956 lines not idempotent.

**Throughput** (the rows of 11.5, `TestVThroughput`: profile llm, best of 3, `GOMAXPROCS=2`, `nice`, two other agents
building; old = `f8d9099`; the ratio is the figure):

| Input | old MB/s | new MB/s | time new/old | 11.5 (`0f65103`) |
| :--- | ---: | ---: | ---: | ---: |
| ordinary bundle text 1MB (1,048,576 B) | 12.00 | 5.49 | 2.18 | 2.01 |
| edge matters, nothing new: 'a.needle.b ' lines of 200B, 1MB (1,025,000 B) | 16.24 | 7.42 | 2.19 | 2.03 |
| edge matters, one 60KB line of 'a.needle.b ' (60,001 B) | 18.85 | 6.55 | 2.88 | 2.30 |
| MAC+needle each line (1 new round), 1MB (1,008,000 B) | 12.94 | 3.93 | 3.29 | 3.33 |
| chain of 4 bots+needle per line (4 rounds), 1MB (970,000 B) | 16.40 | 3.49 | 4.70 | 5.12 |
| chains of 4 bots+needle in one 60KB line (60,001 B) | 19.03 | 3.69 | 5.16 | 4.18 |
| one 60KB line of '?' (60,001 B) | 32.31 | 32.14 | 1.01 | 1.01 |
| 1MB of '?' in 60KB lines (1,020,017 B) | 32.42 | 32.28 | 1.00 | 1.09 |
| one 60KB line of '?a' (60,001 B) | 12.80 | 11.17 | 1.15 | 1.60 |
| 60KB line '&x!' units (60,001 B) | 30.11 | 28.54 | 1.06 | 1.05 |
| 60KB line of '?' + needle + '=' (60,001 B) | 7.76 | 5.31 | 1.46 | 1.68 |
| 60KB line of ':' + MAC units (60,001 B) | 10.57 | 9.97 | 1.06 | 0.70 |
| 60KB line needle only (60,001 B) | 20.58 | 8.84 | 2.33 | 1.72 |
| 60KB line needle+'.' (60,001 B) | 20.98 | 9.98 | 2.10 | 3.14 |
| single 4MB line of 'a.needle.b ' (4,194,304 B) | 9.82 | 6.43 | 1.53 | 2.40 |

This round adds no pass: a name with a marker costs one search for the opaque byte, a region with a block one more
comparison. The differences to the column of 11.5 are noise of the loaded PC (the same code gave 2.0 to 2.4 for
ordinary text in 11.5).

**Findings 8 and 9, the check's tables** (recorded; `TestTimes`, and the cold cost of `TestAllocs`: the first Scrub of
a new Scrubber, bytes and allocations):

| Input | the check: old MB/s | new MB/s | time new/old | this round: old MB/s | new MB/s | time new/old |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| plain 1MB (1,040,600 B) | 10.55 | 9.75 | 1.08 | 17.15 | 16.08 | 1.07 |
| ordinary bundle 1MB (1,036,800 B) | 4.91 | 2.35 | 2.09 | 6.68 | 3.39 | 1.97 |
| panic text, no secret 1MB (1,099,150 B) | 5.39 | 5.35 | 1.01 | 9.61 | 8.95 | 1.07 |
| panic text + password each 3rd line (1,112,800 B) | 6.11 | 3.13 | 1.95 | 10.12 | 6.39 | 1.58 |
| syslog with one MAC per line 1MB (1,092,000 B) | 5.74 | 2.22 | 2.58 | 9.20 | 4.49 | 2.05 |
| 8 bots chain per line 1MB (1,035,300 B) | 7.63 | 1.10 | 6.95 | 12.60 | 1.89 | 6.68 |
| 9 bots giveUp per line 1MB (1,042,600 B) | 7.18 | 1.08 | 6.64 | 11.64 | 1.94 | 6.00 |
| 60KB lines of bots (giveUp) 1MB (1,017,297 B) | 8.10 | 0.80 | 10.14 | 12.60 | 1.31 | 9.62 |
| 60KB lines of 'abc ' 3-byte needle (1,088,016 B) | 4.13 | 1.92 | 2.15 | 7.71 | 4.05 | 1.90 |

| Input | `f8d9099` cold B / allocs | the check (`0f65103`) cold B / allocs | this round cold B / allocs |
| :--- | ---: | ---: | ---: |
| plain line 120B (121 B) | 536 / 5 | 616 / 5 | 616 / 5 |
| ordinary bundle line (192 B) | 2,072 / 11 | 3,112 / 15 | 3,112 / 15 |
| panic-like 40 lines (1,391 B) | 3,688 / 10 | 4,520 / 15 | 4,520 / 15 |
| dense: MAC+needle x10 (301 B) | 3,976 / 12 | 8,304 / 20 | 8,304 / 20 |
| dense: dotted MACs x12 (181 B) | 3,480 / 12 | 4,344 / 19 | 4,344 / 19 |
| chain 8 bots (8 passes) (357 B) | 1,384 / 8 | 5,432 / 15 | 5,432 / 15 |
| giveUp 9 bots (401 B) | 1,384 / 8 | 7,960 / 15 | 7,960 / 15 |
| 60KB line a.needle.b (63,751 B) | 1,317,512 / 37 | 3,444,944 / 63 | 3,444,944 / 63 |
| 60KB line dotted MACs (60,001 B) | 1,735,320 / 39 | 2,094,616 / 62 | 2,094,616 / 62 |
| 60KB line 1360 bots giveUp (59,841 B) | 285,800 / 23 | 422,680 / 30 | 422,680 / 30 |
| 1MiB single line a.needle.b (1,114,112 B) | 6,691,464 / 49 | 9,408,720 / 76 | 9,408,720 / 76 |
| 1MiB single line bundle (1,048,512 B) | 5,716,632 / 47 | 6,738,056 / 69 | 6,738,056 / 69 |
| 1MiB single line dotted MACs (1,048,575 B) | 6,691,480 / 50 | 7,263,768 / 75 | 7,263,768 / 75 |
| 1MiB single line distinct MACs (1,048,572 B) | 12,624,464 / 501 | 13,893,584 / 559 | 13,598,160 / 527 |
| 1MiB single line bots (1,048,564 B) | 5,241,960 / 34 | 5,266,712 / 41 | 5,266,712 / 41 |
| 256KiB single line a.needle.b (278,528 B) | 2,636,424 / 43 | 5,353,680 / 70 | 5,353,680 / 70 |
| 4MiB single line a.needle.b (4,456,448 B) | 27,957,896 / 56 | 30,675,152 / 83 | 30,675,152 / 83 |

Steady state (the pooled memory of a Scrubber in use): 0 allocations per call for lines, 0 to 3 for the single lines
of 256 KiB and more on both codes (the pool does not always survive a collection), 441 for the line of distinct MACs
(the MAC table; 443 on `f8d9099`). A Writer: 0 allocations per write on both. Reading of the check, unchanged: text
with matches costs about twice the time of `f8d9099`, chains of matches 6 to 10 times (the bound of `settle`), and the
first call of a Scrubber allocates up to 2.6 times as much for one dense 60 KB line (the rendered text and the view).

**Runs** on `c8c6bb9` (PC amd64 unless said; `GOMAXPROCS=2 nice -n 10`):

- `go test -count=1 ./internal/redact/...`: ok (43 s); with `-race`: ok (214 s).
- QEMU user mode, the package's test binary, `-test.count=1`: arm64 ok (351 s), arm v7 ok (558 s), mips softfloat ok
  (484 s); run while the fuzz run and the sweep were going.
- `NMB_FUZZTIME=5m tools/fuzz.sh nmb/internal/redact`, one target at a time: all 6 ok, no new input
  (`FuzzAddrParsers` 876,662 executions, `FuzzMAC` 79,877, `FuzzScrub` 264,667, `FuzzWriterChunks` 131,605,
  `FuzzScrubBytes` 96,022, `FuzzURL` 752,108); `FuzzURL` a second time for 5 minutes: ok, 552,355 executions.
- `tools/analyse.sh gofmt vet staticcheck gocyclo cleancode hermeticcheck` and `tools/scan.sh tree`: ok.
- The 20 plants: 19 fail the tests named above, 1 is equivalent (m02).
- The gate was run once after this text was committed; its result is in the hand-over message.

Not done: the check's `TestLongSurvivors` was not run again (its question, a value that a pass over its own
surroundings would mask, is the one the sweep and `TestLongRandom` answer by idempotence). `spec/` holds nothing for
this package yet, so no vector changed.

**Second run of the proof (2026-11-21, on `0751315`).** The round was cut off after its commits; another agent ran
the proof again from the committed tree and used none of the first run's results. No code changed: every finding was
found fixed.

- *Plants.* The 20 overlay files (`c04b1-fix2/plant/`, each differs from the committed file in the lines of its one
  change) against the whole package: 19 fail the tests of the table above, `m02_mac_reads_raw` passes. Its
  equivalence was also measured on the output: one SHA-256 over the Scrub output in the four profiles and the Writer
  output (chunks of 7) of 150,000 generated inputs with marker atoms and MAC forms beside brackets is the same with
  and without `m02`, and another one under `m08_vendor_prefix_opaque` (the control). Under the plant `f11` the timing
  test `TestRepeatedPatternsLinear` (C-04a, not of this round) failed too, once: `?token=` 44.6 ms for 44 KiB against
  2.2 ms for an eighth (bound 16 times plus 5 ms), at a load average of 10 to 13 on 4 cores. The plant does not touch
  that path and the test passed in every other run of this day (amd64 once, the 19 other plants, QEMU three times; it
  is skipped under the race detector): a timing bound on a loaded PC, recorded as a risk for a gate run under load.
- *Differential against `f8d9099`.* The harness of the check, and beside its oracle on spans a second one on the
  written text: the text of every span of `f8d9099` (4 bytes and more outside markers, not a possible vendor prefix)
  may not stand in the new output more often than in the output of `f8d9099`, bracketed markers taken out of both.

| Run | Inputs | Masked on `f8d9099`, clear now | of them the permitted exception | Not idempotent | Writer ≠ Scrub |
| :--- | ---: | ---: | ---: | ---: | ---: |
| the check's seven input files (`c04b1-verify2/inputs`), 4 profiles, chunks of 1, 3, 7 | 259 | 0 | 0 | 0 | 0 |
| `TestGen` with marker atoms, seed 32, n = 250,000 | 154,881 with marker text, 95,119 without | 0 | 0 | 0 | 0 |
| `TestGen` with marker atoms, seed 77, n = 50,000 | 31,170 with, 18,830 without | 0 | 0 | 0 | 0 |
| `TestXMarkersRandom` | 150,000 | 0 | 0 | 0 | 0 |
| `TestNamesDirected` | 14,770 × 4 profiles | 21,560 bytes in 770 inputs | 21,560 bytes in 770 inputs | 0 | 0 |
| `TestVPairs` (no marker text) | 103,428 | 0 | 0 | 0 | 0 |
| `TestVRandom`, `VN=60000` (no marker text) | 60,000 | 0 | 0 | 0 | 0 |
| `TestGen` without marker atoms, seed 31 (biased) | 250,000 | 0 | 0 | 0 | 0 |
| `TestVCorpus` (the fuzz cache of this PC and `testdata/fuzz`) | 2,868 | 0 | 0 | 0 | not run by this test |

  The second oracle reported one input of seed 77, and four of the two seeds in its first form (which counted the
  letters of written markers and of vendor prefixes): in each the new code writes a marker or a pseudonym where
  `f8d9099` wrote clear text (a dotted MAC that stands free only after the needle beside it is masked, a userinfo
  behind a scheme that ends in a dot), and the counted text is the vendor prefix or the bracket of that new
  pseudonym or marker. None leaves a byte clear. The 770 permitted cases were classified a second time by a script that
  knows only the list of secret names: each is a quoted name (385 JSON, 385 single-quoted) that holds
  `[REDACTED_SECRET]` and whose text without markers holds no secret name; `v4lue7x` is masked on `f8d9099` and
  kept now. Five of them: `x '[REDACTED_SECRET] sig' = 'v4lue7x'`, `x 'sig1[REDACTED_SECRET]' = 'v4lue7x'`,
  `x 'noteuser[REDACTED_SECRET]' = 'v4lue7x'`, `x '[MAC-01]word[REDACTED_SECRET]' = 'v4lue7x'`,
  `x '[REDACTED_SECRET]note1' = 'v4lue7x'`.
- *Long lines.* `TestAuthzSplit` 0 differences; `TestHeldShapes` as recorded above (only "BEGIN END same line twice"
  keeps `value77`, as `f8d9099` does); `TestVLongLineSplits` 3,960 split checks, 0 differing, 0 not idempotent;
  `TestVOverflow` 0 of 7,956; `TestLongRandom` (`VN=110`, 138 lines) nothing reported. The sweep of 16,114 inputs
  (one hour) was not run a second time.
- *Throughput and cold cost, second run* (the same tests and rows; load average 7 to 12 during the run, so the
  rates are lower than in the first run and the ratio is the figure):

| Input | old MB/s | new MB/s | time new/old | first run of this round | 11.5 (`0f65103`) |
| :--- | ---: | ---: | ---: | ---: | ---: |
| ordinary bundle text 1MB (1,048,576 B) | 4.93 | 2.08 | 2.37 | 2.18 | 2.01 |
| edge matters, nothing new: 'a.needle.b ' lines of 200B, 1MB (1,025,000 B) | 7.23 | 2.92 | 2.47 | 2.19 | 2.03 |
| edge matters, one 60KB line of 'a.needle.b ' (60,001 B) | 6.73 | 4.42 | 1.52 | 2.88 | 2.30 |
| MAC+needle each line (1 new round), 1MB (1,008,000 B) | 5.26 | 1.38 | 3.82 | 3.29 | 3.33 |
| chain of 4 bots+needle per line (4 rounds), 1MB (970,000 B) | 7.73 | 1.34 | 5.76 | 4.70 | 5.12 |
| chains of 4 bots+needle in one 60KB line (60,001 B) | 10.29 | 1.93 | 5.34 | 5.16 | 4.18 |
| one 60KB line of '?' (60,001 B) | 18.55 | 17.18 | 1.08 | 1.01 | 1.01 |
| 1MB of '?' in 60KB lines (1,020,017 B) | 16.45 | 16.91 | 0.97 | 1.00 | 1.09 |
| one 60KB line of '?a' (60,001 B) | 7.23 | 5.19 | 1.39 | 1.15 | 1.60 |
| 60KB line '&x!' units (60,001 B) | 17.98 | 19.88 | 0.90 | 1.06 | 1.05 |
| 60KB line of '?' + needle + '=' (60,001 B) | 2.73 | 2.50 | 1.09 | 1.46 | 1.68 |
| 60KB line of ':' + MAC units (60,001 B) | 5.65 | 5.96 | 0.95 | 1.06 | 0.70 |
| 60KB line needle only (60,001 B) | 10.02 | 4.91 | 2.04 | 2.33 | 1.72 |
| 60KB line needle+'.' (60,001 B) | 10.36 | 4.76 | 2.17 | 2.10 | 3.14 |
| single 4MB line of 'a.needle.b ' (4,194,304 B) | 7.11 | 3.24 | 2.20 | 1.53 | 2.40 |

| Input | old MB/s | new MB/s | time new/old | first run of this round | the check |
| :--- | ---: | ---: | ---: | ---: | ---: |
| plain 1MB (1,040,600 B) | 10.74 | 9.84 | 1.09 | 1.07 | 1.08 |
| ordinary bundle 1MB (1,036,800 B) | 5.76 | 2.70 | 2.13 | 1.97 | 2.09 |
| panic text, no secret 1MB (1,099,150 B) | 5.76 | 5.67 | 1.02 | 1.07 | 1.01 |
| panic text + password each 3rd line (1,112,800 B) | 7.92 | 4.65 | 1.70 | 1.58 | 1.95 |
| syslog with one MAC per line 1MB (1,092,000 B) | 6.41 | 2.58 | 2.48 | 2.05 | 2.58 |
| 8 bots chain per line 1MB (1,035,300 B) | 8.26 | 1.21 | 6.84 | 6.68 | 6.95 |
| 9 bots giveUp per line 1MB (1,042,600 B) | 8.30 | 1.12 | 7.39 | 6.00 | 6.64 |
| 60KB lines of bots (giveUp) 1MB (1,017,297 B) | 7.77 | 0.82 | 9.52 | 9.62 | 10.14 |
| 60KB lines of 'abc ' 3-byte needle (1,088,016 B) | 4.43 | 1.93 | 2.29 | 1.90 | 2.15 |

| Input | `f8d9099` cold B / allocs | this round cold B / allocs | steady allocs per call, old / new |
| :--- | ---: | ---: | ---: |
| plain line 120B (121 B) | 536 / 5 | 616 / 5 | 0 / 0 |
| ordinary bundle line (192 B) | 2,072 / 11 | 3,112 / 15 | 0 / 0 |
| panic-like 40 lines (1,391 B) | 3,688 / 10 | 4,520 / 15 | 0 / 0 |
| dense: MAC+needle x10 (301 B) | 3,976 / 12 | 8,304 / 20 | 0 / 0 |
| dense: dotted MACs x12 (181 B) | 3,480 / 12 | 4,344 / 19 | 0 / 0 |
| chain 8 bots (8 passes) (357 B) | 1,384 / 8 | 5,432 / 15 | 0 / 0 |
| giveUp 9 bots (401 B) | 1,384 / 8 | 7,960 / 15 | 0 / 0 |
| 60KB line a.needle.b (63,751 B) | 1,317,512 / 37 | 3,444,944 / 63 | 0 / 3 |
| 60KB line dotted MACs (60,001 B) | 1,735,320 / 39 | 2,094,616 / 62 | 1 / 0 |
| 60KB line 1360 bots giveUp (59,841 B) | 285,800 / 23 | 422,680 / 30 | 1 / 1 |
| 1MiB single line a.needle.b (1,114,112 B) | 6,691,464 / 49 | 9,408,720 / 76 | 0 / 0 |
| 1MiB single line bundle (1,048,512 B) | 5,722,208 / 54 | 6,738,056 / 69 | 2 / 0 |
| 1MiB single line dotted MACs (1,048,575 B) | 6,691,480 / 50 | 7,263,768 / 75 | 2 / 3 |
| 1MiB single line distinct MACs (1,048,572 B) | 12,919,888 / 533 | 13,745,872 / 543 | 444 / 446 |
| 1MiB single line bots (1,048,564 B) | 5,241,960 / 34 | 5,266,712 / 41 | 0 / 0 |
| 256KiB single line a.needle.b (278,528 B) | 2,636,424 / 43 | 5,353,680 / 70 | 0 / 3 |
| 4MiB single line a.needle.b (4,456,448 B) | 27,957,896 / 56 | 30,675,152 / 83 | 0 / 4 |

  The cold figures are those of the first run but for the two rows where the MAC table or the pool's state adds a few
  allocations on both codes. The ratios of the two runs differ by up to a factor of 1.9 on single rows in both
  directions (the 60 KB rows last a few milliseconds); the reading stays: about twice the time of `f8d9099` for text
  with matches, 5 to 10 times for chains.
- *Runs* (`GOMAXPROCS=2 nice -n 10`): `go test -count=1 ./internal/redact/...` ok (32 s); with `-race` ok (353 s);
  QEMU user mode, the package's test binary: arm64 ok (532 s), arm v7 ok (379 s), mips softfloat ok (294 s).
  `NMB_FUZZTIME=5m tools/fuzz.sh nmb/internal/redact`: all 6 ok, no new input (`FuzzAddrParsers` 865,486 executions,
  `FuzzMAC` 68,024, `FuzzScrub` 562,563, `FuzzWriterChunks` 403,397, `FuzzScrubBytes` 167,555, `FuzzURL` 1,323,491);
  `FuzzURL` a second time for 5 minutes: ok, 1,215,954 executions, no new input. The gate was run once after this
  text was committed; its result is in the hand-over message.

### 11.7 Fourth round, after the third independent check (2026-11-21, commits `6d88cac`, `9fa7ce1`, `f4b8835`, `fabed8c` and `118642d` on the merge `dc44d1d` of main)

The third check failed with three blockers: inputs on which the output left clear what `f8d9099` masks. This round
is narrow: the three blockers and their classes, the majors of the same check, and what this round's own
differential run found on the way (marked "found here"). The reference stays `f8d9099`: on any input nothing is clear
that it masks, with the one exception of 11.6 (a name that is secret only by the letters of a genuine marker).

**B1. A pair behind a marker after `://` (`detect_pairs.go` `pairAt`, `afterSchemeUserinfo`).**
`x ://[MAC-01]password:hunter7x@h7/path7 y` kept the password. Since 11.6 a name is read back through markers; the
name `[MAC-01]password` then started right after `://`, the pairs rule took `password:hunter7x@` for a URL's userinfo
and left it to the userinfo rule, which masks nothing there (no scheme before `://`). The pairs rule now steps back
only where the userinfo rule masks: the name stands right after `://` **with no marker in it**, and **a scheme
character stands before `://`**. A name with a marker never started after `://` for `f8d9099` (its name began after
the `]`), so its value is masked to the end of the token as there, also when the userinfo rule masks the userinfo
(`ftp://[MAC-01]password:pw@host/path`: both spans, the union). The second condition closes the same hole without a
marker, which `f8d9099` has too: `x ://password:hunter7x@h7` kept the password and is masked now.

**B2. The open block in a merge (`spans.go` `beats`, `merge`).** `token=<one-line block><BEGIN line>` + body lines:
the pair's value joined the closed block and the BEGIN line of the next one; of two blocks the longer won, the union
was written as the closed block, `open` and the label were lost, and the body lines were written clear. An open
block now wins every merge (it reaches the region's end; of two open ones the earlier). `merge` builds the union
from the winner and takes the end, and how far the rule runs (`until`, below), from the span that ends it.

**B3. The text after an END line (`engine.go` `scanHeld`, `endLine`, `blockBefore`, `holdBack`).** Since 11.4 the
text after an END line is read as part of the output line it stands on (the held BEGIN line). `f8d9099` read it with
the END line's own line before it: `password: -----END …----- value77` (a header name), `"token": "-----END …-----
value77` (an open quote), a cookie pair, a closed block that begins before the END line and ends after it. The
joined reading masked none of these. Now both readings are made:

- `endLine` reads the text after the END line with its own context, as a stream without a held line does (one
  detection, no settling), and moves what it masks after the END line into the joined region (`e.extra`); `find`
  merges those spans with the joined line's own and settles all of them. So the output is masked by both readings
  and is a fixed point (settle only adds).
- `blockBefore`: a BEGIN line that stands before the END line on its line and has no END line of its own before it
  opens the next block (a BEGIN line of an RSA key, a space and the END line of the open EC key block, as one
  body line), as on `f8d9099`. It is looked for at the place where a block ends, in every mode of the line (held, dropped, cut),
  because the rest of the END line may be dropped unread. Found here: on a line that is not held (11.6 point 4)
  the lines of that second block were written clear (1 of 402,500 inputs of the first long run).
- `holdBack` holds the region **as it is written** (every match replaced, the block's marker last), not its raw
  text. Found here: a line that was held a second time (a block after the END line) was read again from the raw
  text, and what `endLine` had masked was clear again (8 of 66,500 inputs). The held line is output text; reading
  it again is what a later pass does. MAC numbers of a held line are given when it is held.

**Block after block: cost (`maxHolds`).** Each block that begins on the END line of the one before was held again
and the whole line read again: 240 KB of such blocks took 9 s (19 ms on `f8d9099`). One output line is now held
at most 4 times; the next block's marker then stands for the rest of that output line (`dropLine`, as for a line
that cannot be held), and the blocks after it are skipped without reading the line again. Three blocks on one line
with text between them are written as before (`TestBlockAfterBlockIsBounded`, `TestTextAfterBlockIsSettled`).

**Lines over a segment: a value that reaches a cut (`spans.go` `until`; `engine.go` `cutAt`, `mute`, `quietTo`,
`emit`).** Both codes dropped the rest of such a value only to the end of its *token* (white space or a separator),
whatever the rule; a later pass over the shorter output masked more. A span now carries how far its rule runs
(`until`): a token (as before), a value that white space ends (pair, query parameter, Bearer: they run through
separators), or the rest of the line (header-like line, cookie pair, name over 128 bytes, a quoted value whose
closing quote is not in the region). After the cut the stream goes on exactly as before: tail mode to the end of the
token, then regions with their context, every rule and every state (a block that opens, the next cut). Only the
writing is switched off (`mute`) until the value's end: the first white space, or the line feed, that stands
outside every span (`quietTo`; white space inside a span is no end, the text after it would stand right beside the
value's marker). A span that begins in the unwritten text writes no marker (it is under the value's), its effects
stay. So nothing is read less than on `f8d9099`, and nothing is clear that was not clear there.
*The first form of this round was wrong and is replaced:* it dropped the text to white space or the line feed
unread. A name or an open quote in the dropped text, more than a window (4 KiB) before its end, then no longer
masked what follows (`?key=<70 KB>,cookie=<5 KB> secret…`: masked on `f8d9099`), and a BEGIN line divided by the cut
opened no block. Found by reading the code, not by the run (the long-line generator then got a class for it).
Also found here: a match that begins in dropped text (after tail mode without a value, or after a dropped line)
and reaches into the next region wrote a second marker beside the first (`e.dropped`; it writes none now).
*Corrected in round 5 (11.8, M1):* this was too narrow. Not only after dropped text: whenever the output ends in a
marker (also a region that simply ends in a span at its cut) a match of the next region that begins before it
wrote a second marker, and a later pass read the two as one value.
Cost of the choice: on a line over 64 KiB a quoted value that is still open at a cut takes the rest of the line
(before: to the next separator, and its rest was written clear).

**A block in the dropped rest of a line (`engine.go` `skipLine`; found here).** In the rest of a line that is
dropped (11.6 point 4) a block that ended on the same line was skipped inside `skipLine`, and the place where it
ended was not looked at: a BEGIN line inside it, more than a window after its own BEGIN line, opens the next block
on `f8d9099` (1 of 5,000 long inputs: the lines of that block were clear). `skipLine` now hands every block to
discard mode, so it ends as any block does (`blockBefore`).

**A backslash before a line feed (`detect_pairs.go` `quotedEnd`; found here).** In a quoted value a backslash
escaped the byte after it, a line feed too: the value's span took the line feed, the next line stood on the
value's output line, and a later pass masked it as the rest of an open quote (both codes; 2 of 402,500 inputs). A
backslash escapes no line feed now; the value ends with its line.

**An e-mail address beside `://` (`detect_email.go` `inUserinfo`; found here by `FuzzScrub`, input
`2582730bd74e6e73`: `://`, a local part of one digit, `@` and a domain of two labels; the committed seeds have the
same form with a documentation domain, `://a@example.com`, because the scan of the tree takes the fuzzer's own text
for an address).** The e-mail rule skipped every address in a token that holds `://`, to leave
`user@host` to the userinfo rule. That rule masks only the authority after `scheme://`; after `://` without a
scheme, and in the path, the query or the fragment of a URL (`ftp://host/p?to=name@example.com`), the address was
clear (on `f8d9099` too; the e-mail check of `FuzzScrub` could fail any gate on it). The class of B1: one rule
steps back for another where the other masks nothing. The e-mail rule now steps back only where the userinfo rule
masks the local part (`scheme://`, and the authority's last `@` at or after this one). Seeds: `f.Add` and
`testdata/fuzz/FuzzScrub/c04b1-email-after-scheme-less`; `TestEmailBesideUserinfo`.

**`FuzzURL` query oracle (`url_fuzz_test.go`).** The oracle looked for `name=value` anywhere in the output. Rule 3
of 4.4 masks the value of a parameter, a place: `?key=0000&0key=0000`, `?sig=0000#sig=0000` and `/sig=0000?sig=0000`
keep the second `0000`, which is right (`0key` is no short name; the fragment and the path are no query). The oracle
now looks for a whole parameter of the output's query (`hasParam`). Three seeds (`f.Add`) and two seed files. The
exact input of the check is not in the repository (its scratchpad is gone); these three are the forms that fail
with the old oracle. Not changed: a parameter name with percent-escapes (`?%74oken=…`) is not decoded by the rule
(as on `f8d9099`), and the oracle does not look for it either.

**`FuzzScrub`: the idempotence check is back.** `scrubTwiceQuarantined` (main, `fb49d8b`) is removed on this branch;
the target asserts `Scrub(Scrub(x)) == Scrub(x)` again.

**Rule for callers (to be carried by RT-1043b and any package that feeds a long-lived Writer; now in the doc
comment of `Writer`): after every record call `EndRecord` AND write a line feed.** `EndRecord` alone ends a block
and the held line, but two records without a line feed between them stand on one output line, each a fixed point
only for itself. A line feed alone does not end a block: a BEGIN line without its END line would withhold the
records after it.

**More is masked than on `f8d9099`** (the masking side, accepted): `x ://password:pw@h` (no scheme); an e-mail
address after `://` without a scheme and in the path, query or fragment of a URL; on a long line
the rest of a value up to white space or the line feed; the 5th and later blocks of a chain on one output line take
the rest of that line; one marker instead of two where a block begins in a dropped value.

**Less is withheld than on `f8d9099` in one class, found here, NOT decided (question to the orchestrator): the base
loses an END line at a cut.** On a line over 64 KiB a block whose BEGIN line stands in one region and whose END line
is divided by that region's end never ends for `f8d9099`: discard mode starts at the region's end, the END line
began before it, and the rest of the stream is withheld up to `EndRecord` or the end. Where this code reads the
same text another way (the dropped rest of a line after a block, `skipLine`), it finds that END line and writes the
lines after it. Example of the run:
`<block>\nACTED<g × 59,927>'<BEGIN line of an EC key><5,556 bytes>)<its END line><7,330 bytes> word\nnext line\n`:
`f8d9099` writes nothing after the third marker, this code writes `next line`. The rule of 11.6 read by its letter counts that as weaker. It is not closed in this round:
the withheld text depends on where the base's cuts fall, which this code cannot know without running the base's
detectors (its own spans, and so its cuts, differ), and the base's behaviour there is a fault (4.4 point 6: discard
up to the matching END line). Where this code takes the base's path (a block that opens in a cut region and is not
dropped) it has the same fault and withholds the same. The harness counts the class for itself (`zzLostEnd`: the
base ends inside a block, and does not when the cuts are moved by a few bytes): 1 of 18,000 inputs of the small
run (2,000 of them with a line over 64 KiB), 0 of 820,000 in the two full runs.

**Limits that remain (open).**

1. A line over 64 KiB is still read in regions with 4 KiB of context (11.6): a region after a drop is read with
   the dropped input as its context, a later pass reads the marker instead. *(Narrowed in round 5, 11.8: a region after
   a cut is now settled with the output before it; what is left is listed there.)* In this round's long-line classes
   (22,000 inputs with a line over 64 KiB) no input is left that is not a fixed point, but there is no proof for
   such lines.
   Two faults of `f8d9099` on such lines are unchanged: an END line that a cut divides is not found (above), and a
   BEGIN line that a cut divides after `-----BEGIN ` opens no block when the line goes on for more than a window
   (`TestBeginLineAcrossACutInDroppedValue` holds the cases that do open one).
2. MAC numbers of a held line are given when the line is held; if the joined line later masks one of those
   pseudonyms, its number stays used (a gap in the numbers, no clear text).
3. `giveUp` (11.4), the forced whole-line mask (11.6 point 7) and the silenced Writer without `EndRecord` (11.6
   point 10) are unchanged.
4. Percent-escaped query parameter names, above.

**Tests** (`blockers_test.go`; each was seen failing on `84e956e` before the fix, log `before-fix.log`, or under its
plant below):

| Finding | Test |
| :--- | :--- |
| B1 | `TestPairBehindMarkerAfterScheme` (the check's input, 7 more forms, 4 profiles; the userinfo rule alone keeps the host) |
| B2 | `TestOpenBlockSurvivesMerge` (8 forms: pair, quoted value, header line, Bearer, three blocks, a needle between) |
| B3 | `TestEndLineContextMasksTheTail` (header name, short header name, open quote, cookie pair, closed block over the END line, the same before a further block, a BEGIN line before the END line, a header value into a block, a plain tail that is kept), `TestBlockBeforeEndLineOnDroppedLine` |
| block after block | `TestBlockAfterBlockIsBounded` (300 blocks: at most 8 markers; three blocks keep their text) |
| value that reaches a cut | `TestValueToTheLineEndOnLongLine`, `TestNoSecondMarkerAfterDroppedValue`, `TestValueAfterDroppedValueKeepsItsContext`, `TestBeginLineAcrossACutInDroppedValue` |
| backslash and line feed | `TestQuotedValueKeepsItsLineFeed` |
| e-mail address beside `://` | `TestEmailBesideUserinfo`, the seed of `FuzzScrub` |
| `FuzzURL` oracle | the three seeds of `FuzzURL` |

**Plants** (one changed file each, given to `go test -overlay` and run against the whole package; scratchpad
`c04b1-r4/plant/`, `mk.py`, one log per plant). All 16 fail; two of them passed the first time and got a test case
(`f4b8835`).

| Plant | Fails |
| :--- | :--- |
| `p1_marked_name_after_scheme` (a name with a marker after `scheme://` is no pair) | `TestPairBehindMarkerAfterScheme` (passed before the case "pair and userinfo") |
| `p2_no_scheme_char` (the pairs rule steps back after any `://`) | `TestPairBehindMarkerAfterScheme` |
| `p3_open_lost_in_merge` | `TestOpenBlockSurvivesMerge` |
| `p4_end_line_context_unread` (the spans of `endLine` not merged) | `TestEndLineContextMasksTheTail` |
| `p5_no_block_from_end_line` (an open span of `endLine` is no block) | `TestEndLineContextMasksTheTail` |
| `p6_no_hold_bound` | `TestBlockAfterBlockIsBounded` |
| `p7_hold_raw_text` (the held line is the raw text) | `TestEndLineContextMasksTheTail` (passed before the case "quoted value on the END line, then a block") |
| `p8_never_mute` | `TestValueToTheLineEndOnLongLine`, `TestValueAfterDroppedValueKeepsItsContext` |
| `p9_mute_ends_inside_a_span` | `TestValueAfterDroppedValueKeepsItsContext` |
| `p10_old_query_oracle` | `FuzzURL` (the three seeds) |
| `p11_backslash_escapes_line_feed` | `TestQuotedValueKeepsItsLineFeed` |
| `p12_no_block_before_end_line` | `TestBlockBeforeEndLineOnDroppedLine` |
| `p13_second_marker_after_drop` | `TestValueAfterDroppedValueKeepsItsContext` |
| `p14_no_end_line_reading` | `TestEndLineContextMasksTheTail` |
| `p15_tail_skips_to_space` (the rest of a value is dropped unread: the first form of this round) | `TestValueAfterDroppedValueKeepsItsContext` |
| `p16_email_after_any_scheme_mark` (the e-mail rule skips every token with `://`) | `TestEmailBesideUserinfo`, `FuzzScrub` (the seed) |

In three of the plant runs `TestRepeatedPatternsLinear` failed as well (`?token=`: 44 KiB took 17 to 19 times the
time of 5.5 KiB, limit 16). It is a wall-clock ratio and the PC was loaded by this round's own runs and other work;
alone it gives 7 to 12 on this code and 7 to 11 on `84e956e` (4 runs each, all pass). Not changed here; it can
fail a gate under load.

**Differential run against `f8d9099`** (not committed: it needs the old package; scratchpad `c04b1-r4/`:
`zz_diff_test.go`, the code of `f8d9099` as `nmb/internal/redactold`, `in.sh` puts both into the worktree, `out.sh`
takes them out). Seeded generators, the fuzz needles and a registered IPv4 network, the 4 profiles in turn; every
input: Scrub with both codes, Scrub of the new output again, and for every fifth input (every long one) a Writer
with random chunks. Classes: `userinfo` (markers, names, separators and clear words after `://`, with and without a
scheme), `blocks` (BEGIN and END lines of 8 labels, one-line and multi-line blocks, names, quotes, markers, in any
order), `afterEnd` (a multi-line block with text on the BEGIN line, before END on the END line and after it), `mix`
(any atoms), `long` (lines over 64 KiB, the tokens also placed on and just before the cuts), `longval` (a value of
56 to 76 KiB and names, quotes, blocks in the text behind it).
"Weaker" is counted by two measures: a clear word of the input (4 to 64 letters and digits, with a lower-case
letter or digit) stands more often in the new output than in the base's; and the clear text of the new output
(markers and the separators `:` `-` `.` taken out) is no subsequence of the clear text of the base's output.

| Run | Inputs | Weaker than `f8d9099` | Not idempotent | Writer differs | Only a line feed kept | Base lost an END line at a cut |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| the code of `84e956e` (before this round), seed 7, without `mix`/`longval`, first measure only | 66,500 | **1,185** (userinfo 27, blocks 102, afterEnd 1,055, long 1) | **159** | 0 | - | - |
| seed 7 | 410,000 (130,000 / 130,000 / 70,000 / 70,000 / 5,000 / 5,000) | 0 | 0 | 0 | 6 | 0 |
| seed 23 | 410,000 | 0 | 0 | 0 | 2 | 0 |
| seed 5 (small, long lines 10-fold) | 18,000 (2,000 long) | 0 | 0 | 0 | 0 | 1 |

On the same 410,000 inputs `f8d9099` itself is not
idempotent on 12,053 (seed 7) and 12,006 (seed 23), and this code masks more than `f8d9099` on 15,895 and 15,645.
The one permitted exception of 11.6 (a name that is secret only by a marker's letters) did not occur in these
generators' counts.

**Two classes in which a byte is clear now that `f8d9099` masks, both declared here and both for the orchestrator
to accept or refuse:** (1) the line feed after a backslash in a quoted value (8 of 820,000; nothing else is clear,
the measure checks that); (2) the base lost an END line at a cut (1 of 18,000 in the long-line run, 0 of 820,000;
described above, not closed).

**Cost** (`TestZTiming` of the harness, profile llm, best of 3, PC under other load, so the ratio is the figure):

| Input | `f8d9099` | this code |
| :--- | ---: | ---: |
| held line, block after block (each END line followed by the next BEGIN line), 59 KB | 6.8 ms | 0.8 ms |
| the same, 239 KB (the check's case: 19 ms and 9 s there) | 24.5 ms | 3.0 ms |
| the same, 959 KB | 122 ms | 17.5 ms |
| one-line blocks on one line, 232 KB | 21.5 ms | 25.5 ms |
| blocks, a line each, 259 KB | 42.4 ms | 83.4 ms |
| blocks with a pair after END, 308 KB | 51.2 ms | 115.4 ms |

Per block that ends: one search of the window before it (`blockBefore`, at most 4 KiB) and, for a held line, one
detection of the END line's rest and one settled reading of the joined line; a line is held at most 4 times.

**Runs** (PC amd64 unless said; `GOMAXPROCS=2 nice -n 10`). The differential runs of the table, the race run, the
QEMU run and the six fuzz runs were made on `b90f527`, which is `118642d` with the fuzzer's own text in the two
e-mail seeds (one line of `stream_test.go`, one seed file; no other difference). The first line and the last two
are on `118642d`.

- `go test -count=1 ./internal/redact/...`: ok (29 s). `go test -race -count=1 -p 1 ./internal/redact/...`: ok
  (166 s).
- QEMU user mode, `qemu-mips-static`, the package's test binary (`GOARCH=mips GOMIPS=softfloat`),
  `-test.count=1`, `TZ=UTC`: PASS (about 8 minutes). arm64 and arm v7 were not run in this round.
- Fuzz, 60 s each, one at a time, `-parallel 2`: `FuzzScrub` (idempotence checked) 133,808 executions,
  `FuzzWriterChunks` 56,609, `FuzzScrubBytes` 54,572, `FuzzURL` 317,599, `FuzzAddrParsers` 321,292, `FuzzMAC`
  16,513: all ok, no new input in `testdata`. Before that, on `fabed8c`: the same six for 60 s each ok, then
  `FuzzScrub` for 180 s, which found the e-mail input after 104 s (the finding above, fixed in `118642d`).
- On `118642d`: `FuzzScrub` for 300 s: ok, 705,683 executions, no new input.
- `tools/analyse.sh gofmt vet staticcheck gosec gocyclo cleancode hermeticcheck`: ok (on `b90f527`; `gofmt`,
  `cleancode`, `hermeticcheck` again on `118642d`: ok). `tools/scan.sh tree`: ok on `118642d` with this text. It
  failed on `b90f527`: the fuzzer's e-mail text in the seed, which is why the seeds were rewritten (a fuzz finding
  with an address in it fails `scan:tree` of any gate until its file is rewritten or removed).
- No gate in this round (the machine was busy); the orchestrator's gate at the merge is the first on this code.


### 11.8 Fifth round, after the fourth independent check (2026-11-22, on `991541a`)

The fourth check failed with two majors (M1 not idempotent on a line over 64 KiB, M2 quadratic cost) and minors
m1-m3. Round 5 is narrow.

**M1: a second marker beside the marker the output ends in (`engine.go` `emit`, `e.dropped`).**
`token=<61,311 × 0>my_password:"…,<one-line certificate block> password: …email="… <38,414 × 0> v3o3a0cx`: the first
region ended in the pair's span at its cut; the next region's reading found the quoted value beginning before the
cut and wrote its marker beside the first (`token=[S][S]`, a second pass gives `token=[S]`), in all 4 profiles.
The claim of 11.7 ("a match that begins in dropped text") was too narrow: `e.dropped` now says the output ends in a
marker, which is also so when the region ends in a span, or wrote nothing after a muted value's marker.

**The two inputs of seed 29 (`engine.go` `scanAfter`, `readRaw`, `carryFrom`).** Both are open limit 1 of 11.7
(a region after a cut is read with input as its context, a later pass reads the output):
- `idem-long-s29-247706`: after the cut the next region's pair (`token=<block>"token":`) took the closing quote of
  the value the region before had masked; the output was `token="[S] "[S]`, read again as one quoted value. A
  region with context before it on its line (after a cut, after a block or a dropped token) is now settled with
  the **output** written before it on that line (`e.outLine`, at most a window, not begun inside a marker),
  as a later pass reads it. The reading with the input as context (the reading of `f8d9099`) is still made
  (`readRaw`, settled) and what it masks from the region's start on is masked too (`e.extra`; a span that began
  before the region is `under` the marker the output ends in and writes none). So nothing is masked less than
  before; if that reading leaves a block open from before the region, the region is read as before.
- `idem-long-s29-1066`: a pair (`secret":"…"`, no quote before the name) that the region before the cut found
  just after its cut was not found by the next region (less of the line before it: the quotes before it pair
  differently); a later pass over the shorter output reads the line in one region and masks it. The spans a cut
  region finds after its cut are now kept (`carryFrom`) and masked by the region that starts at the cut (not
  after tail mode, a block or a held line: that region does not start there).
Both minimised to their class in `TestRegionAfterCutKeepsTheMatchesOfTheOneBefore` (121 cut places of the
first form, 7 of the second). Over the 231 inputs of the check's `run-s11`, `run-s29` and the q12 plant run (4
profiles, the harness's needles): 52 not idempotent on `991541a`, **4 now (one input: `idem-long-s11-257865`, in all
4 profiles)**: `Authorization":"…` before the cut: the output after the cut reads `Authorization":"[S] [S]`, which a
pass over the whole line reads as one header value; the region after the cut, settled with at most a window of
output before it, does not see the line's start (quote parity). Open: limit 1 stays, narrower.

**M2: cost of many blocks on one line (`skip.go` `skipLine`, `blockBefore`, `lineStart`).** On a dropped line
`skipLine` looked for the line feed from the block's end for every block (the whole rest of the line each time),
and `blockBefore` walked the window before every block's end. Now, within one `process` call, the line feed is
looked for once (`e.nl`), the line start once (`lineStart`), and the walk of `blockBefore` is kept: it goes on
where it stopped, and a walk from a later window start goes on from the old one as soon as it stands where the old
one stood (the two walks are the same from there; a label the region's end may cut is read again). Figures (PC
amd64, loaded, best of 3): one-line EC key blocks (BEGIN line, `k`, END line) repeated, 1 MiB,
profile llm: 2.14 s on `991541a` in the test below (3.5 s in the check), **45-50 ms now**; 128 KiB 10-15 ms (ratio 3
to 5). Limit: input built so that the walk from a later window start never meets the old one (blocks nested in
bodies) still walks the window per block (a window per block, linear in the line, as on `991541a`).

**m1 (accepted by the orchestrator as the class of exception 2 of round 4).** `f8d9099` loses a block whose BEGIN
line stands in a header value and then withholds the stream; this code masks the body and writes the lines after
the END line. Same class as exception 2 (the base loses an END line, or here a block, and withholds what follows):
recorded, not changed.

**m2: test gaps.** Plant q2 (`merge` takes `until` from the winner) passed the whole suite; it fails
`TestMergedValueRunsAsItsOwnRule` now (a one-line block wins over the pair value it stands in, the value ends the
union at the cut: under q2 `,hunter7x;v7` was written). Plant q12 (`blockBefore` stops at the first BEGIN line even
when its block is closed) **is reachable**: on a held line that the text after the END line makes longer than a
segment the body of the next block was written clear; `TestBlockBeforeEndLinePassesAClosedBlock` (held line, after a
cut, held line too long; 4 profiles) fails under it (the plant applied to this round's walk).

**m3: `TestRepeatedPatternsLinear`** takes the best of three timings of 300 ms each (`bestScrub`), limit 32 (8 if
linear, 64 if quadratic). `TestBlocksOnOneLineLinear` (M2) uses the same: fails on `991541a` (ratio 43), passes now.

**Found from the int/2 gate (main's code): `://`, a one-digit local part, `@` and the domain `0.AA`** leaks an e-mail address on main (`f8d9099`-class e-mail rule
before `118642d`). This branch masks it (`://[REDACTED_EMAIL]`, 4 profiles). Seed: `f.Add` in `FuzzScrub` built at
run time (privscan reads the literal as an address); it fails with `detect_email.go` of `fabed8c`.

**Runs** (PC amd64, `GOMAXPROCS=2 nice`, `-p 1`): `go test -count=1 ./internal/redact/...` ok (42 s); `-race` ok (174 s);
`FuzzScrub` 120 s, `-parallel 2`: ok, 445,359 executions, no new input; `tools/analyse.sh gofmt vet staticcheck gosec
cleancode hermeticcheck gocyclo` ok; `tools/scan.sh tree` ok. No QEMU run, no gate.

**Tests added** (`round5_test.go`, `narrow_test.go`, `stream_test.go`): `TestNoMarkerBesideTheRegionsLastMarker`
(M1 input, 4 profiles; fails on `991541a`), `TestRegionAfterCutKeepsTheMatchesOfTheOneBefore` (seed 29; second form
fails on `991541a`, first form under a plant without `carryFrom`), `TestMergedValueRunsAsItsOwnRule` (q2),
`TestBlockBeforeEndLinePassesAClosedBlock` (q12), `TestBlocksOnOneLineLinear` (M2), the e-mail seed. `engine.go`
was split (`skip.go`: the skipping and `blockBefore`) for the file length limit.

### 11.9 Sixth round, after the fifth independent check (2026-11-22, on `8613134`)

**M-A (weaker than `f8d9099`: a short name after a marker): not changed in the code, the inputs are the exception
of 11.6, question back to the orchestrator.** All 19 values of the check's 15 `weak-*` dumps stand after a name
whose own text is `sig`, `key`, `auth` or `pass`, after a `[REDACTED_SECRET]` that the input holds (in a quoted name
that reaches back to an earlier quote, or through quote parity). These names are not secret names in the pairs rule
(4.1 point 2: `shortNames` are secret only in a query or on a header-like line). `f8d9099` masks the values only
because it reads the marker's letters as the name's: with the same input and `[REDACTED_EMAIL]` or `[MAC-01]` instead
of `[REDACTED_SECRET]`, or with no marker, `f8d9099` masks nothing either (`{"word auth":"v"}`,
`{"[REDACTED_EMAIL] auth":"v"}`, `{"[REDACTED_SECRET] word":"v"}`: masked only with the secret marker, whatever
the word). That is the exception as the ruling words it (secret only by the letters inside a genuine marker).
Masking them would mean reading marker letters as name text again: a first pass that writes `[REDACTED_SECRET]` inside
a name would then make the second pass mask more (the reason for 11.6). If the orchestrator wants them masked
anyway, the change is small (a name holding a `[REDACTED_SECRET]` is secret) but it gives up idempotence for such
names. The 11.6 wording is tightened; `TestNameAfterMarkerByItsOwnText` holds the forms whose own text is secret
(masked, 4 profiles).

**M-B (not idempotent, profile log: N zeros, an e-mail address whose domain runs into `secret`, `:v qv2x`, N 60,000-140,000).** After the cut the
e-mail address's local part reached back into the output already written (clear zeros). `scanAfter` settled the
region as if those bytes were under the address's marker: the name before `:` was the marker alone (empty own
text, no pair). The output holds the zeros clear, and a later pass reads `000…[REDACTED_EMAIL]:` as a header-like
name at the line's start and masks to the line's end. Now (`engine.go` `clipped`, `rescan.go`): the spans of a
region read by `scanAfter` are cut to the new text (a span inside the written output is gone, one that begins in it
begins at the region's start, `under`), in the first reading and in every round of `settle`; a span of a round that
a span of the region already holds whole is no finding (`uncovered`, else `settle` gave up). And the name may start
the line (*the test of round 6 for this, `TestLineStartNameAfterCut`, is held by the cut spans alone; the sixth
check showed `outBroken` was caught by no test; micro-round 7 adds `TestNameRunFromLineStartAfterCut`: a line of
markers longer than a segment, then `secret: v qv2x`; the name's own text is `secret`, at the line's start, so the
line is header-like and masked to its end. It fails with `outBroken` off, always set, or with `nameRun` always
false*): `outBroken` says whether the output line so far is one run of name characters and brackets; while it is,
the region counts as a line start for the header-like rule. `TestLineStartNameAfterCut` (81 lengths: 75 not
idempotent on `8613134`, 0 now).

**Quote parity (declared limit, wider than 11.8 said).** The check shows 8 inputs (`dump/idem-*`, 8 of 9 still) in
which a quote far before the cut, not only right before it, decides whether a later `name":"value` is a quoted
pair: a region after a cut is read with at most a window (4 KiB plus the longest needle) of context, so it cannot
know which quotes of the line before that window pair; a pass over the shorter output reads the line with other
cuts or whole, and pairs the quotes otherwise. Exact limit: on a line over 64 KiB, a pair whose name or value
is quoted, whose quoting depends on a quote more than a window before the region that holds it, is masked as the
quotes inside that window pair; the output is not a fixed point there. Not weaker than `f8d9099` (which has
the same window) in any input of the check or of this round's run. Not closed: it would need the quote state of the
whole line carried across cuts, in the same terms as each rule reads quotes.

**m-1: the marker guard in `noteOutput`.** *Corrected in micro-round 7:* round 6 removed it as unreachable;
that was wrong. When the window of `outLine` begins inside a marker, the rest of that marker (`ACTED_SECRET]`) is
no marker, and its `]` ends a name that runs through the markers after it to the line's start: on a line of
markers followed by `secret: v` after a cut, the region after the cut then read no header-like line, while a pass
over the whole line does. The guard is back (the window begins at that marker's `[`).
`TestNameRunFromLineStartAfterCut` fails without it.

**Differential run against `f8d9099`** (the check's harness `v5_test.go` with `redactold`, not committed; 10% of the
inputs with lines over 64 KiB; the 4 profiles in turn; every fifth input and every long one also through a Writer
in 5 chunkings):

| Code | Seed | Inputs (long) | Weaker | Not idempotent (long) | Writer differs | `f8d9099` not idempotent |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| `8613134` | 41 | 50,000 (5,000) | 6 | 7 (7) | 0 | 8,095 |
| this round | 41 | 50,000 (5,000) | 6 | 4 (4) | 0 | 8,095 |
| this round | 42 | 50,000 (5,000) | 10 | 3 (3) | 0 | 8,034 |

All 16 weaker inputs are the M-A class: the value stands after `sig`, `key`, `auth` or `pass` with a
`[REDACTED_SECRET]` in or before the name, that the input holds or that this pass writes (a needle, a block's marker)
and that `f8d9099` reads as the name's letters. The 7 not idempotent ones are the quote-parity limit. Also on the
check's own dumps: of its 9 `idem-*` inputs 8 are still not idempotent (quote parity), 1 is fixed.

**Runs** (PC amd64, `GOMAXPROCS=2 nice`, `-p 1`): `go test -count=1 ./internal/redact/...` ok (36-39 s); `-race` ok
(181 s); `FuzzScrub` 120 s `-parallel 2` ok, 554,977 executions, no new input; `tools/analyse.sh gofmt vet staticcheck
gosec cleancode hermeticcheck gocyclo` ok; `tools/scan.sh tree` ok (it failed on `8613134`: three literals of the 11.8
text, rewritten here). `engine.go` split again (`aftercut.go`) for the file length. No QEMU run, no gate.

**Cut spans (`clipped`, micro-round 7).** Two of its parts change no output in whole runs (the sixth check's plants
P14 and P16; here 20,000 long inputs of the check's generator, 4 profiles, the same output with either removed): the
dropping of a span that ends before the region (`emit` and `settle` pass over such a span; dropped, it cannot end
before it begins once cut) and the change of a cut MAC address into a secret marker (the region read with its
input as context already masks every MAC that crosses its start). Both are kept as guards of the span's form;
`TestClippedSpans` holds the contract.

**Micro-round 7 runs and plants** (PC amd64, `GOMAXPROCS=2 nice`, `-p 1`): tests ok (36 s), `-race` ok (175 s),
`FuzzScrub` 120 s ok (578,811 executions, no new input), `analyse.sh` (7 analysers) ok, `scan.sh tree` ok. Plants,
each against the whole package: P2, P11, P13 and the guard of `noteOutput` off fail
`TestNameRunFromLineStartAfterCut`; P14 and P16 fail `TestClippedSpans`.

**Quote parity, size (micro-round 7):** in that class a second pass can mask a large part of a long line: up to
117 KB in the check's `idemlong-64-14317`.

**Cost (not changed, recorded; corrected in micro-round 7):** linear; up to about 6 times `f8d9099` at 1 MiB
(`password=x ` repeated, profile log: 823 ms against 138 ms, the sixth check), not 4 times as first written here (that was the figure on the fifth check's patterns (`TestCost` of the
fifth check: blocks, nested blocks, END/BEGIN chains, e-mail runs, quotes, `?token=`, markers, needles, zeros; 64 KiB to
1 MiB)). A region after a cut is read twice (the output-context reading and the input-context one).

## Quarantine of the idempotence check of FuzzScrub (2026-11-21, owner's decision)

Known fault: on some inputs `Scrub(Scrub(x))` differs from `Scrub(x)`; the second pass masks more
(first seen with a token followed by three dotted groups of four digits). `FuzzScrub` found such inputs at random and failed the
gate of unrelated packages. The fix C-04b-1 failed its third independent check with three inputs
on which it left clear what this code masks, and is held. The owner decided to switch off this one
check (`scrubTwiceQuarantined` in `stream_test.go`) until log masking is redesigned (C-04b).

- Unchanged: the scrubber itself; the needle and e-mail checks of `FuzzScrub`; the idempotence
  check of the directed stream test; every other fuzz target.
- Lost while quarantined: row FZ-01 of the plant table above ("marker protection off → not
  idempotent") is no longer caught by the fuzz target; `TestMarkerLookalikes` still covers the
  marker forms.
- Callers must not rely on a second pass giving the same text. One pass never shows a planted
  secret in the fuzz runs so far.

On the branch `pkg/C-04b-1` the quarantine is removed (11.7): `FuzzScrub` checks idempotence again.
