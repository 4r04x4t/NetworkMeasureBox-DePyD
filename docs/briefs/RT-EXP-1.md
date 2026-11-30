# Brief RT-EXP-1: reports and exports on the router

Package RT-EXP-1 on `pkg/RT-EXP-1` from int/2 `fe5c8a9`. Analyst's brief, no code. Owner's request (2026-11-30):
"Reports and exports" for the router build. Target: TP-Link TL-WR1043ND v1 (MIPS 24Kc 400 MHz, big-endian,
soft-float, 32 MB RAM, 8 MB flash, OpenWrt 22.03), `nmbd` under ujail as uid 372 with seccomp, GOMAXPROCS 1,
soft memory limit 5 MiB, every file it writes at most 16 KiB.

What this package adds to what the image measures: nothing new is measured. It lets the owner take the
measurements off the router: the speed test rows, the outages and the per-minute ping summaries as CSV (speed and
outages also as JSON lines) for a chosen time range, and a report page with the figures per day for 1, 7 or 30
days. Everything is read-only.

**Two findings the orchestrator needs before any code (section 6):**

1. `BUDGET_STRIPPED` breaks with the next 1,360 bytes of code, whoever adds them. The text segment of int/2's
   nmbd ends 1,360 B below a 64 KiB boundary; the file grows in 64 KiB steps; one step is 5,570,751 B, 191 B over
   the budget of 5,570,560. A probe of this package's size made two steps (5,636,287 B).
