# C-07b notes (part: `internal/ownaction/spans` only)

Brief: `docs/briefs/C-07.md@d18582e` 3.4.1, 3.4.3, 3.4.4, 5.1 (row `internal/ownaction/spans`), 6.3, 6.4.
Contracts read: F-04@11f8cd9 (F-04c 3.5.4, 3.5.5). This round writes only the leaf `spans` package (brief 1294);
the recorder, guard, sweeper, reader and IPC handlers of C-07b are not in it.

## Files

- `internal/ownaction/spans/spans.go`: `Span`, `Spans`, `Merge`, `Subtract`, `Length`, `Contains`, saturating add/sub.
- `internal/ownaction/spans/compute.go`: `Config` (spec graces), `Row`, `Boundary`, pure `Compute`.
- `internal/ownaction/spans/spans_test.go`, `fuzz_test.go`.

## Test ids

| Id | Test | Planted fault seen failing |
| :--- | :--- | :--- |
| T-C07-30 (helpers, SpanTest vectors) | `TestT_C07_30_SpanHelpers` | P5 touching spans not merged (`<` for `<=`); P7 `Contains` end exclusive |
| T-C07-30 (Windows math) | `TestT_C07_30_Compute` | P1 grace after 60 s; P6 open window not capped at `to`; P8 window started within 5 s after `to` dropped |
| T-C07-31 (classification inputs, 440 s case) | `TestT_C07_31_ClassificationInputs` (M-02 classifier fake) | P1 |
| T-C07-32 (reaction never own) | `TestT_C07_32_ReactionNotOwn` | P2 reaction filter removed |
| T-C07-33 (unclamped) | `TestT_C07_33_Unclamped` | P3 spans clamped to `from` |
| T-C07-34 (spans part: stand-in before boundary only) | `TestT_C07_34_LegacyBoundary` | P1; P4 `ts > boundary` for `>=` |
| FuzzSpans | `FuzzSpans` (sorted, disjoint, inside a source window + grace, order independent, reactions) | P9 `Compute` without `Merge` |

Every plant was applied one at a time, `go test` seen failing, and the file restored. Fuzz run locally:
`go test -fuzz=FuzzSpans -fuzztime=30s` (122k execs, pass).

Not in this part (need the store/reader, fakes not on main): T-C07-34 database cases, T-C07-35..39, T-C07-20..29,
T-C07-40..44, `FuzzOwnActionVerb`.

## Differences

- `Merge` drops a span with `End < Start` (Python would keep it and corrupt the merge); `Compute` drops a closed row
  with `end_ts < start_ts`. Invalid input, not a behaviour change for valid data.
- Additions saturate at the int64 range (Python ints do not overflow).
- `Compute` takes `max_open` per row (F-04c 3.5.2 per kind) and the reaction flag from the caller; the kind
  registry is not imported (leaf package). Which database gets legacy events (Python data only) and the boundary
  value are the reader's job (3.4.3); `Compute` applies `ts < boundary` and, without a boundary, the query range only.
- `Contains` is closed on both ends as Python (`a <= start_ts <= b`); `Subtract`/`Length` treat spans as `[start, end)`.

## Requests

- R1 (orchestrator): the grace constants are Go constants here until `spec/events/own_action.json` exists (F-04c 3.5.4);
  then generate them, and add `MIN_ISP_OUTAGE_SEC` there for M-02.
- R2: the `SpanTest` vectors live in the Go test table; a `spec/vectors/ownaction/spans-*` file is a shared-file
  change for the orchestrator if wanted.

## Gate

Run 1 (commit 6088402, `NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh`): exit 1, 8 failed entries. `analyse:gosec`
G115 in `fuzz_test.go` (uint64 -> int64 in the fuzz decoder; fixed in 2cbadd1); `test:F` failed only because I
edited that file while the gate ran ("the tests changed the repository"); `scan:tree` and `selftest:clean` (its
scan) as below.

