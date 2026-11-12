# F-05a implementer notes: the Phase 0 harness

Part F-05a of brief `docs/briefs/F-05.md` (section 13, *Split*), branch `pkg/F-05a` from native `main` `c7f90f3`.
Written 2026-11-12 on the development PC (Windows + WSL2 Ubuntu 24.04, 4 threads, about 1.8 GB RAM; another
implementer built at the same time, so every build here used one job). The box was not touched; nothing ran as root.
Contracts read: F-04 on `pkg/F-04` at `11f8cd9` (K-d4, K-d11 clock and paths, K-d14, and the F-05 items of
`F-04-open-items.md`).

## 1. What was built

| Path | What |
| :--- | :--- |
| `tests/golden/goldenfile/` | Go, standard library only: strict JSON tree (no duplicate keys, depth and size limits, integers up to 2^53), the canonical form (case files and protocol lines), the case schema with a round-trip check (no unknown, misspelled or case-changed key), the input kinds `call`, `text`, `bytes`, `command`, `exchange`, the review hash of section 4 rule 4, stale and gating states (rule 6, `NMB_GATE_PACKAGE`), comparison per output kind (the --help properties and exchanges against their recording included), the adapter API (`Register`, `Cases`, `Compare`, `RunCases`, `RunDifferential`), the protocol lines, the differential report, the manifest, search-record, Phase 0 and self-test-record checks |
| `tests/golden/*_test.go` | the gate checks T-CASE-1..5, T-REV-1..6, T-P0-1 (`p0_test.go`, `race && amd64`), T-P0-2, T-CL-1 |
| `tests/golden/goldentool/` | Go command the two scripts use for every JSON step (stage, merge, protocol lines, filter, compare, search, review hashes) |
| `tests/golden/selftest/` | the Go adapter of the harness's own group `selftest` (`TestGolden`, `TestDifferential`) |
| `tests/golden/capture/` | the Python driver (`driver.py`, `nmbcap_*.py`), the child hook (`site/sitecustomize.py`), the sandbox stages (`sandbox.sh`, `stage2.sh`), the batch runner (`batch.sh`) and the self-test (`selftest*.sh`) |
| `tools/pyref.sh` | `root`, `export`, `capture`, `adapter`, `selftest` |
| `tools/differential.sh` | two or three sides through the adapter protocol, one comparison code |
| `tests/golden/groups.tsv`, `ADAPTER_PROTOCOL.md`, `PHASE0.md`, `README.md`, `PYREF_SELFTEST.tsv` | the tables and documents of brief 5.1 |
| `tests/golden/cases/selftest/` | three captured and reviewed cases of the harness group (`echo-value`, `parse-int-ascii` same; `parse-int-arabic-indic` python_wrong F05-P5) and the group's `_search.tsv` |

## 2. Requirement and test trace

| Id | Tests |
| :--- | :--- |
| REQ-WP-0062 | T-CASE-1 `TestCaseSchema`, `TestCaseSchemaRefusesPlanted`, `TestManifestNeedsBothVariants`, `TestSearchRecordOfCapturedGroups`, `TestProvenanceNamesTheFourRuns`, `TestCaseIDMatchesFileName`, `TestLengthOnlySpanInsideFrame`, the section 9 limits (round 2) `TestHostBlockLimits`, `TestSinkWritesUnderProcSysOrSys`, `TestPatchPathInsideCaseFolder`, `TestExchangeLimits`, `TestDeclaredEventCarriesNoOutcome`, `TestInputFileSizeLimit`, `TestInputKindOfGroup`, `TestSinksOfGroup`, `TestCaseFileSizeLimit`, `TestSymlinkedCaseFile`, the --help form `TestHelpCaseIsPropertyCase`, (round 3) `TestPatchColumnIsTheBriefs`, the naive ISO rule in `TestCaseSchemaRefusesPlanted`, the groups.tsv check of allowed search rows in `TestSearchRecordOfCapturedGroups`; T-CASE-3 also `TestWithheldValueNeedsSHA256`; T-CASE-2 `TestCanonicalFormBriefExample`, `TestCaseSchemaIsStrict`, `TestCanonicalNumbers`, `TestParseTreeIsStrict`, `TestCanonicalStringEscapes`; T-CASE-3 `TestNoPathsOrPersonalData`; T-CASE-4 `TestPhase0TableForm`; T-CASE-5 `TestPyrefSelftestCurrent`, `TestHarnessHashCoversSelftestAdapterAndRow`, goldentool `TestHarnessFilesCommand`; selftest T-CAP-1..16 |
| REQ-RM-1050, REQ-WP-0022 | T-REV-1 `TestEveryCaseReviewed`, T-REV-2 `TestFaultIdsExist`, T-REV-3 `TestPythonWrongNotFrozen`, `TestReviewedCaseNeedsPythonHash`, `TestHelpCaseIsPropertyCase`, `TestExchangeCaseGates`, T-REV-4 `TestReviewHashCurrent`, `TestReviewHashOfTheRule`, `TestReviewHashChangesOnlyWithDefiningFields`, `TestRegisterEntryBounds`, T-REV-5 `TestCheckedKfCoversPackage`, T-REV-6 `TestStaleGatesOnlyOwner`, `TestExchangeRecordingChangedIsStale` |
| REQ-RM-1169 | T-REV-3, T-REV-4 |
| REQ-RM-1235 | T-CL-1 `TestChangelogPhase0Entry`, `TestChangelogRulePlanted` (applies once `WORK_STATUS.md` marks an F-05 part accepted, brief section 8 "once F-05 is merged"; then fails without the changelog line of request 6.1) |
| REQ-RM-1402 | T-DIFF-3 `TestCSVZeroDecimalIsADifference`, T-DIFF-4 `TestJSONNumbersCompareAsValues`, `TestNativeValueComparesByValue`, `TestNonUTF8TextStaysBytes`, T-DIFF-6 `TestExchangeFramesCompared`, `TestEchoExchangeAgainstRecording`, `TestExchangeCaseThroughRunCases`, `TestRecordingDifferenceKnown`; protocol `TestRunProtocol*`, `TestReadLinesRefusesBrokenOutput`, `TestParseLineRefusesBadFields`, `TestCompareSidesClassifies`, `TestCompareSidesSymmetric`, `TestFrameEqualFailsClosed`, `TestReportHashesObjectKeys`, `TestReportColumnsPerSide`, `TestKindsLine`; --help `TestHelpComparedByProperties`, `TestHelpPairsInDifferential`, `TestHelpCaseGateCompare`; goldentool `TestKindsWithinBridge`, `TestCompareStopsOnBadLine`; section 9 for differential inputs (round 3) `TestRunProtocolRefusesLinkedInputFolder`, `TestInputFilesRefusesOddNames`, `TestParseLineRefusesUnknownSide`, goldentool `TestStageRefusesLinkedInputFolder`, `TestStageChecksTheGroup`, `TestPythonLineUsesTheCaseTable`; selftest T-DIFF-1, -2, -5..9 |
| REQ-RM-0063, REQ-RM-0141 (F-05 gives the kind) | `TestExchangeCaseGates`, `TestExchangeRecordingChangedIsStale`, `TestExchangeCaseThroughRunCases`, T-P0-1 with two exchange scenarios, `TestExchangeLimits` |
| REQ-WP-0049 | T-P0-1 `TestGatingCaseFailsPackage` (re-executes its test binary; checked once to fail when a gating difference is only logged; round 2: a gating exchange case that differs fails the process, one that matches does not), T-P0-2 `TestPhase0RowsCovered`, `TestPhase0RowsCoveredPlanted`; brief 5.5 gate use at group level and rule 6 for every group `TestGateUseOfEveryGroup`, `TestGateUsePlanted` (round 3: no quiet end before `RunCases`) |
| REQ-RM-1465, REQ-RM-1467 | selftest T-DIFF-8 (stub adapters in POSIX shell as side `c` and `mixed:selftest-1`; not applicable inputs) |
| REQ-RM-1058 | selftest T-CAP-1, -2, -3, -7, -8, -9, -10, -11, -12, -13, -14, -16 (round 3: T-CAP-16 searches the modules of a wrapper's Python child; T-CAP-14 sees a new folder and a mode change) |
| REQ-RM-0208, REQ-CL-0141 | selftest T-CAP-15; `TestManifestNeedsBothVariants` |
| Fuzz | `FuzzLoadCase`, `FuzzParseLine` (never panic; whatever is accepted encodes back to the same bytes) |

94 Go test and fuzz functions (85 before fix round 3, 61 before fix round 2, 50 before fix round 1); the self-test has
23 tests with 148 checks (`st_check` calls; 139 before fix round 3, 126 before fix round 2). The review hash was computed for all
498 register entries by `goldentool hash-kf` and by an independent Python implementation of rule 4 (NFC included):
all equal.

## 3. Decisions made while implementing (the brief left them open or they did not fit)

1. **One group per owner package.** `groups.tsv` has one owner and one adapter per group (brief 5.5), but 3.3 has two
   owners, the 3.7 parsers twelve and 3.9 three. So: `codes` (R-01) and `botcodes` (S-11); the parsers one group per
   owner (`schedule`, `dns`, `icmp`, `dhcp`, `traceroute`, `portfwd`, `datacap`, `regdomain`, `selfcheck`, `redact`,
   `syslog`; the report window joins `figures`); 3.9 `firewall` (N-02), `sysctl` (N-01, patch `kernel.SYSFS_NET`),
   `tether` (N-10, patch `interfaces.SYS_CLASS_NET`). T-CASE-1's patch rule is therefore "only a constant that
   `groups.tsv` lists for the case's group" (the two constants of the brief, in their owners' groups). The call
   lists are the brief's first list; F-05b..F-05e complete them.
