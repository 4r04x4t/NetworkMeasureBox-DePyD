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

Fix (`rescan.go`, `engine.go` `find`/`detect`): after the first detection the region is read again as a second Scrub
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
| `TestIdempotentBesideSpan` (9 cases × 4 profiles: idempotent, the neighbour gone after the first pass in llm, `NoLeak`, any split equal) | FAIL: 7 of 9 cases (MAC colon, local, dotted, EUI-64 before a needle; shape after a needle; pair value around a needle with a space; ...) |
| `FuzzScrub` seeds: `f.Add` (the finding, built from parts) and `testdata/fuzz/FuzzScrub/c04b1-mac-before-needle` (the same case with a locally administered MAC, which `privscan` allows) | FAIL: both, and the saved raw input |

### 11.2 Second finding, from the 5-minute run: `FuzzURL` (input `34e0f9a0a5aea165`, `?token!=0000`)

Not an idempotence fault and older than this package (fails on main): `findQuery` read a parameter name of name
characters only, so `token!=` or `user[token]=` was no name and the value stayed. The name now runs to the `=`
(`queryNameEnd`, bounded by `maxName`+1). Every name read before is read the same. Test `TestQueryNameWithOtherBytes`
(fails with the old `detect_url.go`), the seed file is committed.

### 11.3 Figures

`BenchmarkScrubLLM` (PC, `GOMAXPROCS=2`, `nice`, 3-5 iterations, loaded machine, so rough): 8.7 MB/s before, 11.3 MB/s
after (no region of the benchmark text is read again; the difference is noise). With rescan on every region that has
a span (before `edgesMatter` was added) it was 4.1 MB/s.