Run 2 (commit 2cbadd1): exit 1, 4 failed entries, all the same cause: `scan:tree` (and its copy in
`selftest:clean`) finds 2 address-like values in `WORK_STATUS.md:110` (cols 384, 400), an orchestrator file this
package does not touch (present on main at the branch point). Everything else ok: prepare, deps, build matrix
(amd64, arm64, armv7, mips, mipsle cross builds), all analysers (gofmt, vet, staticcheck, gosec, govulncheck,
gocyclo, cleancode, shellcheck), tests A, B on the PC amd64, C, D under QEMU user mode arm64, E, F under QEMU
user mode arm v7, G compile only, every fuzz target including `internal/ownaction/spans.FuzzSpans` (30 s, ok),
register check. Never ran (gate's own list): clock shifting, ICMP in the namespace, mips/mipsle tests (compiled
only), history scan. No QEMU system guest was used, so no `qemu.lock`.

Request R3 (orchestrator): fix or allow-list the two values in `WORK_STATUS.md:110`; the gate is red on them for
every package branched from this main.

## Review round 1

The code was correct in all three blocking findings. The tests were the cause: none pinned these edges. The fix is
new vectors in `internal/ownaction/spans/edges_test.go`. Each plant below was applied alone, `go test` on the
package was run, and the plant was then reverted. Every plant made at least one test fail.

| Finding | Cause | Fix (test) | Plant -> result |
|---|---|---|---|
| B1 upper start bound (3.4.1) | the `late` rows merged, so the second row proved nothing | `TestT_C07_30_StartBound`: each row alone, to+5000 kept, to+5001 and to+1h dropped | `r.Start > to+GraceBefore` filter removed -> FAIL |
| B2 end within GraceAfter before from | only from-120001 was tested | `TestT_C07_30_EndBound`: end at from-1, from-60000, from-120000 kept; from-120001 dropped | `end < from` -> FAIL |
| B3 legacy range edges (3.4.1, 3.4.3) | only one legacy event, in the middle of the range | `TestT_C07_34_LegacyRange`: from-30000, from-1, to+1, to+180000 kept; from-30001, to+180001 and 10x outside dropped | `ts < from` -> FAIL; `ts > to` -> FAIL; filter removed (minor a) -> FAIL |
| minor b open row just after to | not tested | `TestT_C07_30_StartBound` open case | branch returns false -> FAIL |
| minors c, d, h, cut off-by-one | not tested | `TestT_C07_30_Defensive` (MaxOpen<0, to<from, addSat at the int64 limits, open row near MaxInt64, Subtract leaving a 1 ms remainder) | each one removed -> FAIL |

Open items (minors, not fixed in this round):
- e (End tie-break in the Merge sort), f (empty-part filter in Subtract), g (`valid()` in Contains): no vector yet.
  e and f do not change any result for valid input.
- FuzzSpans checks only that results are sound, not that they are complete, and its reaction check is weak. Add a
  completeness oracle in the later C-07b round, and seed it with int64 extremes.
- Subtract is O(m^2) when one span covers many windows (the same as Python). Callers (R-01/R-02 counted_sec)
  should pass short outage spans. A linear merge-walk is a possible later change.
- Readers (the C-07b reader, M-02, R-01) must keep the store's query limit. They should also count or log the rows
  Compute drops silently (closed with end<start, or negative MaxOpen).
- R1, R2 and R3 still stand. T-C07-20..29, 34 (database part), 35..44 and FuzzOwnActionVerb are for the later round.

Gate after review round 1 (commit ac8f958, `NMB_GATE_JOBS=1 GOMAXPROCS=2 nice -n 10 tools/gate.sh`, run
20261119T052228Z-gate-1247392): exit 1, 4 failed entries. These are `scan:tree`, `script:scan.sh tree dist`,
`selftest:clean` and `script:gate-selftest.sh`, the same orchestrator-file cause as run 2 (R3). Every other entry
in summary.tsv exited 0, including all analysers, tests A-G and FuzzSpans. No re-run, because a re-run cannot
change this cause. No QEMU system guest was used.