2. **Input fields.** `text` and `bytes` inputs carry the parser's name in `call`; `command` has `command` and
   `argv`; `call` and `command` take `now_ms` (the case clock, default 1798761600000), `declare` (audit events that
   are the behaviour under test) and, for `call`, `tree` (a folder copied to `/tmp/case/inputs/<path>`). The Go API
   follows the brief's proposal with these additions; `Cases` returns `[]*Case` and `Compare` takes `*Case`.
   Expected-only fields compared only when given: `log`, `calls`, `frames`; output and error kind always.
3. **T-P0-2 without a nested go command.** The Go test of an evidence item is found with `go/parser` on the
   `_test.go` files that `go/build` selects for the running platform (the set `go test -list` lists), so the check
   also runs under qemu-user and needs no compiler.
4. **SQL clock search at capture time.** The gate never reads the Python source, so the search for `'now'` and
   `CURRENT_TIMESTAMP` runs with the host-fact search at capture time and is written to `cases/<group>/_search.tsv`;
   T-CASE-1 requires that record for every captured group, without an unallowed hit.
5. **Unicode normalisation.** The standard library has no NFC. The register parser fails closed on every character
   that NFC could change or compose (combining marks, Hangul jamo, the Greek extended block, compatibility
   ideographs, a few singletons); the register today uses none of them. If exact NFC is wanted,
   `golang.org/x/text/unicode/norm` (BSD-3-Clause) would be the dependency (request 6.5); not added.
6. **Harness hash** covers the four entries of 5.3 point 9, `tests/golden/goldentool/`, which the scripts run, and
   (fix round 1) `tests/golden/goldenfile/`, whose comparison, protocol lines and loader goldentool runs. Every
   regular file below these folders counts, untracked ones too (fail closed), so a `__pycache__` left in `capture/`
   by running a capture module on the PC's Python changes the hash.
7. **Allow list additions found by the self-test:** `/dev/null` (subprocess with `stdin=DEVNULL`) and the listing of
   `/` (the top of the capture root, made by `sandbox.sh` and the same everywhere; `nmb-factory-reset` starts
   `python3 -c` after `cd /`, which puts `""` on the path). The child hook sets `sys.dont_write_bytecode`, so a
   child started with `-I` does not try to write `__pycache__` into the read-only export. CPython passes `dir_fd`
   `-1` to the audit hook when none is given; the hook treats that as no descriptor and fails closed on any error of
   its own.
8. **Recording fakes only for cases with `sinks`.** A case without `sinks` gets none, so a real process start is an
   event that fails it (T-CAP-9).
9. **Fixed meminfo default:** a Pi 4 with 4 GB (`MemTotal 3884388 kB`). A case gives its own with `meminfo`.
10. **Command output** (Python side): `{"rc", "stdout", "stderr", "case_folder_changed"}`; the reviewer turns it into
    the property `expected` of 3.8.
11. **Exchange inputs** are compared in `goldentool compare` against the input's own frames (the recording) for every
    side; the Python side never takes an exchange.
