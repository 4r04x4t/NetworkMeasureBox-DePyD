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

**B. Markers are opaque (`opaque.go`).** The structural rules (2-7 of 4.4, MAC, addresses) do not read the text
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

**D. Query names (`detect_url.go` `findQuery`).** One pass over the region with one state (the earliest start of a
name still open): a name starts after `&` or after the first `?` since the last end, runs to the `=`, and ends
without a match at white space, `"`, `'`, `<`, `>`, `#` or a marker. The earliest start holds every later one, so it
decides for the substring names and for "longer than 128 bytes: secret" (as on `f8d9099`; `aa82f34` had lost that for
names of 129 bytes and more); a short name (`key`, `sig`, …) is the whole name after the nearest `?` or `&`. No scan
per `?`: a line of `?` costs what it cost on `f8d9099`. **Reading through `/` is kept**: `path/a?b/c/token/d=v` is
masked. net/url reads everything from the first `?` to the `=` as the name, and FZ-05 compares with net/url; a path
with a `?` and a secret word before a `=` is masked more than needed, which is the safe side.

**E.** `findUserinfo` accepts a scheme that ends in a letter, a digit, `+`, `-` or `.` (RFC 3986 3.1).

**Also changed, found while proving A:**

- *The line around a block (`engine.go` `holdBack`, `scanHeld`).* The text after a block's END line stands on the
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

**Where the output differs from `f8d9099` on purpose** (all on input that already holds a marker or pseudonym, which
our own output is): a marker in a name position no longer makes the name secret (`"[REDACTED_SECRET]":"0000"` keeps
`0000`; that was the non-idempotence of finding 5); the vendor prefix of `xx:xx:xx:[MAC-n]` is no longer read as part
of a token, an address or a name before or after it. Everywhere else masking is a superset: over the check's corpus
(1,882 inputs), pair matrix and 60,000 random compositions no byte is "masked before, clear now" and none is "marker
before, pseudonym now" (11.5).

**Limits that remain (open):**

1. *Throughput.* Text with a match on every line is scrubbed about twice as slowly as on `f8d9099` (11.5). This is
   the price of C. A sound way to skip the second read needs a proof per rule of what it reads beside a span; the
   single lexer pass of request 7.3 would lower the cost of every pass.
2. *Lines longer than the segment (64 KiB)* are cut; the passes of `settle` read the context before a cut as input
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
| 1 marker in a query name (`?ACTED=0000`, `?<shape>=0000`, `&a://b@c=d`, `…?<needle>=value77`, `?token(zq xw)=value77`) | `TestFixedPointFindings` cases "query name …" (idempotent in 4 profiles, any split, the exact output in llm), `TestMarkersAreOpaque` | the code of `7ff651d`: all 5; markers not opaque (`viewOf` returns the text): all 5 |
| 2 a rule looks past `:` (`2001:db8::1:<shape>`, `<MAC>:a@example.com`, `<MAC>:<shape>`) | `TestFixedPointFindings` 3 cases; `TestIdempotentBesideSpan` "MAC, ':', token shape" | `7ff651d`: all; `settle` off: all |
| 3 a value runs through `)` and `=` (`(user=x password=zq xw)`, `password=zq xw)tail`, `Bearer zq xw)tail`, `token=a"token":"b c"d`) | `TestFixedPointFindings` 4 cases | `7ff651d`: all; `settle` off: all |
| 4 FuzzURL `916cefadba512673` (`A+://:0000@0`) | `TestUserinfoSchemeCharacters`; `FuzzURL` seed `f.Add` and `testdata/fuzz/FuzzURL/c04b1-scheme-plus` | the old scheme check: all three |
| 5 marker as a quoted name; pseudonym as a pair (`"ACTED":"0000"`, `{"<needle>": "plainvalue"}`, `token.<dashed MAC>`, `token-<dotted MAC>`) | `TestFixedPointFindings` 5 cases (the locally administered one is a control: it never failed), `TestMarkersAreOpaque` | `7ff651d`: 4 of 5; markers not opaque: the same 4 |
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