2. The xz room (37,528 B by the gate's figure) is not enough for this package and its two sibling packages
   together. Estimate for this package alone: 26 to 34 KB. Hence the split of section 11.

## 1. Reading table

Read on 2026-11-30. "Whole" means first to last line. What was **not** read is listed at the end of the table;
it is not claimed.

| Source | Lines | Taken |
| :--- | :--- | :--- |
| `docs/briefs/RT-WEB-1.md` | 1-281, whole | server limits, peer rule, Host rule, CSP, `resultsGate`, budgets, parity table form; R1, R10, R12, R14 |
| `docs/briefs/S-01r.md` | 1-168, whole | session on every route, Origin rule for POST, plain HTTP (D5), what a stolen session can do today; R13, R14 |
| `docs/cli/nmbd.md` | 14-120, 269-294, 385-440, 512-582, 628-744; headings of the rest | file formats of the stick (minute files, outage files, result ring, usage), CLI rules and exit codes; R2-R4, R17 |
| `internal/web/lite`: `routes.go`, `server.go`, `stream.go`, `respond.go`, `request.go`, `auth.go` | whole (230, 330, 179, 245, 335, 48) | route table with `open` flag, query rule (word characters, `_`, `,`; at most 4 parameters), 2 KiB buffers, 10 s write timer, stream slot pattern; R9-R12 |
| `internal/routerd`: `web.go`, `webresults.go`, `measurefiles.go`, `resultscli.go`, `outage.go` | whole (332, 62, 269, 189, 455) | wiring seam (`lite.Source`), the gate pattern, file names `pm-YYYYMMDDTHH[-n].txt` and `outages-YYYYMM[-n].txt`, 9 parts, how the recorder opens the stick, the client pattern of `--results`; R2-R8, R17 |
| `internal/probe/minute/format.go` | whole | `ParseLine`, 14 fields, `-` for not measured, `LineMax`; R4 |
| `internal/probe/outage/row.go` | 1-35 | the outage row's members; R3 |
| `internal/speedstore`: `row.go`, `page.go`, `ring.go` | whole | 54 members, `Rows(after, limit)`, ring 64 x 16 KiB, a line at most 4 KiB, store lock; R2, R8 |
| `internal/statefile`: `read.go`, `reader.go`; function list of the package | whole / names | `Dir.Read` reads one whole file up to `MaxBytes` (no streaming read, no listing); D2 |
| `internal/speedstore/mount.go` | 1-80 | the stick is used only when it is another device and vfat |
| `internal/config/speedconf`: `speedconf.go` 70-110, `keys_gen.go` 70-95, `types.go` (float parser by name) | as given | `[isp] contract_*`, `guaranteed_*` are known key names, not read today; R19 |
| `spec/config/keys.json` 1195-1215, 1255-1266; `migrate-example.json` whole; `rules.json` 39-48 | as given | 0 = not set; the example's five `[isp]` values and `isp.example_values_confirmed`; R19, R20 |
| `tools/router/build.sh` | 60-80, 100-162 | budgets and how they are measured (section 6) |
| `tools/router/files/etc/init.d/nmbd` | 118-145 | limits: `nofile` 64, `fsize` 16 KiB, `data` 9 MiB; the jail has no mount namespace |
| `web/pages.json`, `web/budgets.json`, file list of `web/`, `tools/webbuild/check.go` rules (grep) | whole / names | a page is `pages/<id>/page.js` with topics; pages may not call `fetch`, timers or `location`; 125 text keys per language |
| `cmd/nmbd/main.go` | 35-100, 120-265 (grep) | one mode per run, help text compared byte for byte with the manual; R17 |
| Python `nmb/report/csv_export.py` | 1-429, whole | columns, range forms, `_safe`, streaming of the ping CSV; R1-R8, R15 |
| Python `nmb/report/metrics.py` | 1-696, whole | availability, ping and speed figures, required speed, verdict; R18-R22 |
| Python `nmb/report/status_codes.py`, `cli.py` | whole (75, 106) | `speed_scope` (LAN test), `--json-summary`, `--csv-dir`, `--window` |
| Python `nmb/web/server.py` | 490-600 | routes, 31/120 day limit, file names, `Content-Disposition`, 60 s socket timeout |
| Python `tests/test_csv_exports.py` | 1-128, whole | range, column order, formula test (comparison vectors, section 8) |
| Roadmap (`docs/DEPYTHONIZATION_ROADMAP.md`, Python repository) 4.4, 4.4A, 4.17 | 146-176, 304-311 | 4.4A points 4, 5, 6, 7, 10; R23-R25 |
| Roadmap: Generic First, Quality Bar 1-9, fault register, 6B.5, 6B.7, 6B.8 | 542-557, 572-620, 873-883, 900-930 | portable core, no float need, security list (QB 7), no site data (QB 8), manual entry (6B.7), spec first (6B.8) |
| `NATIVE_WORK_PLAN.md` 2.1-2.3, 3.4 | 28-75, 170-183 | roles, rules, rows R-01 to R-05 |
| `KNOWN_PYTHON_FAULTS.md` | 140-155; entries KF-0033, KF-0034, KF-0035, KF-0104, KF-0105, KF-0106, KF-0111, KF-0120 (their text); grep of "csv, export, report" over the file | section 2 and 8 |
| `docs/requirements/BY_PACKAGE.md` 845-880, 1458-1475 and the register text of the 33 ids named in section 2 | as given | requirement ids of R-01, R-02 this subset answers |
| OWASP "CSV Injection"; RFC 6266 (section 10) | fetched today | R15, R16 |

**Not read** (the skill asks for them; the orchestrator decides whether a second pass is needed): Phase 0 past
its first table (roadmap 635-720), porting plan 7D, `docs/TESTING.md` beyond the rows 161 and 298 found by
grep, the F-04 contract briefs, `internal/routerd/routerd.go` and `status.go` (only grep), `internal/web/login`
(only through `lite/auth.go` and brief S-01r), `tools/webbuild` beyond its rule list, and the Python files of
the features left out (`dossier.py`, `svg_charts.py`, `llm_bundle.py`, `smtp.py`, `invasive_logger.py`,
`crash_trap.py`, `tests/test_dossier.py`): of those only the head comments and sizes.

## 2. Requirements trace

Ids are this package's (`RTEXP-Rn`), as RT-WEB-1 did; the register ids they come from are named. Every id has
one named test; a test name is binding for the implementer. Part: **a** = RT-EXP-1a, **b** = RT-EXP-1b (section 11).

| Id | Part | Requirement | Source | Test |
| :--- | :--- | :--- | :--- | :--- |
| R1 | a | Three exports: speed test rows, outages, ping minutes; each as CSV, speed and outages also as JSON lines | task; REQ-WP-0109, REQ-CL-0015 | `TestExportRoutesExist` |
| R2 | a | Speed CSV: the Python header, same names, same order (44 columns), nothing moved; a value the row lacks is empty | `csv_export.py` 172-181; REQ-RE-0296, REQ-CL-0014, REQ-CL-0008 | `TestSpeedHeaderIsThePythonHeader`, `TestSpeedRowVector` |
| R3 | a | Outage CSV: the Python header (14 columns), then the router's facts appended | `csv_export.py` 357-360; REQ-CL-0191 | `TestOutageHeader`, `TestOutageRowVector` |
| R4 | a | Ping CSV: the Python header (19 columns), then the router's four counts and the RFC 3550 jitter appended | `csv_export.py` 135-140; REQ-CL-0014 | `TestPingHeader`, `TestPingRowVector` |
| R5 | a | A value that was not measured is an empty cell, never 0; a measured 0 is 0; a minute's loss figure exists only when `sent` > 0 | KF-0034; REQ-RM-1153, REQ-RE-0298, REQ-CL-0152, REQ-CL-0202 | `TestNotMeasuredIsEmpty`, `TestMeasuredZeroIsZero` |
| R6 | a | Every time states its zone: ISO times end in `Z`, a `time_zone` column says `UTC` | KF-0035; REQ-RM-1154 | `TestTimesCarryTheirZone` |
| R7 | a | Range: `from`, `to` (a UTC date `YYYY-MM-DD` or `YYYYMMDD`, or epoch ms of 13 digits) or `days` / `hours` (whole numbers); defaults as Python (ping and outages the last 24 h, speed everything); the ping export covers at most 31 days per request; bad input is 400 and reads nothing | `csv_export.py` 31-63, `server.py` 524-533; REQ-RE-0297, REQ-CL-0017, REQ-CL-0172 | `TestRangeForms`, `TestRangeRefused`, `TestPingRangeIsCut`, `FuzzParseRange` |
| R8 | a | Streamed row by row from the text files: one source file (at most 16 KiB) in memory at a time, nothing of the whole answer kept; the heap an export adds stays under 96 KiB | task; KF-0111; REQ-CL-0142, REQ-CL-0151 | `TestExportMemoryIsBounded` (31 days of fixture files, heap sampled per file) |
| R9 | a | Measuring first: one heavy read at a time in the whole daemon; after each file a pause of twice the time it took (20 ms to 500 ms); a yield every 16 rows; no work while a speed test runs | task; RT-WEB-1 R15; 4.4A-7 | `TestOneExportAtATime`, `TestExportPausesBetweenFiles`, `TestExportWaitsForSpeedTest`, `TestProbeTicksDuringExport` |
| R10 | a | A client that stops reading is cut by the write timer (10 s per write), and no export lasts longer than 15 minutes; its slot is free again | KF-0111; REQ-CL-0142 | `TestStalledDownloadIsCut`, `TestExportTotalTimeBound` |
| R11 | a | A download that ends early is seen as failed: HTTP/1.1 answers are chunked and the last chunk is sent only after the last row | D4 | `TestTruncatedExportHasNoLastChunk` |
| R12 | a | Honest about what is missing: without the stick the export holds what is in memory (ping: the RAM file's minutes; outages: this run's rows; speed: the memory ring) and says so in the header `X-NMB-Store: memory`; a file with an unknown header or a line that does not parse is skipped and counted in `X-NMB-Skipped` (a trailer field) and in the record | nmbd.md 269-294, 385-394; RT-WEB-1 R12 | `TestExportWithoutStick`, `TestBadLinesAreSkippedAndCounted`, `TestUnknownHeaderIsRefused` |
| R13 | a | Every export and the report need a session; they are GET and HEAD only; nothing of them is open | S-01r R5 | `TestEveryRouteNeedsSession` (existing, walks the table), `TestExportHeadReadsNothing` |
| R14 | a | An export changes nothing: no file is written, no setting, no state on the stick | task | `TestExportWritesNothing` (a stick fake that fails every write call) |
| R15 | a | No text cell can act as a formula or break the row: section 5.2 | KF (CSV formula injection); REQ-CL-0018; OWASP | `TestFormulaCells`, `TestCellQuoting`, `FuzzCell`, `TestStickLineCannotInjectACell` |
| R16 | a | The file name and `Content-Disposition` are built from parsed numbers and fixed words only; no byte of the request reaches a header: section 5.3 | task; RFC 6266 | `TestDispositionIsFixedForm`, `FuzzExportRequestHeaders` |
| R17 | a | `nmbd --export speed\|outages\|ping [--from D] [--to D] [--days N] [--hours N] [--jsonl]`, as root, prints the same bytes as the web download to stdout through the daemon (verb `export.page`, root component only); exit codes as `--results` | task; 6B.7 | `TestExportCLIEqualsWeb`, `TestExportVerbCallers`, `TestHelpMatchesReference` (existing) |
| R18 | b | `GET /api/report?days=1\|7\|30[&end=YYYYMMDD]`: one small JSON summary (at most 8 KiB) with the figures of section 4.4 per UTC day and for the whole period | task; `metrics.py`; `cli.py` 54-74 | `TestReportVector`, `TestReportAnswerIsSmall` |
| R19 | b | Speed against the contract only when a contract speed is set (`[isp] contract_down_mbps`, `contract_up_mbps` above 0), the required speed is the guaranteed speed when set, else 80 % of the contract; a direction not measured is not failed; the example's five `[isp]` values unconfirmed count as not set | KF-0033, KF-0120; REQ-RM-1152, REQ-CL-0176, REQ-CL-0200 | `TestNoContractNoShare`, `TestGuaranteedBeatsEightyPercent`, `TestExampleValuesAreNotAContract` |
| R20 | b | Nothing measured is no figure: availability, loss and compliance are absent (the page shows "--"), never 100 % or 0 % | KF-0104; REQ-CL-0126, REQ-CL-0127, REQ-CL-0153 | `TestUnknownIsAbsent` |
| R21 | b | A test against a server with a private or link-local address is a LAN test: listed in the counts, left out of the line's speed figures and shares | KF (LAN tests); REQ-CL-0133 | `TestLANTestIsNotTheLine` |
| R22 | b | The report is built off the daemon's loop under the same gate as R9, at most once per period and day; finished days are kept in memory (at most 35 days), so a second view reads only today's files | 4.4A-7 ("computed once and cached") | `TestReportBuildIsGated`, `TestFinishedDaysAreNotReadAgain` |
| R23 | b | Page `/report` as its own module with a real address, loaded on demand, DOM updated in place, export links with a range chooser | 4.4A-1, 5, 10 | `ui.test.mjs` "report page", `TestShellForPageAddresses` (existing, extended) |
| R24 | b | Every new text by key in all 11 languages; logic reads codes only | 4.4A-6; skill nmb-ui-text | `webbuild -check`, `TestRealSourcesBuildCleanAndDistIsFresh` (existing) |
| R25 | a+b | Budgets hold: UI budgets of `web/budgets.json`, `BUDGET_XZ`, load-writable segment; figures of section 6 are re-measured and written into the notes | 4.4A-2 | `TestBudgetIsEnforced` (existing), `router:size`, `router:mem` |
| R26 | a | No floating point on the export path (soft-float CPU): milliseconds, Mbit/s and percentages are made from integers | Generic First 4, 7 | `TestExportUsesNoFloatFormatting` (source test on the package's imports and calls), `BenchmarkPingFile` |
| R27 | a+b | No personal or site data in code, tests, vectors and manual: reserved addresses and names only | Quality Bar 8 | `tools/scan.sh` (gate) |

Register ids of R-01 and R-02 that this subset does **not** answer, with the reason, are in section 3.2; they stay
open for R-01 and R-02 of the full build.

## 3. Behaviour: what is ported, what is left out

### 3.1 Ported from Python

**Exports** (`nmb/report/csv_export.py`, routes of `nmb/web/server.py` 510-592).

- Addresses: `/api/export/speed.csv`, `/api/export/speed.jsonl`, `/api/export/outages.csv`,
  `/api/export/outages.jsonl`, `/api/export/ping.csv`. Python has eleven aliases (`/export/csv`,
  `/api/export/speedtests`, ...); the router has one address per file, under `/api/` (roadmap 4.4A point 10).
- Range: as R7. Python also takes an ISO time with `:` and `+`, and fractions for `days` and `hours`; the
  router's request reader takes word characters only (RT-WEB-1 section 6), so those two forms are left out and
  epoch ms covers them. The reader's value rule gains `-` (for `YYYY-MM-DD`); nothing else changes in it.
- Speed CSV: 44 columns of Python in its order. From the row: times, trigger, status, engine, colo, connection
  type, client addresses, speeds (Mbit/s, two decimals), ping and jitter (ms), loss, bufferbloat, loaded
  latency, server id, name, host, location, result address, error, row id, run start, duration, interface, bound
  address, retransmits, TCP window, version, box mode, client address source, server address, setup codes.
  `down_pct_of_offered` and `up_pct_of_offered` only with a contract speed (R19) and never for a LAN test.
  `servers_all` is empty (Fast.com only; the router has iPerf3).
- Outage CSV: `outage_id` (the id of this run, empty for a row read from a file: the files carry none),
  `start_time_iso`, `end_time_iso` (`ONGOING` for the open one, as Python), `start_ms`, `end_ms`,
  `duration_sec`, `cause`, `cause_kind`, `counted_sec`, `own_action_sec`, four setup codes; appended:
  `duration_src`, `lost_timeout`, `lost_unsendable`, `not_measured`, `end`, `resumed`, `clock_step`, `clock`,
  `time_zone`. An outage belongs to the range when it overlaps it (Python's rule); the files are per start
  month, so the month before `from` is read too.
- Ping CSV: `timestamp_iso`, `timestamp_ms`, `target_id` (empty: the router has no target table),
  `target_addr`, `target_label` (empty), `sent`, `lost`, `loss_pct`, `rtt_min_ms`, `rtt_avg_ms`, `rtt_p95_ms`,
  `rtt_max_ms`, `jitter_ms`, `target_role` (`Public DNS` for a target of today's list, else empty), `time_zone`,
  four setup codes (empty: the router records no setup history); appended: `lost_timeout`, `lost_unsendable`,
  `not_measured`, `dropped`, `jitter_rfc3550_ms`.
- Limits: the ping export is cut to the last 31 days of the asked range, as Python does without a login
  (Python gives a logged-in admin 120 days; question 2).

**Report** (`nmb/report/metrics.py`, `cli.py --json-summary`): section 4.4.

**Python is wrong, the router does the intended thing** (Quality Bar 6):

| Python does | Correct, done here | Source |
| :--- | :--- | :--- |
| `_safe` guards a text cell that starts with `=`, `+`, `-`, `@`, tab or CR. It misses a line feed, the full-width forms `＝ ＋ － ＠`, and a trigger after leading spaces | section 5.2 | OWASP; `csv_export.py` 66-71 |
| The ISP column of the speed CSV is the configured ISP name for every row | the row's own `isp_name` (what the test saw), `LAN` for a LAN test, else empty | KF "ISP name taken from the settings"; `csv_export.py` 219 |
| The ping summary's "minimum" is the smallest minute **average** and the "maximum" the largest average | minimum of the minutes' minima, maximum of their maxima | `metrics.py` 444-451 |
| Availability divides the outage time by the whole window, also when the probe did not run for part of it (a box that was off counts as up) | divided by the observed time, and the coverage is shown (question 1; default: observed time) | `metrics.py` 365-368 |
| Speeds and milliseconds go through floats and `round()` (ties to even on the binary value) | integers, half up; milliseconds exact with three decimals. Differences from Python: at most one unit in the last place; the comparison vectors of section 8 name each | R26 |
| The speed CSV is built whole in memory | streamed as the ping CSV (KF-0111 for all three) | `csv_export.py` 184-246 |
| Speed rows newest first | oldest first: the order of the files, which a stream can keep. Columns are fixed by policy, the order of rows is not | `csv_export.py` 189 |

### 3.2 Left out on the router, and why (parity table)

| Python feature | Router | Reason | In its place |
| :--- | :--- | :--- | :--- |
| HTML dossier with charts (`dossier.py` 1,674 lines, `svg_charts.py` 549): `/dossier`, `--html` | none | templates, texts and the chart code in 11 languages would not fit the 37 KB of xz left; R-03 owns it | the report page shows the same figures as a table, in the browser |
| PDF | none (Python has none either: its dossier is HTML, printed by the browser) | - | the browser prints the report page; a print style sheet is not part of this package |
| Detailed CSV (`;`, BOM, words, status code 1-14) | none | needs the status code list and its texts (R-01, `spec/` codes not written yet) | the plain speed CSV has every value it is made from |
| SLA verdict (`COMPLIANT`, `DEGRADED`, `BREACHED`), `sla_compliance_pct` as a verdict | compliance share only (R19); no verdict word | the thresholds are R-01's to specify (KF "official" wording); the router has no port checks | question 4 |
| Events CSV | none | the router keeps no event table (its log is the system log) | - |
| Own-action windows: `cause_kind`, `counted_sec`, `own_action_sec` | `cause_kind` empty (not known), `counted_sec` = `duration_sec`, `own_action_sec` empty | nmbd on the router records no own-action window (`internal/ownaction` is not wired) | KF-0106 and REQ-CL-0132, REQ-CL-0191 stay open for R-01, R-02 |
| Effective end of an outage left open by a stopped probe | not needed | the router's detector ends such an outage itself (`end: probe_stopped`) | the `end` column |
| Setup codes per row and minute (4.29) | speed rows: as stored; outages and minutes: empty | the router records no setup history | REQ-RM-0199 stays open |
| Median, standard deviation and p95 over all minutes; 15-minute time series | mean, minimum, maximum, and the worst minute's p95 | they need every minute in memory (43,000 a month) | per-day rows |
| E-mail of the report, LLM bundle, diagnostic logger | none | SMTP needs TLS (no `crypto/tls` on this target); R-04, R-05 | - |
| `--csv-dir`, default report file in the data folder | none: the CLI writes to stdout | nothing is written by an export (R14); root redirects stdout | `nmbd --export ping --days 7 > file` |
| Compressed download | none | no compressor is linked (the UI is stored compressed); gzip's writer costs flash | plain text, about 0.45 MB per day of ping minutes |
| Public results without a password | none | owner decision A: nothing without a login | - |

## 4. Design

### 4.1 Packages

- **`internal/export`** (new, portable, no build tag, imports no `net`): `Range` and its parser; the cell writer;
  the three row writers (speed, outage, ping) for CSV and JSON lines; `Plan` (kind, range, store) with
  `Next(cursor) (rows []byte, next Cursor, done bool, err error)`, which reads **one** source file through the
  small interface `Files` (`Read(name string) ([]byte, error)`) and returns its rows in the range; `Gate`
  (R9, R10). No goroutine of its own.
- **`internal/export/report`** (part b): the day table and the summary's JSON form; pure functions over parsed
  minutes, outage rows and speed rows.
- **`internal/routerd/export.go`** (new): wiring. `Files` for the stick (the `DataPlace` and `OutageConfig.Stick`
  openers that the recorder uses, opened anew for every file, as the recorder does), the memory fallbacks, the
  verb `export.page`, the record members `export_state`, `export_runs`, `export_skipped`, `export_cut`
  (non-zero ones only), the gate's `speedBusy` (the runner's `Status.Running`).
- **`internal/web/lite`**: `export.go` (new): the five routes, the chunked writer, the trailer; `routes.go`: five
  table rows and, in part b, `/api/report`; `request.go`: `-` in a query value; `server.go`: `Source.Export`,
  `Source.Report`.
- **`internal/routerd/exportcli.go`** (new) and `cmd/nmbd`: the client of `--export` (pattern of `resultscli.go`).
- **`web/pages/report/page.js`**, `web/pages.json`, `web/i18n/*.json`, `internal/web/lite/view.go` (topic
  `report`), `tools/webbuild` test copies (part b).

### 4.2 Decisions

**D1. The daemon reads, never a root process.** The files on the stick are written by uid 372 and are "as
trustworthy as the stick" (nmbd.md 398-400). A root client that parsed them would carry that risk into root. So
`--export` asks the daemon page by page (`export.page`, root component only, as `speed.results`) and prints what
it gets after checking it (printable ASCII, UTF-8 and line feeds only; every other byte ends the command with
`export_bad_answer`). The web path and the CLI use the same `Plan`, so they give the same bytes (R17).

**D2. One file at a time, with `Dir.Read`.** The file names are known from the range (hour, month, slot), so no
directory listing is needed: a name that is missing is skipped. `Dir.Read` returns a whole file; every file is at
most 16 KiB (procd's `fsize`), so "one whole file" is a fixed bound, not the whole data. Measured memory need per
step: the file (16 KiB), `Dir.Read`'s own buffer (16 KiB), the rows of the answer (at most about 24 KiB for a
minute file, 1.5 times its text), a 4 KiB writer. `Dir.Read` allocates anew each time; at one file per 60 ms or
more that is at most 0.6 MB of garbage per second, which the collector handles within the 5 MiB soft limit. A
read into the caller's buffer (`Dir.ReadInto`) would halve it; that is a change of statefile's contract and is
listed under Blocked (section 10), not used here.

**D3. Speed rows come through the store, not from the slot files.** `Store.Rows(after, 16)` already pages by id,
decodes strictly and answers from memory when there is no stick. It holds the store's lock for the read of the
slots it needs; RT-WEB-1 bounded that by `resultsGate`. The export gets a third share of that gate (one page of
16 rows per 250 ms), so the daemon's loop can wait for at most one more slot read per 250 ms. The whole ring
(1 MiB, at most about 1,000 rows) takes about 16 s. No change in `internal/speedstore`.

**D4. Chunked transfer.** A CSV has no end marker, and Python's download (`Connection: close`, no length) looks
complete when it was cut. The router sends `Transfer-Encoding: chunked` to an HTTP/1.1 client: one chunk per
source file, the terminating chunk and the trailer (`X-NMB-Skipped`, `X-NMB-Rows`) only after the last row. On an
error after the first byte (stick pulled, timer, 15 minutes) the connection is closed without the last chunk; the
browser shows a failed download. An HTTP/1.0 client gets the body ended by the close, as Python does. HEAD
answers the headers and reads nothing.

**D5. The gate (measuring first).** One token for the whole daemon: an export from the web, one from the CLI, or
a report build. A second asker gets `503 busy` with `Retry-After: 5` (CLI: `nmbd: export_busy`, exit 1). Before
each file the holder waits for: the pause owed (twice the time the last file took on the monotonic clock, at
least 20 ms, at most 500 ms: a duty cycle of at most one third), and the end of a running speed test (looked at
every second, at most 120 s, then the export ends as failed: an iPerf3 run is CPU-bound on this board and an
export beside it would lower the measured speed). Inside a file the writer calls `runtime.Gosched()` every
16 rows: with GOMAXPROCS 1 a goroutine that became ready (the probe's send tick, its receive) then runs within
well under a millisecond instead of waiting for the 10 ms preemption. All waits are on the daemon's clock
(`clock.Clock`), so the tests use the fake clock.

**D6. Time and CPU, estimated (not measured on the device).** A minute file is about 13 KiB for the four
targets (nmbd.md 274). Parsing and formatting it is integer work only; estimate 15 to 30 ms on the 24Kc (the
factor PC to 24Kc is taken as 10 to 30, from S-01r D1's SHA-256 figures: 832 ns on the PC, about 7.5 us
estimated on the 24Kc). With D5's pause: about 90 ms per hour of data. A day: 24 files, about 2 s, 0.45 MB of
CSV. 31 days: 744 files, about 70 s, about 14 MB. The implementer measures the per-file time with
`BenchmarkPingFile` on the PC and under `qemu-mips-static` and writes both into the notes; only the owner's
device gives the real figure (section 9).

**D7. The report is built in the background and remembered (part b).** A month is 744 minute files; no request
may wait 70 s under a 10 s write timer. `GET /api/report` answers at once: `200` with the summary when the day
table holds every day of the period, else `202 {"state":"building","done":n,"of":m}` and starts one build (under
the gate; a build nobody waits for still finishes and stays in memory). Pages may not use timers or `fetch`
(webbuild rules), so progress goes the way every live value goes: the record gets `report_state`, `report_done`,
`report_of`; `view.go` makes the topic `report` of them; the page asks again through the shell's `api()` when the
topic says `ready`. The day table: per UTC day and target address the sums of section 4.4, at most 35 days x 8
addresses x 64 B = 18 KiB; a finished day (older than yesterday's end plus 5 minutes) is never read again while
nmbd runs; today and yesterday are rebuilt when asked and older than 60 s. After a restart of nmbd the first
view of a month costs the 70 s once. A cache file on the stick would save that; it is a new file format and a
new write, and is not proposed now.

**D8. Numbers without floats.** Milliseconds from microseconds: `us/1000` `.` three digits. Mbit/s from bit/s:
`(bps + 5,000) / 10,000` as hundredths. Loss: `(lost * 10,000 + sent/2) / sent` as hundredths of a percent, 64-bit.
In the JSON summary: integers with the unit in the name (`_us`, `_bps`, `_ms`, `_ppm`); the page formats them.
The row members that are floats in the stored row (`loss_pct`, loaded latency, bufferbloat delta, CPU peak) are
written with `strconv.AppendFloat(…, 'f', -1, 64)`: rare (one per speed row), already linked.

**D9. Byte order, 32-bit.** Text files only; no binary field. Counters are `uint64` or `int64`; sums of a month
(sent: 4 targets x 120 x 44,640 minutes = 21 million; RTT sum in us times answers: below 2^53) fit. No atomics
on 64-bit values outside `sync/atomic`'s types.

### 4.3 Answers

Export, `200`:

```
Content-Type: text/csv; charset=utf-8            (JSON lines: application/x-ndjson)
Content-Disposition: attachment; filename="nmb_ping_20261101-0000_20261130-2359.csv"
Cache-Control: no-store
Transfer-Encoding: chunked
Trailer: X-NMB-Rows, X-NMB-Skipped
X-NMB-Store: usb                                  (or memory)
Connection: close
+ the security headers of every answer (nosniff, CSP, CORP same-origin, ...)
```

File names: `nmb_speed_`, `nmb_outages_`, `nmb_ping_` and the range as `YYYYMMDD-HHMM_YYYYMMDD-HHMM` (UTC), then
`.csv` or `.jsonl`. Python's names (`ping_telemetry`, `speedtests_history`, `nmb_outages`) differ among
themselves; one neutral form in every language is REQ-CL-0201's rule applied to all three.

Errors use the one error body of the API: `400 bad_request` (range), `401 login_required`, `503 busy`
(`Retry-After: 5`), `503 unavailable` (no source). After the first body byte there is no error body (D4).

`export.page` (IPC): arguments `{"kind":"ping|outages|speed","format":"csv|jsonl","from_ms":…,"to_ms":…,"cursor":"…"}`;
answer `{"rows":"<text>","cursor":"…","done":bool,"store":"usb|memory","skipped":n}`; `rows` at most 40 KiB (below
`ipc.MaxPayload` with the JSON escaping); the cursor is the plan's position (kind-specific numbers in decimal,
joined by `.`), checked on every call; one out of form or out of the plan is `invalid`. The daemon keeps no
state between calls but the gate's token, which a client that stops calling loses after 30 s.

### 4.4 The report's figures (part b)

For the period and for each UTC day in it:

| Member | Meaning | Absent when |
| :--- | :--- | :--- |
| `observed_min`, `period_min` | minutes with at least one line of a target of today's list; minutes of the period that have passed | - |
| `outages`, `outage_ms` | outages that overlap, their time inside the day or period, overlaps counted once | - |
| `availability_ppm` | (1 - outage time / observed time) in parts per million | `observed_min` is 0 (KF-0104) |
| `sent`, `lost`, `loss_ppm` | sums over the targets of today's list | `sent` is 0 |
| `rtt_min_us`, `rtt_avg_us`, `rtt_max_us`, `rtt_p95_worst_us`, `jitter_avg_us` | minimum of minima; mean weighted by answers; maximum of maxima; the worst minute's p95; mean of the minutes' jitter | no answer |
| `targets[]` | per address: `sent`, `lost`, `rtt_avg_us`; `former: true` for an address in the files that is not in today's list (not counted into the line's figures) | - |
| `tests`, `tests_ok`, `tests_skipped`, `tests_lan` | counts of speed rows by `ts` | - |
| `down_min_bps`, `down_avg_bps`, `down_max_bps`, `up_…` | over `ok` rows that are not LAN tests and measured that direction | no such row |
| `contract_down_bps`, `contract_up_bps`, `guaranteed_…`, `contract` | the settings; `contract` is `set`, `not_set` or `example_unconfirmed` | not set |
| `down_avg_ppm_of_contract`, `up_…` | share of the contract speed | no contract (KF-0033) |
| `judged`, `met` | tests judged against the required speed, and those that met it in every measured direction (KF-0120) | - |
| `store`, `skipped`, `ring_from_ts` | where the data came from; lines skipped; the oldest speed row the ring still holds (speed figures before it are not known, and the page says so) | - |

Roles: the router build's four targets are public (`cmd/nmbd/profile_router.go` 69); a gateway target, when the
build gets one, stays in `targets[]` and out of the line's figures (KF-0105).

### 4.5 The page (part b)

`/report`: a period switch (1, 7, 30 days: links with `?days=`, real addresses), the period's figures as value
boxes, a table with one row per day, a note when the coverage is below 100 % or the contract is not set, and the
export block: two date inputs and five links (`<a download>`), whose `href` the page sets from the inputs
(digits only). A download is a plain same-site navigation, so the session cookie (SameSite=Strict) goes with it;
no script reads the file. Texts: about 30 keys per language.

### 4.6 Resource budget

| Resource | Figure | How known |
| :--- | :--- | :--- |
| Heap while an export runs | at most 96 KiB above idle (D2) | to be proven by `TestExportMemoryIsBounded`; estimate |
| Heap of the day table | at most 18 KiB, kept | arithmetic (D7) |
| Connections | an export holds one of the 8; no stream slot | design |
| Descriptors | one directory chain and one file at a time (4) of `nofile` 64 | recorder's pattern |
| CPU | at most one third while an export runs, none while a speed test runs | D5; **device measurement open** |
| Flash, stripped file, load segments | section 6 | measured probe and estimate |

## 5. Security

### 5.1 Inputs

| Input | Validation | Privilege |
| :--- | :--- | :--- |
| path | exact match in the route table; the kind and format come from the table row, never from a string of the request | session |
| `from`, `to` | 8 digits, 10 characters `YYYY-MM-DD`, or 13 digits; a real calendar date; year 2000 to 2099; `from` not after `to` | session |
| `days`, `hours` | 1 to 4 digits, 1 to 3650 / 1 to 87600; not together with `from` | session |
| `end`, `days` of the report | 8 digits; `days` one of 1, 7, 30 | session |
| lines of the stick's files | the header must be the known one; a minute line by `minute.ParseLine` (strict); an outage line as one JSON object decoded into the row type, unknown members refused, at most 1 KiB, numbers in range (`start_ts` within the file's month, `duration_ms` not negative), codes of code form (`[a-z0-9_]{1,40}`); a speed row by the store's strict decoder. Anything else is skipped and counted | uid 372, read only |
| `[isp]` keys of `nmb.conf` | speedconf's float parser and bounds (0 to 1,000,000); a bad value is not set | read only, root's file |
| `export.page` arguments | kind and format from fixed lists, range as above, cursor of strict form inside the plan | root component only |
| CLI arguments | the flag set; dates as above; anything else exit 2 | root |

No request value reaches a file name: names are formatted from integers (hour, month, slot, part 1 to 9) inside
a folder handle opened with `O_NOFOLLOW` checks (statefile). No command is run. Nothing is percent-decoded.

### 5.2 CSV formula cells (R15)

Outside text reaches cells from: the speed server (`server_name`, `server_host`, `server_location`, `error`,
`result_url`, `colo`, `tcp_window`, `isp_name`), the system (`bound_iface`), and **every string of a file on the
stick** (whoever can write the stick can plant an outage line or a result line). Rule for every cell that is
not written by a number formatter:

1. Bytes that are not valid UTF-8 become U+FFFD. C0 controls, DEL, C1 controls (U+0080 to U+009F), U+2028 and
   U+2029 become a space. So a cell never holds a line break, a tab or an escape sequence (the CLI prints the same
   bytes into root's terminal), and a row is always one line.
2. The cell is risky when its first character after leading spaces is one of `=`, `+`, `-`, `@`, or a full-width
   form `＝` (U+FF1D), `＋` (U+FF0B), `－` (U+FF0D), `＠` (U+FF20). (Tab, CR and LF, which OWASP also lists, cannot
   be first after step 1.) A risky cell gets a single quote in front.
3. The cell is put in double quotes when it is risky or holds `,`, `;`, `"`, or a leading or trailing space;
   a `"` inside is doubled (RFC 4180).

Numeric cells come from the formatters of D8 and from integers; a negative number (bufferbloat delta) is a
number, not a formula, and is written as it is. JSON lines carry no such risk; they are encoded by
`encoding/json` from the typed row.

Known limit, stated in the manual: the single quote stays in the data (`'=SUM(…)`), as in Python; a program that
reads the CSV sees it.

### 5.3 File name and headers (R16)

`Content-Disposition` is `attachment; filename="` + a fixed word + digits, `-`, `_` + `.csv"` or `.jsonl"`:
ASCII letters, digits, `_`, `-`, `.` only, so no quote, backslash, `%`, control or non-ASCII character can
occur (RFC 6266 appendix D's cases do not arise) and `filename*` is not needed. The range in the name is
formatted from the parsed integers, not copied from the query. `X-Content-Type-Options: nosniff` and the CSP are
on the answer as on every answer; the type is never `text/html`. Header values hold no request byte; a test
sends CR, LF, quotes and long values in every parameter and compares the header block with the fixed form.

### 5.4 Root boundary

Not crossed. The reader runs inside nmbd as uid 372 under the same seccomp filter and limits; the system calls
are those the recorder uses (`openat`, `fstat`, `read`, `close`): **no filter change, no new capability, no new
process, no new listening socket**. The CLI client is root's process and reads no measuring file (D1); it only
prints text it has checked. `nmb.conf` is read, as today. Nothing is written anywhere (R14).

### 5.5 What a stolen session can do now

Today (S-01r D5) a stolen cookie reads the pages: line state, outages, speed figures without addresses. The
server speaks plain HTTP, so anyone who sees the LAN's or the WAN-side home network's traffic can take the cookie.
With this package the same thief can also:

- **download the history**: every stored speed row with the box's public address at each test (`client_ip`,
  `client_ipv6`), its LAN-side `bound_ip`, the servers' addresses, the ISP name the test saw, and every outage
  and ping minute on the stick. This is the larger step. Left out of the web export on purpose: `raw_json` and
  `box_uid` (the CSV never had `raw_json`; the JSON lines drop both). Question 3 asks whether the addresses
  should go over the web at all;
- **make the box work**: one export or report build after another. Bounded by D5: one at a time, a third of the
  CPU, nothing during a speed test, each at most 15 minutes. It can keep the token, so the owner's own export gets
  `busy`; the pages and the stream are not affected (7 connections left);
- **nothing else**: no endpoint of this package changes a setting, a file or the measuring; all are GET, so
  there is nothing for CSRF to forge, and another site cannot read an answer (the cookie is SameSite=Strict, CORP
  is same-origin, the Host rule refuses rebinding).

A logout or a new password ends the session and with it a running download at its next chunk (the export checks
the session before each file, as the stream does before each event).

### 5.6 Other points of Quality Bar 7

Secrets: none handled; the cookie and the password never reach an export, a file name or a log line. Logs: one
line when an export ends with an error (`export_failed`, reason code), counters otherwise; never a line per
request. Fuzzing: `FuzzParseRange`, `FuzzCell`, `FuzzOutageLine`, `FuzzCursor`, `FuzzExportRequestHeaders`; the
minute parser and the request reader have theirs. Fail closed: an unknown header, a bad cursor, a refused
folder give no data, never a guess.

## 6. Size (measured where cheap)

Built on this PC, go1.27.4, as `tools/router/build.sh` does (`GOARCH=mips GOMIPS=softfloat -tags router
-trimpath -ldflags='-s -w'`, `xz -9e -T1`):

| Figure | int/2 `fe5c8a9` | with a 190-line probe (cell writer, chunk writer, minute files to CSV, speed and outage lines, day sums, JSON) | Budget |
| :--- | :--- | :--- | :--- |
| stripped file | 5,505,215 B | **5,636,287 B** (+131,072) | 5,570,560: **over by 65,727** |
| xz -9e | 1,403,132 B (the gate's own figure: 1,404,264) | 1,410,236 B (+7,104) | 1,441,792 |
| text + rodata (`size`) | 5,367,061 B | 5,387,261 B (+20,200) | - |
| LOAD segments as memory, sum | 5,577,168 B | 5,597,432 B | 5,832,704 |
| writable LOAD segment | 206,148 B | 206,212 B | 262,144 |
| BSS | 135,284 B | 135,284 B | - |

The probe was a throwaway file given to the build with `-overlay`; nothing of it is in the branch.

- **Stripped budget.** The executable segment of int/2 is 0x2dfab0 long, 1,360 B below 0x2e0000; segments are
  aligned to 64 KiB in the file. The next package that adds more than 1,360 B of code moves the file to
  5,570,751 B, 191 B over. This is not a cost of this package; it needs the orchestrator's re-set of
  `BUDGET_STRIPPED` (the file's alignment, not memory: the load segments grew by 20 KB).
- **xz, estimate for the whole package.** The real code is about three times the probe (three full column sets,
  range, cursor, gate, verb, client, routes, the `[isp]` keys, the report): 18 to 22 KB. The UI part does not
  compress again (it is embedded as gzip): the page module about 2 KB, 30 text keys in 11 languages about 7 KB,
  the manifest 1 KB. **Total 26 to 34 KB of the 37,528 B left.** Part a alone: 13 to 17 KB. Part b: 13 to 17 KB.
- No new package of the standard library is linked by the probe (`encoding/json`, `strconv`, `time`, `bufio` are
  there); `compress/*`, `encoding/csv`, `net/http`, `crypto/*` and `math` must stay unlinked
  (`tools/router/deps.sh` holds that; `encoding/csv` would add about 10 KB for what 60 lines do here).

## 7. Files

**The implementer may create or change:**

- `internal/export/**` (new)
- `internal/routerd/export.go`, `exportcli.go`, `export_test.go`, `exportcli_test.go` (new); part b:
  `report.go`, `report_test.go`
- `internal/web/lite/export.go`, `export_test.go` (new)
- `web/pages/report/page.js` (new), `web/test/ui.test.mjs`, `web/test/data/*` (part b)
- `spec/vectors/export/**` (new: the vectors of section 8)
- `docs/briefs/RT-EXP-1-notes.md` (new: measurements, what ran, what did not)

**Shared files, the orchestrator's (the implementer changes only the named lines and says so in the notes):**

| File | Change | Also wanted by |
| :--- | :--- | :--- |
| `internal/web/lite/routes.go` | 5 (+1) rows of the route table | the settings package (its POST routes) |
| `internal/web/lite/request.go` | `-` in a query value (one character in `parseQuery`) | - |
| `internal/web/lite/server.go` | `Source.Export`, `Source.Report` | settings package (its source) |
| `internal/web/lite/view.go`, `web/pages.json` | topic `report`, page `report` | settings package (its pages) |
| `web/i18n/*.json` (11), `web/shell/shell.js` (menu entry only if the shell lists pages by hand) | about 30 keys | settings package, every UI package |
| `internal/web/ui/dist/**`, `internal/web/lite/testdata/**` | regenerated by `go run ./tools/webbuild` | every UI package (always a merge conflict: regenerate after the merge) |
| `internal/routerd/web.go`, `routerd.go`, `status.go` | wiring of the source, the verb, the record members | settings package, bot package |
| `internal/config/speedconf` (`speedconf.go`, `dialect.go`, a test) | read `[isp] contract_*_mbps`, `guaranteed_*_mbps`, `example_values_confirmed`, `name`, `account_id`, `circuit_id` (the last three only to compare with the example) | settings package (it writes the file) |
| `cmd/nmbd/main.go`, `profile_router.go`, `daemon_source_test.go` | the mode `--export` and its options | bot package (its mode, if any) |
| `docs/cli/nmbd.md` | usage block, option table, a section "Exports", the page's section | every package with a CLI form |
| `tools/router/router-only-deps.txt` | `nmb/internal/export`, `nmb/internal/export/report` | - |
| `tools/router/build.sh` | `BUDGET_STRIPPED` (section 6) | **every next package** |
| `spec/` | no CSV kind is registered (`spec/kinds.json`); the column lists live in `spec/vectors/export` until R-02 registers one | R-02 |
| `KNOWN_PYTHON_FAULTS.md` | "Native test, Go" of KF-0034, KF-0035, KF-0111 (router subset); a new entry for the formula gaps of 3.1 | - |
| `CHANGELOG.md`, `WORK_STATUS.md`, `go.mod` | never edited by the package; proposed lines go into the notes | - |

## 8. Tests to write

- One test per requirement id: the names of section 2.
- Per known fault: KF-0034 `TestNotMeasuredIsEmpty`; KF-0035 `TestTimesCarryTheirZone`; KF-0111
  `TestExportMemoryIsBounded`, `TestStalledDownloadIsCut`, `TestPingRangeIsCut`; KF-0033
  `TestNoContractNoShare`; KF-0104 `TestUnknownIsAbsent`; KF-0105 `TestFormerAndGatewayTargetsStayOut`; KF-0120
  `TestGuaranteedBeatsEightyPercent`; formula gaps `TestFormulaCells`.
- **Comparison with the Python reference** (`spec/vectors/export`): the inputs of `tests/test_csv_exports.py`
  (its speed row, its formula row, its ping row, with reserved addresses) and five more rows per kind, run once
  through the Python exporter at `ad3758c`; the expected output is Python's, **corrected** where section 3.1 says
  Python is wrong, each correction marked in the vector file with its reason. Headers are compared byte for byte
  against Python's.
- **Fakes** (F-06): the fake clock (gate, pauses, write timer, 15 minutes); a `Files` fake with planted files, a
  file that vanishes between two reads, a read that fails, a stick that goes away mid-export; a connection whose
  peer stops reading; the speed store on a memory ring.
- **Attack tests required** (each must be seen to fail with its check removed; the notes list that):
  1. `TestStickLineCannotInjectACell`: outage and result lines planted on the stick with `=cmd|' /C calc'!A0`,
     `＝1+1`, leading spaces, tabs, CR LF, `","`, a 4 KiB string, an escape sequence, invalid UTF-8: the output
     has exactly the expected number of rows and columns and no risky cell.
  2. `TestForgedOutageLineIsBounded`: a line with `duration_ms` of years, a `start_ts` outside its file's month,
     unknown members, 16 KiB without a line feed: skipped and counted; the report's availability is unchanged.
  3. `FuzzExportRequestHeaders` and `TestDispositionIsFixedForm`: CR, LF, `"`, `%0d%0a`, 2 KiB values in every
     parameter: 400 or the fixed header block, never a byte of the request in a header.
  4. `TestPathCannotNameAFile`: `/api/export/../x`, `/api/export/ping.csv/`, `/api/export/pm-2026113000.txt`,
     upper case, a `%2e`: 400 or 404, and the `Files` fake saw no read.
  5. `TestExportNeedsSessionEveryFile`: the session is logged out while a download runs: no further file is read.
  6. `TestOneExportAtATime` and `TestHammeringExportsCannotHoldTheLoop`: 8 connections ask in a loop while the
     daemon's bed runs: one is served, the others get 503 at once, the loop's ticks are all served, the store's
     lock is taken at most four times a second.
  7. `TestStalledDownloadIsCut`, `TestExportTotalTimeBound`: the token is free again after the cut.
  8. `TestExportVerbCallers`: `export.page` from a component other than root's is refused; a cursor out of the
     plan is `invalid`; the CLI client refuses an answer with a control byte.
  9. `TestExportWritesNothing`: every write, create, rename and remove call of the stick fake fails the test.
  10. `TestRangeCannotOverflow`: `days=99999`, dates in year 0 and 9999, `from` after `to`, 14-digit epochs:
      refused before any read; the plan of the widest allowed range has a bounded number of names (ping: 744
      hours x 9 parts).
- mips: the package's tests run under `qemu-mips-static` (big-endian, 32-bit) in the gate's router step.

## 9. Never ran, and what only the device can show

Nothing of this brief ran on the router or in a system guest (forbidden to this step). Open for the owner's
device, to be done by the orchestrator's device test after the merge, with the image's nmbd installed and left
running:

1. Per-file time and the whole time of a 1-day and a 31-day ping export; RssAnon and `VmHWM` of nmbd during it
   (idle 2.2 to 2.4 MB; the kernel's OOM killer chose nmbd once in device test 7).
2. The probe during an export: the minute lines of an hour with three exports in it against an hour without:
   `not_measured` and `dropped` must stay 0, the RTT averages within the hour's own spread.
3. A speed test started by hand during an export: the export waits; the test's result against one without.
4. A download in a real browser (attachment, name, a stick pulled mid-download shows as failed).

## 10. Blocked, and proposals outside this package

- **Blocked on the orchestrator:** `BUDGET_STRIPPED` (section 6, finding 1). Without it `router:size` is red for
  this and every sibling package.
- **Contract proposal, not used:** `statefile.Dir.ReadInto(name, rule, buf)` (D2).
- **Sequence:** this package and the settings package both change `speedconf`, the route table, `web/` and
  `dist`; the bot package changes `routerd` wiring and `cmd/nmbd`. Merge one at a time; the later one rebases and
  regenerates `dist`.
- **Sibling facts for the bot package:** the report summary of 4.4 (function `report.Build`) is what a `/report`
  bot command should send; it should not parse files itself.

## 11. Split

The Python reference is 1,306 lines for what is ported (`csv_export.py` 429, `metrics.py` 696,
`status_codes.py` 75, `cli.py` 106) and holds two things. Proposed:

- **RT-EXP-1a: exports.** `internal/export`, the five routes, the gate, `export.page`, `nmbd --export`. No UI
  file but nothing to click either: the owner uses the address or the CLI. R1-R17, R25-R27. xz 13 to 17 KB.
- **RT-EXP-1b: report.** `[isp]` keys, the day table, `/api/report`, the page `/report` with the export block,
  texts in 11 languages. R18-R24. xz 13 to 17 KB. Needs 1a.

If the xz room is given to the sibling packages first, 1a alone still delivers the data.

## 12. Outside sources

| Source | Address | Version, date read | Used for |
| :--- | :--- | :--- | :--- |
| OWASP, "CSV Injection" | `https://community.owasp.org/attacks/CSV_Injection` (the old address `owasp.org/www-community/attacks/CSV_Injection` redirects there) | page as served on 2026-11-30 | trigger characters (`=`, `+`, `-`, `@`, tab, CR, LF, full-width forms), the three steps (quotes, single quote, doubled quotes), the note on separators |
| RFC 6266, "Use of the Content-Disposition Header Field in HTTP" | `https://www.rfc-editor.org/rfc/rfc6266.txt` | June 2011, read 2026-11-30 | `filename` as quoted string; appendix D: avoid `%XX`, `\`, non-ASCII; `filename*` only when ASCII cannot say it |
| RFC 4180 (CSV), RFC 9112 section 7.1 (chunked coding, trailers) | rfc-editor.org | **not re-read today**: from the analyst's knowledge; the implementer reads both with skill `nmb-native-external-docs` before writing the cell writer and the chunk writer, and records it in the notes | quoting rule; chunk form `<hex>\r\n<data>\r\n`, `0\r\n<trailers>\r\n` |

Second source for each behaviour (plan rule 5): the Python code and its test file for columns and ranges; the
router's own writers (`minute.AppendLine`, the outage and result writers) and `docs/cli/nmbd.md` for the file
formats.

## 13. Questions for the owner

Only decisions. The implementer uses the default until the owner answers.

1. **Availability over which time?** Python divides the outage time by the whole period, so hours in which the
   box did not measure count as "up". Proposed and **default**: divide by the observed time and show the
   coverage ("measured 91 % of the period"). The other choice: Python's figure.
2. **How many days of ping minutes per download?** Python: 31 days without login, 120 with. A 31-day export is
   about 14 MB and about 70 s at a third of the router's CPU. **Default: 31 days per download** (the owner takes
   a longer span in several files).
3. **Should the web download carry the addresses?** The speed CSV of Python has the public address of each test,
   the bound LAN address and the servers' addresses; the page is plain HTTP, so a stolen session gets them
   (section 5.5). **Default: yes, as Python** (the file is made for a complaint to the ISP, which needs the
   address), without `raw_json` and `box_uid`; the full row stays available to root over ssh
   (`nmbd --results`). The other choice: addresses only in the CLI export.
4. **A verdict word on the report (meets / degraded / breached)?** Python has one with fixed thresholds (99.0 %
   and 99.8 % availability, 0.5 % and 2.5 % loss, 60 % of tests). **Default: no verdict on the router, figures
   only**, until R-01 fixes the thresholds for every build.
5. **The stripped-size budget** must be raised for any further code (section 6). **Default: none; the package
   cannot pass `router:size` until the orchestrator re-sets it** (suggested: the measured size plus 131,072 B).
   The xz room decides whether 1b ships with the two sibling packages or after them.