12. **`differential.sh --protocol N`**: anything but 1 stops with exit 2 (T-DIFF-8's "`--protocol 2`").
13. **Fixture databases** (O-F04-233, O-F04-028): `database.connect()` runs the correction passes on the empty file
    and writes their markers; the builder takes them out again, so the passes run on the fixture rows (variant
    `markers`) or never (`nomarkers`). `"maintain": true` runs `database.maintain()` under the case clock; it ends in
    `trim_process_memory()`, whose `ctypes.CDLL("libc.so.6")` is a `ctypes.dlopen` event that the case must declare.
    F-05b gives F-04b the vector `db/python/after-maintain` this way.
14. **pyref.sh** refuses an `NMB_SRC` working tree with local changes (brief 5.3 point 1 "refuses a dirty ...
    commit"), takes the archive keyring from the I-06 ISO (`NMB_PYREF_ISO`, new), checks the ISO's SHA-256 against
    the I-06 record, the keyring package against the ISO's `md5sum.txt` and a pinned SHA-256, the keyring file itself
    against a pinned SHA-256 (the same file as `dpkg-deb -x` gives), and builds the root only
    once (a second `root` prints what is there). `NMB_SRC` is validated as `tools/register.sh` does (copied until the
    function moves into `tools/lib.sh`, request 6.3).
15. **Committed cases** of group `selftest` were reviewed by me (the harness has no component and no other reviewer
    yet); the verifier re-reads them. No component case is committed (that is F-05b..F-05e).
16. **Patches are applied by the driver** (fix round 1; round 0 decoded and checked `patch` but the driver never
    applied it): before the input runs, each declared constant is checked against the group's list in `run.json`
    and set to its path inside `/tmp/case/`, keeping its type (a `Path` stays a `Path`); a wrong patch stops the
    run, it is never a result. `goldentool stage` also refuses a patch the group does not list, so a differential
    input cannot carry one either. The self-test group lists `nmb.netd.kernel.SYSFS_NET` for T-CAP-16.
17. **The SQLite guard needs a wrapper** (fix round 1): the authorizer cannot be set from the
    `sqlite3.connect/handle` audit event (the connection is not ready: `ProgrammingError` on 3.13.5, seen in the
    self-test), so the hook wraps `sqlite3.connect` and `sqlite3.dbapi2.connect` before it is installed; the event
    only notes the connection, and one that never got the guard (made without `sqlite3.connect`, for example
    `sqlite3.Connection(...)`, which the reference does not use) is a violation at the end of the run.
18. **A run that leaves a process behind fails** (fix round 1): the process may have changed the result after the
    driver wrote it, so killing it is not enough. A zombie is not counted (it holds nothing).
19. **The --help property form** (fix round 2; brief 3.8, 5.5 "--help: properties only"). Decision 10 left the form to
    the reviewer; it is now part of the case format: `expected.encoding` `"properties"` with `rc` (0-255), `stdout` and
    `stderr` (`"empty"` or `"text"`), `case_folder_changed` (`true`/`false`) and optionally `events` (a count). A
    `command` input whose argv holds `--help` is a --help input (`goldenfile.IsHelp`); its expected must be properties,
    and only it may have them (never wider than the 5.5 table). The command result `{"rc", "stdout", "stderr",
    "case_folder_changed": [paths]}` is reduced the same way on every side (`CommandProperties`), in the gate, in T-REV-3
    and in the differential use. `events` is "the Python child's events" of 3.8: only the Python driver records audit
    events, so the property is compared only with a side that records them (a native side's attempts are not observed
    by F-05, so "not measured" is absent, never 0). `stdout: "text"` says the usage went to stdout; whether the text is
    the right usage is the command reference's test (S-10, roadmap 913), not a golden case. `plant-review` writes a
    --help case's "same" expected as Python's properties.
20. **The recording is the Python side of an exchange** (fix round 2): an exchange case has no `python` field (refused),
    and T-REV-3, rule 6 c and rule 7 use `input.frames` in its place: `review.python_sha256` is the SHA-256 of the
    canonical JSON of `input.frames` (`goldenfile.ReferenceSHA256`, `goldentool hash-python`), a changed recording
    makes the case stale ("c recording changed since the review"), `python_wrong` with expected equal to the recording
    (under expected's own length-only fields) is a fault frozen, and a `same` exchange must carry the recording itself
    as `expected.frames`, length-only fields included. In the differential use a side against the recording is *known*
    when the review says the recording is wrong there and the side gives expected.
21. **Length-only fields belong to the recorded frame only** (fix round 2): a line's frame carrying `length_only` is
    refused, a native `Output.Frames[i].LengthOnly` is dropped, and in a pair both sides get the fields of the input's
    recording at the same position (none beyond it), so the result cannot depend on the order of the sides.
22. **Source search and clocks** (fix round 2, verifier minor 1; stricter than the brief's list of 5.3 point 6): the
    search also looks for file times (`st_[amc]time`, `st_[amc]time_ns`, `st_birthtime`, `get[amc]time`), which carry the
    capturing PC's wall clock; the wall clocks of `clock_gettime` that Python does not name are frozen too
    (`CLOCK_REALTIME_COARSE` 5, `CLOCK_REALTIME_ALARM` 8 and `CLOCK_TAI` 11 of `<linux/time.h>`; TAI without an offset).
    The boot clocks stay unfrozen like the monotonic one, so a result that uses them differs between runs and fails.
    Component captures that load, for example, `nmb/config.py@ad3758c` will get a search hit there that
    `groups.tsv` must allow with its reason (F-05b).
23. **Differential inputs pass the case loader's checks** (fix round 3; brief section 9 "every input file is decoded
    by the same strict loader as a case"): `Suite.ValidateInput(group, raw)` is the group part of `Suite.Validate`
    (kind, call, patch, sinks, local-time rule) plus `CheckInputFiles` (no symbolic link in any part of an input
    file's path below `tests/golden/inputs/`). `goldentool stage` runs it before anything is written (and
    `CheckInputFiles` against the golden folder it copies from), `RunDifferential` before the Go adapter sees an
    input; `RunProtocol` (the bare protocol, no group) checks the paths. Input file names must be plain
    (`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.json$`), in `InputFiles` and in `pyref.sh adapter`.
24. **The child's module list** (fix round 3): a hooked child writes the `/ref` modules it loaded at its exit (an
    `atexit` handler registered before any reference code runs, so it runs last); the driver adds them to the run's
    `modules`. A child that loaded the hook and wrote no list (it ended without `atexit`, for example by `os._exit`)
    is a violation `child.modules`: its imports would escape the source search.
25. **`provenance.driver`** (fix round 3): the commit that last changed a harness file (`goldentool harness-files`, the
    list of `HarnessFiles`), with `+local` when one of them has changes not committed; an unrelated commit no longer
    changes it. The brief's form `"<commit>"` is kept.
26. **Gate use** (fix round 3): a Test function runs its group only when `RunCases(t, group)` is a statement of its own
    body and only `t.Helper()` and `t.Parallel()` stand before it; a call inside a branch, a loop or a closure does not
    count. Component adapters write `func TestGolden(t *testing.T) { goldenfile.RunCases(t, group) }`.
27. **The local-time argument** (fix round 3): naive ISO text only, `YYYY-MM-DD` or `YYYY-MM-DDTHH:MM[:SS[.ffffff]]`
    (`T` or a space), no offset and no `Z`; a missing or null argument needs a declared `zone`.

## 4. What ran where

- Debian 13 root: `tools/pyref.sh root` once (one download from `snapshot.debian.org/archive/debian/20261110T000000Z/`,
  78 s): 75 packages, `python3 3.13.5-1`, `python3.13 3.13.5-2+deb13u5`, `libsqlite3-0 3.46.1-7+deb13u2`,
  `tzdata 2026c-0+deb13u1`, the same as the brief's trial.
- `tools/pyref.sh selftest` on the PC in that root: 23 of 23 tests pass (record in `tests/golden/PYREF_SELFTEST.tsv`).
  Checked once that it can fail: with the audit hook disabled, T-CAP-1 and T-CAP-2 fail.
- The gate (`NMB_GATE_JOBS=1`) at `2069c9c`, tree clean: exit 1, 10 failed entries, all of them the one test
  `TestChangelogPhase0Entry` (T-CL-1: the changelog line of request 6.1 is the orchestrator's): runs A-F and the gate
  self-test's `clean` and `offlinevar` copies (which run test B). Everything else passed: prepare, deps, the build
  matrix, every analyser (gofmt, vet, staticcheck, gosec, govulncheck, gocyclo, cleancode, shellcheck, script rules,
  nosec), test G (mips, mipsle compile only), the six fuzz targets 30 s each (two new: `FuzzLoadCase`,
  `FuzzParseLine`), the register check and test, the tree and dist scans, the other gate self-tests. T-P0-1 ran in
  run A only (race, amd64). Runs C-F stop at the first failing package (`tools/test.sh`, `cross_run`), so after
  `nmb/tests/golden` the gate did not run the later packages under QEMU; they were run by hand afterwards, each test
  binary under `qemu-aarch64-static` and `qemu-arm-static` in `unshare -rn`, in UTC and shuffled in
  Pacific/Chatham: `tests/golden` (with only T-CL-1 skipped), `goldenfile`, `goldentool`, `selftest` and the three
  `tools/` packages, all PASS. No QEMU system guest (F-06c is not in this part). `nmbd` is unchanged (sizes as on
  `main`).

### Fix round 1 (2026-11-12)

- `tools/pyref.sh selftest` in the existing Debian 13 root (snapshot `20261110T000000Z`, Python 3.13.5; no new
  download): 23 of 23 pass, 3 min 5 s; record `tests/golden/PYREF_SELFTEST.tsv` (native commit `e22d259`, harness
  `c1b4c98f...`). Before that, parts were run alone while fixing (`NMB_PYREF_SELFTEST_ONLY`): T-CAP-8 with the old
  hook and driver failed 8 of its 13 checks (the new ones), with the new hook all passed; the first try of the guard
  from the audit event failed every SQLite case with `ProgrammingError` (decision 17).
- `tools/pyref.sh capture selftest` on the three committed cases through the new write path (scan first): captured,
  0 search hits, privscan 0 hits; only `provenance.driver` changed (`e22d259`), the `python` fields are byte-identical.
- `TestLengthOnlySpanInsideFrame` under `qemu-arm-static` (arm v7 binary): fails with the old `validate.go`, passes now.
- The gate, `NMB_GATE_JOBS=1 GOFLAGS=-p=1 tools/gate.sh` at `c115bde`, tree clean, 2026-11-12T09:08:35Z, PC x86_64
  with 4 threads and 1841 MiB, go1.27.4, private list not used: **exit 0, 0 failed entries**
  (`build/gate/20261112T090835Z-gate-2376750/summary.tsv`). prepare 5/5 (PC, network); deps tidy and depcheck
  (GOPROXY=off); build matrix amd64, arm64, armv7, mips, mipsle (cross, CGO_ENABLED=0; `nmbd` sizes unchanged);
  analyse 11/11 (govulncheck with network); test A (amd64, race, offline; T-P0-1 runs here only) and B (amd64,
  Chatham, shuffled); C and D (QEMU user mode arm64) and E and F (QEMU user mode arm v7): 9 test binaries each, all
  four golden packages among them; G mips and mipsle compile only; fuzz 6 targets 30 s each; register check and
  test; scan tree and dist (without the private list); gate self-test 15/15.
- Never run: the history scan, the scans with the private list, a QEMU system guest (F-06c, not this part), a
  capture on another machine, the Debian root rebuild, a real C or mixed adapter, the mips tests (compile only).
  Nothing ran as root; the box was not touched.

## 5. Not done, not verified

- The component groups' calls in the driver (`nmbcap_calls.py` holds only `selftest`): F-05b..F-05e. A capture of
  another group is refused by the driver ("no call ... yet").
- The privacy scan of the capture ran without the private list (`NMB_PRIVATE_VALUES` not set); the orchestrator
  repeats it before the merge.
- Not tried: a re-capture on another machine (the verifier re-runs `tools/pyref.sh selftest`), the Python web
  server in the capture root (S-01's analyst), a real `mixed:` launcher (P-13), the C adapter (X2-01).
- `--help` of the other `bin/` commands, `nmb-invasive-log` and `nmb-helper` (KF-0063): F-05d.
- Known limits found in fix round 1: captured code that calls `conn.set_authorizer(...)` itself replaces the ATTACH
  guard (the reference never does; a component capture that does needs a new guard); a Python float whose value is an
  integer above 2^53 (`1e16`) fails the merge (closed) instead of being recorded, since the case format has no form
  for it; the 10 s limit per differential input is set (`/batch/limit`, `timeout -k 2`) but not proved by a planted
  slow input (it would cost the self-test 4 x 10 s).
- Known limits found in fix round 2: the `events` property of a --help case is compared only with the Python side
  (decision 19), so a native --help that tries an action is caught by the component's own fakes (F-06), not by this
  property; a file's time stamps are searched for (decision 22), not frozen, since the file system sets them; the
  `expected` column of `report.tsv` is `-` where the comparison does not tell the expected value at that field (for
  example when expected differs from both sides there); the zone check runs in the driver inside the root, not in
  the gate (the gate's machine has another zoneinfo).
- Known limit of fix round 2, closed in fix round 3: the file names of differential inputs are now checked against a
  plain-name pattern (decision 23).
- Known limits found in fix round 3: a Python run that is killed after its 10 s (or fails) stops the whole
  differential run with exit 2; the input is named and its runs are kept, but protocol 1 has no line for "killed"
  (request 11); the case format has no expected audit events outside the --help property `events` (request 11); a
  symbolic link swapped into `tests/golden/inputs/` between the check and the copy of `goldentool stage` is not caught
  (a local change of the PC's own tree, not an input); an unhooked wrapper shell can read `/batch` (the inputs of its
  batch, read only, made-up data) and `/cap` (the driver), which the hook refuses to Python (Review round 3, minor 13).

## 6. Requests to the orchestrator and the integrator

1. `CHANGELOG.md`, `[Unreleased]` / Added (T-CL-1 looks for a line starting with `- Phase 0 reference`): "Phase 0
   reference: golden cases captured from the Python version and reviewed against the fault register, and the
   comparison harness (Python and native, same input)". Since fix round 1, T-CL-1 applies once `WORK_STATUS.md` marks
   F-05 or one of its parts `accepted`: the merge commit that marks F-05a accepted must carry this line too, or the
   gate of `main` fails T-CL-1 (that is the check).
2. `tools/gate.sh`: among the "Not done by this gate" lines, `python reference: not run by this gate (tools/pyref.sh
   selftest of <date>, harness unchanged since)` with the date from `tests/golden/PYREF_SELFTEST.tsv`; the knob
   `NMB_GATE_PACKAGE` (checked against `^[A-Z][0-9]?-[0-9]{2}[a-z]?$`, written into `environment.tsv`, named in the
   knob list). `goldenfile` already validates it and refuses a malformed value.
3. `tools/lib.sh`: one function for the `NMB_SRC` check of `tools/register.sh` lines 14-19, called by `register.sh`
   and `tools/pyref.sh` (`pyref_src_checked` keeps a copy until then).
4. `docs/DEVELOPMENT.md` knobs table: `NMB_PYREF` (default `ad3758c`), `NMB_PYREF_SNAPSHOT` (default
   `20261110T000000Z`), `NMB_PYREF_ISO` (the I-06 amd64 netinst ISO), `NMB_PYREF_KEEP` (keep batch folders),
   `NMB_PYREF_SELFTEST_ONLY` (a part of the self-test; the record is then not written), `NMB_GATE_PACKAGE`.
   `tools/README.md`: rows for `pyref.sh` and `differential.sh`.
5. `docs/DEPENDENCIES.md`, rows of kind `system`, use `build only` (PC only; nothing reaches `nmbd`; run, never linked):
   Debian 13 `python3` 3.13.5 (PSF-2.0) and `libsqlite3-0` 3.46.1 (blessing, public domain) inside the capture root;
   `mmdebstrap` 1.4.3 (Expat) and `bsdtar` 3.7.2 (libarchive, BSD-2-Clause; reads the ISO and the keyring package) on
   the PC; the PC's `python3` 3.12.3 is not used by the harness. No Go dependency was added. Optional, not requested: `golang.org/x/text` for NFC (3.5).
6. F-06 `hermeticcheck`: `tests/golden/p0_test.go` imports `os/exec` to re-execute its own test binary (T-P0-1, the
   brief's helper-process design); a row for it is needed when the check exists. `goldenfile` reads no clock.
7. `WORK_STATUS.md`: F-05a code done (fix rounds 1, 2 and 3 done), waiting for its verifier.
8. `tools/gate.sh` (fix round 1): print the group lines of the gate use (brief 5.5 "prints not built: N cases") among
   its closing lines, for example the output of `go test -count=1 -v -run '^TestGateUseOfEveryGroup$' ./tests/golden |
   grep -E 'not built|run by'`. The test itself runs in A-F, but `go test ./...` shows a passing test's lines only
   with `-v`.
9. Brief decision before F-05d (fix round 1, verifier minor 5): the child-hook rule ("a wrapper case whose child wrote
   no events file fails", 3.8) fails `nmb-helper --help`, which reaches its usage branch (`bin/nmb-helper@ad3758c`) without starting Python, so the KF-0063 property case of 3.8 cannot be captured. Proposal: a `command`
   case may declare that its wrapper starts no Python (`"python_child": false`); the merge then requires that no events
   file exists. A missing file can only mean "no Python started" in the capture root, because the hook fails to load
   only with a planted `/etc/python3.13/sitecustomize.py`, and `sandbox.sh` plants one only for the self-test (T-CAP-14,
   option `etc_site`). Not implemented: it changes the case format of the brief. Still open after fix round 2 (verifier
   minor 8): with decision 19 the property case of `nmb-helper --help` has its form, but it still cannot be captured.
10. Brief confirmation (fix round 2): the --help property form of decision 19 (encoding `properties`; `events`
    compared only with the Python side) and the exchange reference of decision 20 (`python_sha256` of `input.frames`)
    fill gaps the brief left to the reviewer and to F-05; and decision 22 widens the source search of 5.3 point 6 by
    the file-time names (the verifier's proposal). If the orchestrator wants them otherwise, they are local to
    `goldenfile/properties.go`, `state.go`/`decode.go` and `goldentool/search.go`. Fix round 3 adds decisions 23-27
    (differential inputs checked as cases, the child's module list, `provenance.driver` as the last harness commit, the
    gate-use form of `TestGolden`, naive ISO text); they are local to `goldenfile/state.go`, `gateuse.go`,
    `capture/site/sitecustomize.py`, `capture/nmbcap_run.py` and `capture/batch.sh`.
11. Brief decisions before F-05b (fix round 3, verifier minors 4 and 7): (a) an `expected.events` field for cases whose
    fault shows only as an audit event with equal output (brief 3.2 P11: Python looks GeoIP up, expected no look-up),
    with its comparison rule against native sides that record no events (today such a fault cannot be marked
    `python_wrong`: `checkNotFrozen` sees expected equal to python); (b) a protocol line for a differential input whose
    Python run was killed after 10 s (an error kind such as `python:timeout`, so a hanging fuzz input becomes a
    finding instead of stopping the run with exit 2). Both change the case format or protocol 1, so they wait for the
    brief.
12. F-05d: with decision 24 the capture of `nmb-factory-reset` (group `cli`) will search `nmb/common/backup.py`, whose
    file-time lines (`@ad3758c:586, 595, 596, 614`, `st_mtime`) are hits that `groups.tsv` must allow with a reason (or
    the case declares the behaviour); the self-test's `--help` cases run no search.

## 7. Fix round 1 (findings of the independent verifier, 2026-11-12, at `3fb8ffc`)

Commits `e22d259` (the fixes), `4ad5f74` (self-test record and re-captured cases), `c115bde` (planted zone cases), and
this notes commit. Every finding was fixed at its cause; none was found wrong. "Fails before" means the new test was
run once against the old code and failed.

### Blocking

| Finding | Cause and fix | Tests |
| :--- | :--- | :--- |
| B1 gate red on T-CL-1 | T-CL-1 demanded on the package branch a line that only the merge can add (shared file). The brief says "once F-05 is merged": the rule now applies as soon as `WORK_STATUS.md` marks F-05 or a part F-05a..F-05e `accepted`, and then fails without the line; before that it logs that it is not applied. So `main` fails the moment F-05a is marked accepted without the changelog line (request 6.1). | `TestChangelogPhase0Entry`, `TestChangelogRulePlanted` (merged without the line fails; with it, or on a branch, passes) |
| B2 SQLite URI past the allow list (security) | The `sqlite3.connect` event does not say `uri=True`, and the hook judged `file:...` only as a relative name. Now a `file:` name is judged both ways and must pass both: as a plain name and as an SQLite URI read as `sqlite3ParseUri` does (empty or `localhost` authority, path up to `?`/`#`, `%HH` decoded, `%00` refused, only `mode`, `cache`, `immutable`, `nolock` with their listed values; `vfs=` and anything else refused). The same class: `ATTACH` and `VACUUM INTO` open files in C with no audit event (seen on 3.12: both reach the authorizer as `SQLITE_ATTACH`, a bound `ATTACH ?` without its name), so every connection gets an authorizer that refuses an attached file outside the case (and a name it cannot see), through a `sqlite3.connect` wrapper (decision 17). Only the case folder and memory are allowed for SQLite, through every form. | T-CAP-8 in the self-test, 13 checks: URI outside (named), URI with `//localhost` and `%78`, URI inside passes, `vfs=` refused, ATTACH outside (named), bound ATTACH, ATTACH inside passes, VACUUM INTO outside. Fails before: with the old hook 8 of the 13 failed; with the new one all pass |
| B3 gate use not at group level | `RunCases` checked "no native result" and stale cases only when a component calls it. New `Suite.GateUse` (`goldenfile/gateuse.go`), run by `TestGateUseOfEveryGroup` in every gate run: a group with `go_package` `-` gives the line `not built: N cases` and fails when its owner is accepted and it has cases; a group with a `go_package` must have a Test function in a `_test.go` file this platform builds that calls `RunCases` with the group's name (a literal or a top-level string constant), or its cases have no native result; every stale case fails when `NMB_GATE_PACKAGE` is responsible for it, whether or not its group is built. `go_package` is now read by Go code. The lines are visible with `-v` (request 6.8 for the gate's own output). | `TestGateUseOfEveryGroup` (the real table: 23 groups not built, `selftest` run by its package), `TestGateUsePlanted` (9 situations: not built with the owner not accepted / accepted, a package without `RunCases`, with another group's, in a file this platform does not build, with the group's literal, with a constant; a stale case with an unrelated gate package and with the responsible one) |

### Minor

| Finding | What was done | Tests |
| :--- | :--- | :--- |
| 32-bit span overflow | `s.Offset > n \|\| s.Length > n-s.Offset`, no sum | `TestLengthOnlySpanInsideFrame`; fails before under `qemu-arm-static` ("sum above int32: accepted"), passes now |
| bridge-only rule not enforced | `goldentool kinds-within GROUP SIDE KINDS`; `differential.sh` stops with exit 2 when a `mixed:` side declares a kind or call beyond its bridge surfaces | `TestKindsWithinBridge`; T-DIFF-8 `d8-nonbridge` (a stub declaring `text parse_int` and answering correctly; before: exit 0) |
| section 9 for c and mixed | `other_side`: `nmb_offline`, `env -i` with `PATH`, an empty `HOME` and its own `TMPDIR`, `timeout -k 2`; the input folder read only while the side runs; `ReadLines` reads through `readBounded` (size from `Stat`, `LimitReader`, regular files only) | `TestReadLinesRefusesBrokenOutput` (a sparse file of 64 MiB + 1 and a folder); T-DIFF-8 with the stubs |
| aliased host-fact calls missed | the function names are searched bare (`f?statvfs`, `disk_usage`, `getnode`, `uuid1`, also inside `getattr` text); `os.times` with its from-imports and `import os as`; `from resource/posix/_socket/multiprocessing import` | `TestSearchPatterns` (11 new lines, among them `_sh.disk_usage(p)`, `from os import statvfs`, `import os as _os`; 3 look-alikes that must not hit) |
| child hook vs `nmb-helper --help` | not changed: needs a brief decision before F-05d (request 6.9, with a proposal) | — |
| process outliving a run | `stage2.sh` (PID 1) kills every live process of the PID namespace after each run (`kill -9 -1`, zombies not counted) and fails that run with exit 70 and a message | T-CAP-13: a planted wrapper that leaves `sleep 30` behind fails each run, the message names it, the next case of the same batch passes |
| `"dt": null` passed | the time argument must be non-empty text | `TestCaseSchemaRefusesPlanted` (null refused, text accepted) |
| four-run rule not checked | `goldenfile.RunsOf(zone)` is the one rule, used by the loader (`provenance.runs` must equal it, in order) and by `goldentool case-runs` | `TestProvenanceNamesTheFourRuns` |
| python_wrong without `python_sha256` | a reviewed case (verdict not `open`) with a `python` field needs `review.python_sha256` (rule 7), so T-REV-3 always has the reviewed field | `TestReviewedCaseNeedsPythonHash` |
| `known` too wide | `Known` holds the case's expected output; a Python-versus-other difference is known only when the other side gives `expected`, and only when the input file is the case's own input (canonical comparison, not the file name alone) | `TestCompareSidesClassifies` (expected 3: three findings, no known); T-DIFF-2 still "0 findings, 2 known" |
| number form not idempotent | an integer value above 2^53 and below 1e21 is refused in float form too (`1e16`); `jsonable` writes Python ints above 2^53 as decimal text; `ADAPTER_PROTOCOL.md` says so | `TestCanonicalNumbers` (four new refusals; every accepted form reads back to itself) |
| 120 s instead of 10 s | `/batch/limit`: 120 s per capture run, 10 s per differential input, killed after it (`timeout -k 2`) | not proved by a planted slow input (section 5) |
| three mutants survived | tests for each | `TestCaseIDMatchesFileName`, `TestNonUTF8TextStaysBytes`, `TestWithheldValueNeedsSHA256` |
| T-CAP-16 mask not written | the driver now applies `patch` (decision 16); the self-test group lists `nmb.netd.kernel.SYSFS_NET`; a fake tree with one wireless interface | T-CAP-16: `rps_cpus` and `xps_cpus` hold `ff`, `rps_flow_cnt` 4096, the per-interface `/proc/sys` write recorded |
| `--cases` / `--kinds` parsing | both loops take the flag without a value and need a value for the others | T-DIFF-2 `d2-first` (`--cases` before `--group`) |
| harness hash without goldenfile | added (decision 6) | T-CASE-5 with the new record |
| report keys in clear | `Diff.Safe`/`ReportPath()`: object keys of field paths as `#<12 hex>`; the gate's own messages keep the keys | `TestReportHashesObjectKeys` (an address and a host name as keys appear in neither file) |
| privscan after the write | `cmd_capture` merges into copies in the batch folder, scans them with the golden folder, and writes them only after the scan passed | T-CAP-6: a hit made of parts (the input holds no flagged value) fails and leaves the case file byte-identical; a clean case is written |
| shared-file requests | still open: section 6 (1-7), new 8 and 9 | — |

Also found and fixed: the verifier's scratch probe had left `tests/golden/capture/__pycache__/nmbcap_hook.cpython-312.pyc`
in the work tree; the harness hash counts every file there, so it was removed (a generated cache, no data).

## 8. Fix round 2 (findings of the independent verifier, 2026-11-12, at `ae94011`)

Commits `1371ae4` (the fixes, their tests and the documents), `db6ef31` (self-test record and the three cases
re-captured), and this notes commit. Every finding was fixed at its cause; none was found wrong. "Fails before" was run
against `ae94011`: a scratch test on the old API (`ParseLine`, `CompareSides`, planted cases; deleted afterwards) and
the new goldentool test on an export of `ae94011`. "Mutation" means the check or fix was disabled in a scratch copy of
the tree and its test then failed (38 mutations, each caught; a first run left one surviving, which led to a new case
in `TestCompareSidesSymmetric`, and five that did not compile, which were rewritten into compiling forms).

### Blocking

| Finding | Cause and fix | Tests |
| :--- | :--- | :--- |
| B1 frames of other sides' lines not validated (security) | `ParseLine` checked only encoding and output, and `frameEqual` took the length-only spans of the wanted side, whichever side that was, indexing without a bound check. Now every field of a line is checked as the same field of a case (`Line.checkForm`: frames with direction, lowercase hex, at most 4,096 of at most 64 KiB, no `length_only`; error kind native or `python:<type>` from side python only; log levels; watched events), a bad line is a usage error (exit 2). Length-only fields belong to the recorded frame only (decision 21): both sides of a pair get the input recording's fields, native `Output` frames drop theirs, `frameEqual` fails closed (bad hex equals nothing, a span outside the frame masks nothing). The side-against-recording comparison moved from goldentool into `goldenfile.CompareSides` (one comparison code), which now takes the decoded inputs. | `TestParseLineRefusesBadFields` (12 refusals), `TestCompareSidesSymmetric` (own span, span at -5, span at 2^31-1, recorded nonce, frame beyond the recording; both orders), `TestFrameEqualFailsClosed`, goldentool `TestCompareStopsOnBadLine`. Fails before: `ParseLine` accepted all four planted lines, `CompareSides` gave 0 and 1 results by order and panicked "index out of range [-5]"; the goldentool test gave exit 0, 0 and 1 instead of 2 |
| B2 `--help` property normalisation missing | The case format had no form for properties, so T-REV-3's counterpart refused the brief's `same` property case. Now `expected.encoding` `"properties"` (decision 19), required for a --help input and refused elsewhere, compared by `CommandProperties` in the gate, in T-REV-3 and pairwise in the differential use; `plant-review` writes it. | `TestHelpComparedByProperties`, `TestHelpPairsInDifferential` (only --help inputs), `TestHelpCaseIsPropertyCase` (same loads; nmb-helper-like python_wrong and an events-only difference load; 10 refusals), `TestHelpCaseGateCompare`; self-test T-CAP-14: the planted review of the captured `nmb-cli --help` validates as `same` with `{"case_folder_changed":false,"events":0,"rc":0,"stderr":"empty","stdout":"text"}`. Fails before: the planted same property case was refused ("expected.encoding "properties" is not utf-8, hex, json or none") |
| B3 exchange cases could not gate | T-REV-3 required a captured `python` field, which an exchange never has. The recording is now its Python side (decision 20): T-REV-3, rule 6 c and rule 7 use `input.frames`; an exchange case with a `python` field is refused. | `TestExchangeCaseGates` (same and python_wrong load and gate; 6 refusals incl. a frozen fault hidden in expected's own length-only field), `TestExchangeRecordingChangedIsStale`, `TestExchangeCaseThroughRunCases` (in-process `RunCases` of two exchange cases, one with a length-only byte; a differing frame 2 fails `Compare`), T-P0-1 with "gating exchange case that matches/differs" (race, amd64), `TestRecordingDifferenceKnown`. Fails before: the planted same exchange case was refused ("verdict same needs a captured python field") |
| B4 section 9 validations unproved (security) | The checks existed but no test planted a value just outside a limit. Tests now plant each limit from both sides. | `TestHostBlockLimits`, `TestSinkWritesUnderProcSysOrSys`, `TestPatchPathInsideCaseFolder`, `TestExchangeLimits`, `TestDeclaredEventCarriesNoOutcome`, `TestInputFileSizeLimit` and `TestCaseFileSizeLimit` (exactly 1 MiB loads; 1 MiB + 1 refused by its size before it is read: the file is mode 000), `TestSymlinkedCaseFile` (Load, LoadGroup and CaseFiles on their own), `TestInputKindOfGroup`, `TestSinksOfGroup`. Mutation: each of the 14 checks of the finding (host CPUs, uname, ids; sinks writes; patch path; declare; frame count; frame size; size of an input and of a case file; Lstat in readSmall; CaseFiles; kind of group; sinks of group) disabled alone makes its test fail |

### Minor

| Finding | What was done | Tests |
| :--- | :--- | :--- |
| 1 hermeticity: file times, other wall clocks | decision 22: file-time names searched; `CLOCK_TAI`, `CLOCK_REALTIME_COARSE`, `CLOCK_REALTIME_ALARM` frozen to the case clock | `TestSearchPatterns` (9 new lines); T-CAP-12 checks the four new clock reads in both zones; old freeze module on the PC's Python: TAI and coarse not frozen, new: frozen |
| 2 unknown zone read as UTC | the driver refuses a run whose `TZ` is not a TZif file of the root's zoneinfo (exit 2, the zone named) | T-CAP-3: a case with zone `Mars/Olympus` fails its runs naming the zone |
| 3 register parser | package ids need word boundaries; an entry ends at any heading | `TestRegisterEntryBounds`; all 498 review hashes identical before and after (`goldentool hash-kf`), package lists of all 499 rows unchanged |
| 4 `now_ms` 0 in the child hook | the child takes the default only when `now_ms` is null | T-CAP-14: a planted wrapper's child prints `int(time.time())`: `0` with `now_ms` 0, `1798761600` without |
| 5 T-DIFF-8 `d8-lying` | the lying mixed stub declares the bridge kinds only and then gives no line for the bridge call it was sent | T-DIFF-8: exit 2 and "side mixed:selftest-1 gave 0 lines for 1 inputs" in the log |
| 6 T-DIFF-5 direction | corpus input c4: 4,301 digits, above Python's `int()` digit limit: Python raises (`refused`), the native side reads 5 | T-DIFF-5: c4 reported as a finding on `encoding` and `error_kind` with both sides' values |
| 7 report layout | `report.tsv`: input, group, field, one column per side and `recording`, `expected`, class, faults (decision in `ADAPTER_PROTOCOL.md`); the self-test reads columns by header name | `TestReportColumnsPerSide`; T-DIFF-5, -6, -8 through the new layout |
| 8 request 6.9 open | still open (section 6, request 9); the property form exists now | — |
| 9 deviations | none needed | — |
| 10 F05-P5 by analogy | the case's `review.note` says so (not hashed, the review stays valid) | — |
| 11 verified correct | — | — |

### What ran where (fix round 2)

- PC (x86_64, 4 threads, 1841 MiB, go1.27.4, one job): `go test -count=1 ./tests/golden/...` all pass; T-P0-1 with
  `-race`; `tools/analyse.sh gofmt vet staticcheck gosec cleancode gocyclo` ok; `shellcheck -x --severity=style` over
  every script; the 38 mutations in a scratch copy.
- `tools/pyref.sh selftest` in the existing Debian 13 root (snapshot `20261110T000000Z`, Python 3.13.5; no new
  download), 2026-11-12 10:33-10:39 UTC: 23 of 23 pass, harness `0a7c1c22...`, native commit `1371ae4`; every new check
  was seen in its log (the Mars zone refusal, the child clock 0, the property expected, the four clock reads, the
  `d8-lying` message, the c4 rows).
- `tools/pyref.sh capture selftest`: the three committed cases captured, source search 0 hits, privscan 0 hits (private
  list not used); only `provenance.driver` changed (`e22d259` to `1371ae4`).
- The gate, `NMB_GATE_JOBS=1 GOFLAGS=-p=1 tools/gate.sh` at `5f76230`, tree clean, 2026-11-12T10:42:25Z, PC x86_64 with
  4 threads and 1841 MiB, go1.27.4, private list not used: **exit 0, 0 failed entries**
  (`build/gate/20261112T104225Z-gate-2671685/summary.tsv`). prepare 5/5 (PC, network); deps tidy and depcheck
  (GOPROXY=off); build matrix amd64, arm64, armv7, mips, mipsle (cross, CGO_ENABLED=0; `nmbd` sizes unchanged); analyse
  11/11 (govulncheck with network); test A (amd64, race, offline; T-P0-1 with its exchange scenarios runs here only) and
  B (amd64, offline); C and D (QEMU user mode arm64) and E and F (QEMU user mode arm v7), the four golden packages
  PASS in each; G mips and mipsle compile only; fuzz 6 targets 30 s each (`FuzzLoadCase`, `FuzzParseLine` among them);
  register check and test; scan tree and dist (without the private list); gate self-test 15/15 in copies of the
  repository.
- Never run: the history scan, the scans with the private list, a QEMU system guest (F-06c), a capture on another
  machine, the Debian root rebuild, a real C or mixed adapter, the mips tests (compile only). Nothing ran as root; the
  box was not touched.

## 9. Fix round 3 (findings of the third independent review, 2026-11-12, at `4e2ce93`)

Commits `7d64959` (the fixes of all three blocking findings and of the minors 1, 2, 3, 5, 6, 8, 9, 10, 11, 12),
`14ce867` (self-test record and the three cases re-captured), `aeffaad` (minor 6 made stricter: a helper of the
component's own before `RunCases` still passed; and the input-name limit of section 5 closed, since the harness changed
anyway), `a9ab64c` (self-test record of the final harness, cases re-captured), and this notes commit. Every finding was
fixed at its cause or is listed with its reason; none was found wrong. "Fails before" means the new test was run once
against the old code (an export of `4e2ce93` with the new test files copied in, or the fault planted back into the
work tree for one run and then removed; both said per row) and failed there.

### Review round 3

| Finding | Cause and fix | Tests, and what failed before |
| :--- | :--- | :--- |
| B1 the source search misses the modules of a wrapper's Python child | The driver listed its own `sys.modules` and `bin/<command>`; the child hook (`site/sitecustomize.py`) recorded events only, so the imports of `python3 -c ...` started by a `bin/` wrapper were never searched. Fix (decision 24): the child registers an `atexit` handler that writes its `/ref` modules (`nmbcap_hook.ref_modules`, the same function the driver now uses) into its events file; `read_child_events` adds them to the run's `modules`; a child that loaded the hook but wrote no list is a violation `child.modules` and fails the case. | Self-test T-CAP-16 (6 new checks): the planted wrapper `planted-child-import`, whose child imports the planted module, is captured; its run lists `nmb/_planted_hostfact.py`; the search exits 5 and `_search.tsv` names the hit; with the `groups.tsv` allowance it passes; the planted wrapper `planted-exit` (`os._exit(0)`) fails its case "ended without its module list". Fault planted once: the three driver files of `4e2ce93` put back for one run of `NMB_PYREF_SELFTEST_ONLY="st_cap_14 st_cap_16"`: these five checks failed ("the child's module not in the run's module list", "planted os.statvfs in a wrapper's child passed the search", "the child's hit not in _search.tsv", "a child without its module list passed", "the missing module list not named"); with the fix all pass. The reviewer's case now: the `nmb-factory-reset --help` run lists `bin/nmb-factory-reset`, `nmb/__init__.py`, `nmb/common/__init__.py`, `nmb/common/backup.py` (request 12 for its file-time hits) |
| B2 a symbolic link earlier in a differential input's path (security) | The per-part `Lstat` check was only in `Suite.Validate` (cases); `goldentool stage` and `RunProtocol` decoded differential inputs with `ParseInput` alone, and `copyTree` refused a link only as the last part. Fix (decision 23): `CheckInputFiles` (the case check, now one function) and `Suite.ValidateInput` (the group's rules and `CheckInputFiles`); `stage` runs both before writing anything, `RunDifferential` before the adapter sees an input, `RunProtocol` checks the paths. | goldentool `TestStageRefusesLinkedInputFolder` (`db`, `file`, `meminfo` through `selftest/link/...`, `tree` `selftest/link/sub`: refused naming the link, no `inputs/` staged; a plain input staged with its bytes); goldenfile `TestRunProtocolRefusesLinkedInputFolder` (a linked folder and a missing file: usage error; a plain file passes). Fails before (export of `4e2ce93`): stage exit 0 for all four fields with `inputs/` staged; `RunProtocol` returned nil for both |
| B3 T-DIFF-6 has no vector of another length that only the length rule can see | The only such vector also differed at an unmasked byte at a shared offset. Fix (test only): four vectors against the recorded nonce frame `00112233` (span offset 1, length 2) that differ at no unmasked shared offset: `00aabb3344`, `0011223344` (longer), `00aabb`, `001122` (shorter); each must give exactly one finding on `frame 1 data`. | `TestExchangeFramesCompared`. Fault planted once in the work tree (`if len(w) != len(g) { return false }` removed from `frameEqual`): both longer vectors gave no finding and the shorter one panicked (`index out of range [3] with length 3`); restored, the test passes |
| Minor 1 an `allowed` search row is not held against `groups.tsv` | Fixed: `CheckSearch` requires the row's `path:line:name` in the group's `host_fact_allow`. | `TestSearchRecordOfCapturedGroups`: the planted allowed row fails ("no longer allows") until the planted `groups.tsv` lists it. Fails before: accepted |
| Minor 2 a differential input's sinks are not held against the group | Fixed with B2 (`ValidateInput` holds sinks, patch, kind and call). | goldentool `TestStageChecksTheGroup`: a write sink in groups `tether` and `config`, a kind and a call the group has not: refused; a patch of another group: refused (held before too); a write sink of `selftest`: staged. Fails before: the four new refusals were exit 0 |
| Minor 3 the Python line ignores the case's `error_kinds` | Fixed: `python-line GROUP INPUTFILE RUNS`: for the input of a case (the file of the case's name holding the case's input, canonical comparison, as `differential.sh --cases` writes it) the case's own table, as `reference()` reads the case's python side; else the group's `errors` column. `ADAPTER_PROTOCOL.md` says so. | goldentool `TestPythonLineUsesTheCaseTable` (case input: `not_a_number` from the case; another input under the case's name and another name: `refused` from the column). Fails before: `refused` for the case's input |
| Minor 4 no expected events outside the --help property | Not changed: a design gap of the case format; an `expected.events` field and its rule against sides that record no events need the brief (request 11 a), for F-05b's GeoIP case of 3.2 P11. | — |
| Minor 5 the harness hash leaves out `tests/golden/selftest/` and the selftest row | Fixed: `HarnessFiles` holds `tests/golden/selftest`; the hash adds the line `tests/golden/groups.tsv#selftest` with the row's SHA-256 (a table without the row is an error). | `TestHarnessHashCoversSelftestAdapterAndRow` (the adapter and the row change the hash, another row does not). Fails before: neither changed it, and a table without the row gave a hash |
| Minor 6 a `TestGolden` that skips before `RunCases` counts | Fixed (decision 26): `RunCases` must be a statement of the function's own body with only `t.Helper()` and `t.Parallel()` before it. The first form of the fix (`7d64959`: no return and no `Skip`/`SkipNow`/`Skipf`/`Goexit`/`Exit` before it) still passed a helper of the component's own that skips, so `aeffaad` allows nothing else. | `TestGateUsePlanted` with `plantedQuietEnds`: `t.Skip`, a conditional `SkipNow`, a `return`, `os.Exit`, a helper of its own before the call, the call only in a branch and only in a closure: each fails the group; `t.Helper()` and `t.Parallel()` before and `t.Skip` after pass. Fails before (export of `4e2ce93`): all seven passed |
| Minor 7 one Python input that fails or times out stops the run, unnamed; batch folders left behind | Partly fixed: `pyref.sh adapter` names the input whose runs failed or ran out of time and keeps its batch folder, saying where (`adapter_stop`); exit 2 stays (protocol 1 and `differential.sh`'s exit 2 "a side that failed or ran out of time"). Not changed: a protocol line for a killed input (request 11 b), and the 10 s limit is still not proved by a planted slow input (section 5). Batch folders of failed runs are kept on purpose (`capture` says so too); `selftest` clears them. | — (message only; shellcheck) |
| Minor 8 `case_folder_changed` sees file bytes only | Fixed: `snapshot_case` records every entry by state (`entry_state`: a folder by its mode, a file by mode and SHA-256, a link by its target, never followed). | Self-test T-CAP-14 (2 new checks): the planted wrapper `planted-mkdir` (`mkdir empty-folder`, `chmod 700 home`) gives `["empty-folder","home"]`. Fault planted once (the old driver files of B1's run): the check failed |
| Minor 9 `provenance.driver` is `HEAD`, blind to local changes | Fixed (decision 25): the last commit that changed a harness file, `+local` with local changes. | goldentool `TestHarnessFilesCommand`; the re-captures wrote `7d64959`, then `aeffaad` (the last harness commits); at `a9ab64c` (the record commit after it) the same `git log` still gives `aeffaad` |
| Minor 10 any non-empty text is a local-time argument | Fixed (decision 27): naive ISO text only. | `TestCaseSchemaRefusesPlanted` (`plantedLocalTimeRules`): four naive forms load; an offset, `Z`, `now`, a blank, `01/01/2027` and a number are refused "naive ISO text". Fails before: four of the six loaded, two were refused by the old rule's message |
| Minor 11 no test pins the patch column | Fixed: `TestPatchColumnIsTheBriefs` pins the whole column (`selftest` and `sysctl` `nmb.netd.kernel.SYSFS_NET`, `tether` `nmb.netd.interfaces.SYS_CLASS_NET`, every other group none). | Mutation (`nmb.netd.kernel.PROCNET` added to `tether`): fails |
| Minor 12 no negative test of `ParseLine`'s side check | Fixed: `TestParseLineRefusesUnknownSide` (`rust`, `mixed:`, `Go`, `mixed:Upper` refused as usage errors naming the side; the four side forms accepted). | Mutation (the `ValidSide` check removed): the four bad sides were accepted |
| Minor 13 `/batch` and `/cap` in the capture root | Not changed: `/cap` is the driver the interpreter runs (read only, named in the README's root list); `/batch` holds the batch's inputs, read only. The hook refuses both to Python; only an unhooked wrapper shell could read them, the inputs are made-up data of the same batch and no state passes between runs (fresh `/tmp` per run, every leftover process killed). Hiding `/batch` per run needs a mount namespace per run in `stage2.sh`; left as a known limit (section 5). | — |
| Minor 14 verified as fine | Nothing to do. | — |

Also done with the harness change: the known limit of section 5 on input file names (decision 23), with
`TestInputFilesRefusesOddNames` (a space, a new line, a leading `-` or `.` refused; fails before: all four accepted).

### What ran where (fix round 3)

- PC (x86_64, 4 threads, 1841 MiB, go1.27.4, one job, `nice -n 10`): `go test -count=1 ./tests/golden/...` all pass;
  T-P0-1 with `-race`; `tools/analyse.sh gofmt vet staticcheck gosec cleancode gocyclo shellcheck scriptrules nosec`
  ok; `tools/scan.sh tree` ok. The before-runs of the new Go tests on an export of `4e2ce93` (as listed above), the two
  mutations of minors 11 and 12 in a scratch copy, and the two faults of B1 and B3 planted in the work tree once each
  and removed (the work tree's files compared byte by byte with the fixed copies afterwards).
- `tools/pyref.sh selftest` in the existing Debian 13 root (snapshot `20261110T000000Z`, Python 3.13.5; no new
  download): at `7d64959` 23 of 23 pass (6 min 17 s); at `aeffaad`, 2026-11-12 12:10-12:19 UTC, 23 of 23 pass (9 min 19
  s, other agents were building), harness `5d25e12e...`, native commit `aeffaad` (record committed in `a9ab64c`).
- `tools/pyref.sh capture selftest` after each: the three committed cases captured, source search 0 hits, privscan
  0 hits (private list not used); only `provenance.driver` changed (`1371ae4` to `7d64959` to `aeffaad`), the `python`
  fields are byte-identical.
- The gate, `NMB_GATE_JOBS=1 GOFLAGS=-p=1 nice -n 10 tools/gate.sh` once at `9163dd7`, tree clean,
  2026-11-12T12:23:36Z, PC x86_64 with 4 threads and 1841 MiB, go1.27.4, private list not used: **exit 0, 0 failed
  entries** (`build/gate/20261112T122336Z-gate-3018953/summary.tsv`). prepare 5/5 (PC, network); deps tidy and
  depcheck (GOPROXY=off); build matrix amd64, arm64, armv7, mips, mipsle (cross, CGO_ENABLED=0; `nmbd` unchanged by
  this part); analyse 11/11 (govulncheck with network); test A (amd64, race, offline; T-P0-1 runs here only) and B
  (amd64, offline); C and D (QEMU user mode arm64) and E and F (QEMU user mode arm v7): 9 test binaries each, the four
  golden packages PASS in each; G mips and mipsle compile only; fuzz 6 targets 30 s each (`FuzzLoadCase`,
  `FuzzParseLine` among them); register check and test; scan tree and dist (without the private list); gate self-test
  15/15 in copies of the repository. The only commit after the gate run is this docs-only one; `tools/scan.sh tree
  dist` is run again on it.
- Never run: the history scan, the scans with the private list, a QEMU system guest (F-06c), a capture on another
  machine, the Debian root rebuild, a real C or mixed adapter, the mips tests (compile only), the 10 s differential
  limit with a planted slow input. Nothing ran as root; the box was not touched.
