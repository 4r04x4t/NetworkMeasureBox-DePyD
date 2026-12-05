# M-02a implementer's notes (first round: outages on the router)

Implementer's record of package M-02a (brief `docs/briefs/M-02a.md`; M-02's own brief is on `pkg/M-02` at b34dd25,
its review unfinished, and the owner ruled code before more brief rounds). Base: `int/2` at c29b533, branch
`pkg/M-02a`. The decisions are in the brief's section 4 (D1-D12); this file holds what the work showed, the figures,
the generator of the vectors and the runs.

## 1. What this round holds

| Part | Where | Brief |
| :--- | :--- | :--- |
| The per-request outcome (types) | `internal/probe/result` | M02A-R1 |
| The hook of M-01's engine (`engine.Deps.Result`, ten call sites, one method) | `internal/probe/engine` | M02A-R1 |
| Detector, loss-episode counters, row, state file, restart rule (pure) | `internal/probe/outage` | M02A-R2 .. R12, R14, R15, R23 |
| Own-window classification (pure; not linked into the router) | `internal/probe/outage/account` | M02A-R13 |
| Router wiring: feed, list, files, log lines, status, verb | `internal/routerd/outage.go`, `measure.go`, `measurefiles.go`, `routerd.go`, `status.go` | M02A-R14 .. R22 |
| `nmbd --outages` | `internal/routerd/resultscli.go`, `cmd/nmbd` | M02A-R20 |
| Vectors with the Python reference's answers | `spec/vectors/probe/outage-decide.json`, `outage-classify.json` | brief section 3 |
| Guest step | `tools/router/guest-steps.sh outage`, `qemu-probe.sh step_outage`, the fake and the self-test rows | KF-0025 |

## 2. What the work showed (beyond the brief's decisions)

- **N1 A target that is not measured is left out of the decision** (`target.blind`). Without it one target whose
  every request is "not measured" (a family without a socket) would keep every outage from being seen, because
  it never has a run of losses. It comes back with its next measured result. All targets blind: no decision.
  (Round 2, F1: as first built this opened a false outage; the rule now has two conditions, section 7.)
- **N2 The gateway "answers" only when it did** (D4, R7): Python says "the local gateway answers" whenever a gateway
  target is not counted as lost, also one that was never measured (`engine.py@ad3758c:343`). Here the cause needs an
  answer of the gateway sent within the threshold before the decision.
- **N3 The state file's bound is 32 entries**, not M-02's 64: 64 entries of this form (about 265 bytes each with
  times of this century) do not fit its 16 KiB. The daemon writes at most one.
- **N4 The row's loss counts** are those of the deciding targets' runs that made the outage, each from that target's
  own first loss (which may lie before the outage's start, the latest of them), to the end. Losses between a
  restart and the moment the outage is carried on are not counted.
- **N5 Late losses and episodes.** A timeout known after the answer that followed it (R9) is one micro episode of
  its own unless that answer ended a counted episode; an episode's class is not raised by it (at most one
  timeout of span). (Replaced by M-02a-fix1: episodes are counted in send order, sections 9 and 10; KF-0500,
  KF-0502.)
- **N6 The engine reports an answer as answered even when its minute was closed before** (a wall clock that jumped
  ahead; the minute books it as lost, `engine.answer`): the line did answer in time. A request in flight when its
  socket ended is "not measured" in the stream in both of `voidFamily`'s branches.
- **N7 `//go:noinline` on `engine.outcome`**: inlined into its ten call sites it cost about 3.5 KB of MIPS code.
- **N8 The recorder's goroutine does the stick's writes**, between the minutes: no new goroutine and no timer of the
  engine's own (the test bed counts the clock's timers). A job is handed over at an open, an end, at most once a
  minute while an outage is open, and at the stop. The state file is written as the state stands when the
  recorder comes to the job, and jobs that carry no row fold into the one that waits, so a recorder that is behind
  (a slow stick) never writes an older state over a newer one and the queue (40 jobs) holds rows only. The row is
  appended before the state is replaced: a daemon that dies between the two finds the outage in the state file
  again and ends it once more (a second row, `probe_stopped`), which is better than a row never written.
- **N9 `outage_store`** is `usb` or `memory` (the words of the speed rows; the probe's minute files say `ram`
  because theirs is a RAM file).
- **N10 The test bed's wait** (`probeBed.settle`) counts the fake clock's timers; a status call leaves its
  connection's timers there until the server closes it, and a clock moved meanwhile made the engine's next round
  late (seen as a hang of a test, never in the product). `outageBed.steps` waits for exactly two timers before it
  moves the clock and for the engine's rounds after.

- **N11 The status client printed at most 64 members of the details** (a bound against a daemon that was taken
  over; "the daemon sends 18" when it was set). The router's daemon sent 58 in DIAG-1's guest 18 and up to 78 with
  a speed result; with the outage engine's five to seven the last members (the speed runner's) would have been
  left out and counted in `details_dropped`. The bound is 96 now (`statusprint.go`).
- **N12 Roles in the wiring**: `OutageConfig.Roles` exists (nil: all public); the router's profile sets none.

- **N13 A stop that is cut short.** When the engine does not end within its share of the stop (`stop_cut: probe`,
  seen in the guests since DIAG-1 once the guest has a route and requests are in flight), the recorder is not
  closed and the stop's last state write does not happen: the state file is then at most a minute old (D6), and a
  restart ends or carries on the outage from that last proven loss.

## 3. Requirement, fault and test

The table of the brief's section 3. Mutation check (each change made once, the named tests failed, the change
undone): unsendable not lost: `TestUnsendableOpens`, `TestThreeProbes`, `TestStartAndEndToTheMs`, `TestOutOfOrder`;
a gateway's answer ends an outage, a gateway decides beside public targets: `TestGatewayNeverEndsOrHides`,
`TestDecideVectors`; no gap rule: `TestGap`; start at the earliest first loss: `TestStartAndEndToTheMs`,
`TestEpisodes`, `TestDecideVectors`; "not measured" keeps the run: `TestNotMeasured`; no three-probe rule:
`TestThreeProbes`, `TestAnswerInsideRun`; threshold one tick short: `TestThreshold`, `TestUnsendableOpens`,
`TestGap`, `TestDecideVectors`; resume whatever the age: `TestRestartAfterALongStop`;
an answer during a pending resume ends at its own time: `TestRestartAnswerEndsAtLastLoss`; duration from the wall
clock: `TestClockStep`; a late loss joins a run: `TestOutOfOrder`; the state file's cause unchecked:
`TestStateFile`.

## 4. The vectors and the Python reference

`spec/vectors/probe/outage-decide.json` (14 streams) and `outage-classify.json` (8 outages). Each vector holds
this package's answer (`expect.output.events`, or `own`, `line_ms`, `own_ms`) and what the Python reference's own
code answered on the same input (`expect.output.python`), with the verdict in `provenance.python`. The Go tests
(`outage.TestDecideVectors`, `account.TestClassifyVectors`) check both: this package against its answer, and the
verdict against the captured Python answer ("same": as many outages, each with the same cause, none noticed
before its start here; own or the line's and the seconds equal. "python_wrong": they differ).

Python's answers were captured on 2026-11-25 with Python 3.12.3 of the PC (`python3 -I`, nothing of `nmb` imported;
not the harness's Debian 13 root: F-05 has no group `outage` yet, M-02 B9) by the script below, from
`git show ad3758c:nmb/probe/engine.py` and `ad3758c:nmb/report/metrics.py`: `TargetState` and
`ProbeEngine._outage_state` are cut out of the source with `ast` and driven as the engine's loop drives them
(`_send_probes`, `_process_replies` for one interval, `_check_timeouts`, then `_evaluate_outage`'s two transitions;
after every tick, where Python evaluates only at its flush every `batch_flush_sec`); `merge_spans`,
`subtract_spans` and `MIN_ISP_OUTAGE_SEC` likewise, with the eight lines of `metrics.py@ad3758c:340-358` written out.

Verdicts: 12 of the 14 streams "same" in what is decided; Python's times are its detection times (M02-F1: 2,000
to 3,500 ms after the start in these streams, where this package gives the first loss). Two "python_wrong":
`four-losses-below-threshold` (Python counts ticks: four losses 1.5 s apart are an "outage of 2 s") and
`not-measured-opens-nothing` (Python counts every failed send as lost, whatever the errno: KF-0152's fault). All 8
classifications "same".

The script (`m02a_pyref.py`):

```python
# The Python reference's outage logic on scripted streams (package M-02a, notes section 4).
# Run: python3 -I m02a_pyref.py engine.py metrics.py cases.json   (the two files are
# `git show ad3758c:nmb/probe/engine.py` and `...:nmb/report/metrics.py`).
# Nothing of nmb is imported: TargetState and ProbeEngine._outage_state are taken from the source
# with ast, as are merge_spans, subtract_spans and MIN_ISP_OUTAGE_SEC of metrics.py.
import ast, json, sys
from dataclasses import dataclass
from typing import Optional, List

def pick(path, classes=(), funcs=(), methods=(), consts=()):
    src = open(path).read()
    tree = ast.parse(src)
    code = ""
    for node in tree.body:
        if isinstance(node, ast.ClassDef) and node.name in classes:
            code += ast.get_source_segment(src, node) + "\n"
            for d in node.decorator_list:
                code = "@" + ast.get_source_segment(src, d) + "\n" + code
        if isinstance(node, ast.FunctionDef) and node.name in funcs:
            code += ast.get_source_segment(src, node) + "\n"
        if isinstance(node, ast.Assign) and any(getattr(t, "id", "") in consts for t in node.targets):
            code += ast.get_source_segment(src, node) + "\n"
        if isinstance(node, ast.ClassDef):
            for sub in node.body:
                if isinstance(sub, ast.FunctionDef) and sub.name in methods:
                    seg = ast.get_source_segment(src, sub)
                    code += "\n".join(l[4:] if l.startswith("    ") else l for l in seg.split("\n")) + "\n"
    return code

ns = {"dataclass": dataclass, "Optional": Optional, "List": List}
exec(pick(sys.argv[1], classes=("TargetState",), methods=("_outage_state",)), ns)
exec(pick(sys.argv[2], funcs=("merge_spans", "subtract_spans"), consts=("MIN_ISP_OUTAGE_SEC",)), ns)

TIMEOUT_MS = 1500   # engine.py@ad3758c:106
ROLE = {"public": "Public DNS", "gateway": "Local Gateway"}

class Probe:   # the fields _outage_state reads
    pass

def decide(c):
    """engine.py's loop on the stream: _send_probes, _process_replies for one interval,
    _check_timeouts, then _evaluate_outage's two transitions, here after every tick (Python
    evaluates only at the flush, every batch_flush_sec)."""
    i, thr = c["interval_ms"], c["threshold_ms"]
    p = Probe()
    p.targets = {n + 1: ns["TargetState"](id=n + 1, addr="192.0.2.%d" % (n + 1), label=r, role=ROLE[r]) for n, r in enumerate(c["roles"])}
    p.outage_loss_ticks = max(3, int((thr / 1000.0) / max(0.05, i / 1000.0)))   # engine.py@ad3758c:108
    pending, active, out = [], None, []
    for k in range(len(c["ticks"][0])):
        t = k * i
        for n, row in enumerate(c["ticks"]):
            ch, tgt = row[k], p.targets[n + 1]
            if ch in "UN":            # sendto raised OSError: engine.py@ad3758c:225-230
                tgt.consecutive_loss += 1
            elif ch in "AT":
                pending.append((t + TIMEOUT_MS, n + 1, ch))
            elif ch != ".":
                raise SystemExit("letter " + ch)
        end = t + i
        still = []
        for dl, tid, ch in pending:
            if ch == "A" and dl - TIMEOUT_MS == t:      # the reply comes within this interval
                p.targets[tid].consecutive_loss = 0     # engine.py@ad3758c:282
            elif ch == "T" and dl <= end:               # _check_timeouts
                p.targets[tid].consecutive_loss += 1
            elif ch == "T":
                still.append((dl, tid, ch))
        pending = still
        down, cause = ns["_outage_state"](p)
        if down and active is None:
            active = {"open_ms": end, "cause": cause}
        elif not down and active is not None:
            active["close_ms"] = end
            out.append(active)
            active = None
    if active is not None:
        out.append(active)
    return out

def classify(c):
    """metrics.py@ad3758c:340-358 for one outage and report window [start of time, far future)."""
    raw = ns["merge_spans"]([tuple(w) for w in c["windows"]])
    o_start, o_end = c["start"], c["end"]
    isp_parts = ns["subtract_spans"]((o_start, o_end), raw)
    isp_ms = sum(b - a for a, b in isp_parts)
    own_ms = (o_end - o_start) - isp_ms
    duration_sec, own_sec, kind = max(0, int(isp_ms / 1000)), max(0, int(own_ms / 1000)), "line"
    began = any(a <= o_start <= b for a, b in raw)
    if own_ms > 0 and began and duration_sec < ns["MIN_ISP_OUTAGE_SEC"]:
        kind, duration_sec, own_sec = "own", 0, max(0, int((o_end - o_start) / 1000))
    return {"kind": kind, "duration_sec": duration_sec, "own_sec": own_sec}

cases = json.load(open(sys.argv[3]))
print(json.dumps({"decide": {c["name"]: decide(c) for c in cases["decide"]},
                  "classify": {c["name"]: classify(c) for c in cases["classify"]}}, indent=1, sort_keys=True))
```

The cases (`cases.json`; the vector files' inputs):

```json
{"decide": [
 {"name": "all-lost-timeout", "roles": ["public", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["TTTTTTTTAA", "TTTTTTTTAA"]},
 {"name": "unsendable-opens", "roles": ["public", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUUUUAA", "UUUUUUUUAA"]},
 {"name": "gateway-answers", "roles": ["gateway", "public", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["AAAAAAAAAA", "TTTTTTTTAA", "TTTTTTTTAA"]},
 {"name": "gateway-answer-ends-nothing", "roles": ["gateway", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUUAAAAAA", "UUUUUUUUUUAA"]},
 {"name": "one-public-answers", "roles": ["public", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["TTTTTTTTTT", "AAAAAAAAAA"]},
 {"name": "only-gateways", "roles": ["gateway"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUUUUAA"]},
 {"name": "gateway-lost-alone", "roles": ["gateway", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUUUUUU", "AAAAAAAAAA"]},
 {"name": "four-losses-below-threshold", "roles": ["public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUAAAA"]},
 {"name": "five-losses-reach-threshold", "roles": ["public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUAAA"]},
 {"name": "not-measured-opens-nothing", "roles": ["public", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["NNNNNNNNAA", "NNNNNNNNAA"]},
 {"name": "staggered-start", "roles": ["public", "public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUUUUUUAA", "AAAUUUUUUUUA"]},
 {"name": "flapping", "roles": ["public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUAUUUAUUUAUUUA"]},
 {"name": "three-probes-needed", "roles": ["public"], "interval_ms": 10000, "threshold_ms": 15000, "ticks": ["UUUA"]},
 {"name": "two-outages", "roles": ["public"], "interval_ms": 500, "threshold_ms": 2000, "ticks": ["UUUUUUAUUUUUUUAA"]}
],
"classify": [
 {"name": "no-window", "start": 0, "end": 300000, "windows": []},
 {"name": "inside-window", "start": 1010000, "end": 1100000, "windows": [[995000, 1180000]]},
 {"name": "ten-minutes-over-window", "start": 1000000, "end": 1600000, "windows": [[995000, 1180000]]},
 {"name": "began-before-window", "start": 955000, "end": 1100000, "windows": [[995000, 1180000]]},
 {"name": "began-in-window-29s-left", "start": 1100000, "end": 1209999, "windows": [[995000, 1180000]]},
 {"name": "began-in-window-30s-left", "start": 1100000, "end": 1210000, "windows": [[995000, 1180000]]},
 {"name": "two-windows", "start": 1000000, "end": 1400000, "windows": [[995000, 1180000], [1300000, 1500000]]},
 {"name": "began-at-window-end", "start": 1180000, "end": 1200000, "windows": [[995000, 1180000]]}
]}
```

This package's answers for the vector files were printed by a throw-away test over the same cases file (the
test bed's `play`, as `playVector` of `vectors_test.go` does it), read against the streams by hand, and joined with
Python's by a few lines of Python; `tools/specfmt` laid the files out.

## 5. Open

The brief's section 6 (O1-O7), and:

- O8 **Size.** The router build is over its xz budget with this package (section 6). The budget was not raised.
- O9 The stick's writes of this package (`open_outages.json`, `outages-YYYYMM.txt`) did not run under the seccomp
  filter anywhere: the malta guest has no data stick, and `router:seccomp-trace`'s workloads open no outage. They use
  `statefile.WriteAtomic`, `Read` and `OpenAppend` on the folder `speedstore.Mount.Open` gives, the calls the speed
  rows and the minute files make there already (traced: daemonprobe `--status --speed`), so no new system call is
  expected; `router:seccomp-drift` found none in the linked binary.
- O10 Not run on the real router.
- O11 The fault register's entries KF-0025 and KF-0026 still say "Spec vector: none yet (F-07)"; the vectors are
  `probe.outage_decide.unsendable-opens`, `.gateway-answers`, `.gateway-answer-ends-nothing` (F-07 owns the line).
- O12 F-05's group `outage` through the harness (M-02 B9) replaces section 4's capture later.

## 6. Runs

Development PC (WSL2 kernel 6.18, go1.27.4), GOMAXPROCS=2, `-p 1`, nice; another package's gate ran beside every
run. Logs: `~/nmb-work/M-02a/` (guest) and the session's scratch folder.

| What | Commit | Result |
| :--- | :--- | :--- |
| `go test -p 1 ./...` (amd64) | fa00d89, and `-count=1` at 37aa8a3 | exit 0, 71 packages ok, both times. (A run at 7b7756a failed in `TestOutageHeapFlat` only: the implementer edited that test's length for the figures below while the run compiled it.) |
| `go test -race` `./internal/probe/...` and `./internal/routerd -run Outage` | fa00d89 | exit 0 |
| `go vet ./...` for amd64, arm64, arm (v7), mips, mipsle; `-tags router` for amd64 and mips | fa00d89, again at 37aa8a3 | exit 0, seven times each |
| `tools/analyse.sh` (all 12 steps) | 37aa8a3 | exit 0. Before it, at fa00d89: staticcheck (a comment's form, a value never used in a test), gosec (G304 in a test), gocyclo (one test at 16) failed and were fixed in ee95c71; govulncheck failed for "no binaries in dist/" until `tools/build-matrix.sh` had run (exit 0) |
| `tools/scan.sh tree` | 37aa8a3 | exit 0 |
| `tools/router/build.sh --no-test` | 88d8f70 | **11 of 12 steps ok, `router:size` FAILED** (xz over the budget, below; the budget was not raised). Before it: at ee95c71 `router:seccomp-drift` failed too ("? in internal/runtime/syscall/linux.Syscall6 ... its address is stored in the data": the scan's function-value finding of M-01's round 2 again; reviewed line re-added in 88d8f70, with what it depends on); a first run at 88d8f70 lost `router:seccomp-trace` once (the first traced daemonprobe run left no trace file and no message; the same command by hand: exit 0, a clean run) and passed it in the next run, nothing changed between. |
| `tools/router/qemu-selftest.sh` | the scripts of 7b7756a (unchanged since) | exit 0, 313 cases passed (the new `system:outage`: its ok row, seven planted faults seen, two cases it must pass) |
| mips: `go test -tags router -exec qemu-mips-static ./internal/probe/... ./cmd/nmbd ./internal/routerd` | 88d8f70 | exit 0 (`internal/routerd` 191 s, `internal/probe/engine` 18 s, `internal/probe/outage` 1 s) |
| Fuzz, 30 s each, `-parallel 2` | 88d8f70 | `FuzzState` 100,087 runs, `FuzzDetector` 152,856 runs: exit 0, no finding (earlier: 79,583 in 20 s and 202,118 in 40 s) |
| malta guest 1 (`qemu-system.sh --daemon-steps --ram 64 --timeout 900`, `NMB_QEMU_IPERF_PORT`, under `~/nmb-work/qemu.lock`, nice, started at load 2.9; the ipk and nmbd of the build of 88d8f70) | 88d8f70 | exit 0, **all 33 steps ok**, among them the new `system:outage`: no default route, `line: down`, `outage_current: 2026-11-25T20:52:43Z all_targets_lost lost_timeout 0 lost_unsendable 1760`, `outage_store: memory`, `nmbd --outages` exit 0 with the open row (`start_ts` 1795639963178, `lost_unsendable` 1832, `clock: unsynced`), and the log line `outage_start` (`crit`) written at 20:52:58.630, 15.45 s after the first refused ping. Under the real filter: no call refused. `system:speedtest` ok (`down_bps` 2,097,970, stored); `system:stop` clean in 2 s; `system:status` ok twice; no status call needed a retry; no `details_dropped` in any status answer (73 different keys in the first one) |

### 6.1 Size (router build, linux/mips softfloat, `-tags router -trimpath -ldflags='-s -w'`)

| | int/2 c29b533 | pkg/M-02a 88d8f70 | change | budget |
| :--- | ---: | ---: | ---: | ---: |
| stripped | 5,046,463 B | 5,111,999 B | +65,536 B | 5,570,560 B |
| `xz -9e` | 1,239,820 B | 1,261,492 B | +21,672 B | 1,245,184 B: **16,308 B over** |

The stripped size moves in steps of 64 KiB. Symbol sizes of the unstripped builds (the first measurement, 61 KB
more than int/2): the detector and its state file about 19 KB (`judge`, `lost`, `Resume`, `closeAt`, `Feed`,
`answered`, `endRun`, `cause`, `Entry.valid`, ...), the daemon's wiring about 22 KB (`outageMembers` 4.2 KB, `take`
2.8 KB, `newOutage`, `outageRecord`, `printOutages`, `feed`, `load`, `write`, `page`, `stamp`, ...), the engine's ten
report sites 4.7 KB, a generic stable sort 5.3 KB, function tables (`go:func.*`) 6 KB, type equality functions
2.3 KB. Taken back since: the generic sort (an insertion sort over at most 32 entries), the ten inlined report
sites (N7), the rows marshalled by value: 2 KB of xz. What is left is the code of the scope itself; MIPS code is
four bytes an instruction and the binary compresses to about a third. The own-window classification costs
nothing there (not linked).

### 6.2 Memory

- Per result: no allocation (`outage.TestFeedAllocatesNothing`: 0 allocations per round of four targets;
  `engine.TestSteadyStateMemory` and `routerd.TestProbeHeapFlat` pass with the engine's hook set).
- Bounded state: the detector about 0.2 KB per target; the list 64 rows; 8 pending log lines; 40 waiting writes
  (each a line of at most about 250 bytes); one state file image while it is written.
- `routerd.TestOutageHeapFlat` (the method of `callheap_test.go` and `TestProbeHeapFlat`: GOMAXPROCS 1, GOGC 50, the
  heap after two forced collections; four targets, no route, so an outage is open and its state goes to the stick
  every minute): whole test process 346,360 to 357,792 B at minute 5; at minute 25 between 0.4 and 14.3 KB more
  (six runs), at minute 125 between 20.5 and 23.8 KB more, at minute 245 between 17.3 and 17.5 KB more: flat (it
  does not grow with the time). The test's bound is 64 KiB over 20 minutes, with no allowance.
- In the malta guest: `system:rss` after 300 s: VmRSS 6,924 kB, of it the binary's pages on the tmpfs root (RssShmem 4,856 kB; the
  binary is 4,993 kB), RssAnon 2,064 kB: own memory 2,064 kB (bound 3,328 kB; DIAG-1's guest 18 without this package:
  2,140 kB), `go_sys_kb` 6,159.
- The guest also showed `outage_gaps: 4` and `target_macro 4` beside the one outage: once (a `fw4 restart` keeps the
  emulated CPU busy; M-01's notes O6 saw 7 skipped ticks there) the probe sent nothing for more than 1.5 s, each
  target's run ended and began again, and the outage, open by then, stayed open as it must.

## 7. Round 2 (the independent check of b3b44c5: 1 blocker, 4 majors)

The verifier's attack tests (`zz_outage_verify_test.go.txt`, `zz_outage_verify2_test.go.txt`,
`zz_routerd_verify_test.go.txt` in the session's scratch folder) were read and reproduced; the useful ones are
in the packages' own tests now (`internal/probe/outage/round2_test.go`, `internal/routerd/outage2_test.go`,
`internal/probe/engine/result_test.go`), renamed and cut to the lint rules.

| Finding | What changed | Test |
| :--- | :--- | :--- |
| F1 blocker: one `not_measured` on a healthy target opened an outage | `outage.proven` (judge.go): a target whose latest result is `not_measured` is left out only when it has no request in flight (asked of the engine at that moment) and no answer at or after the would-be start; else no outage opens. An N still never opens or closes by what it says | `TestNotMeasuredOnAHealthyTargetOpensNothing`, `TestUnmeasuredTargetWithARequestInFlight`, `TestLossAfterNotMeasuredTakesPart`, `TestNoRowHoldsAnAnswer` (the verifier's property: 120 random streams with N, no row shorter than the threshold, none holding a request answered more than the timeout before its end) |
| F2 major: an outage shorter than the threshold | a run is proven only up to `run.safe`, its latest loss sent before every request of the target still in flight; every target must be proven from the common start for the threshold. The engine answers `OldestInFlight(target)` (a scan of its 32 slots, on its own goroutine, through `outage.Config.InFlight`); the result stream is unchanged. Cost: with timeouts the outage is noticed one echo timeout later (the start is the same) | `TestRequestInFlightProvesNothing`, `TestNoRowHoldsAnAnswer`, `engine.TestResultOfALateReply` (OldestInFlight) |
| F3 major: unobserved time inside an open outage | `Detector.gap` and `notMeasured`: a gap on a deciding target (judged only when no older request of it is in flight), or more than the gap bound without any deciding target measured, ends the open outage at its last proven loss, `end: probe_stopped`, `duration_src: mono`; losses after it are a new run. The last proven loss only moves to losses with no older request in flight | `TestUnobservedTimeEndsAnOpenOutage`, `TestGapNeedsNothingInFlight`, `FuzzDetector` (a stopped row is never shorter than the threshold and never ends after the present) |
| F4 major: `outages_today ... since` after the clock is set | `outageWatch.begin`: the counts begin at the daemon's start or at the latest midnight of the present wall clock that lies after it, kept on the monotonic clock; `since` is that moment on the wall clock as it now stands | `routerd.TestOutagesTodaySince` (set forward five days, set back, a real midnight; the planted "day never rolls" and the old rule both die) |
| F5: a forged entry gave a 13 h row | `Entry.capped`: an entry cannot be longer than 1.5 s per lost request plus 120 s; it keeps its last proven loss and starts later (14 lines) | `outage.TestRestartEntryBoundedByItsCounters`, `routerd.TestOutagePlantedStateMakesOneRow` |
| F6: a planted file made 32 rows | `Resume` takes the newest entry only; the others, and a newest one that proves less than the threshold, are no rows: one `outage_state_refused` line (`reason: extra_entries`, `entries`) | `outage.TestRestartSeveralEntries`, `routerd.TestOutagePlantedStateMakesOneRow`, `FuzzState` |
| F7: a row ended without the stick | counted: status member `outage_unwritten` (when not 0) | `routerd.TestOutageRowWithoutStickIsCounted` |
| F8: the end up to one timeout late | accepted, brief D13 and `docs/cli/nmbd.md` | (the property test's margin) |
| F9: planted faults alive | tests for each | older answer not ignored, any answer ends the run, the latest send time moving back: `TestOrderRulesPlants`; N state not cleared by a loss: `TestLossAfterNotMeasuredTakesPart`; gap bound 30x: `routerd.TestOutageGapBoundOfTheDaemon`; the verb's range check: `routerd.TestOutageVerbArguments`; the engine's four sites: `engine.TestResultOfALateReply`, `TestResultOfAnOverwrittenSlot`, `TestResultOfABuildError`, `TestResultOverCapacity` |

Also taken from the verifier's file: `routerd.TestOutageFilesFollowNoLink` (links at both file names on the stick
are not followed, a FIFO at the state file's name does not hold the start; they passed as built).

`//go:noinline` on `engine.outcome` stays, with a comment that says it is for size only (536 B of xz by the
verifier's measurement) and that nothing depends on it.

Mutation check of round 2 (each change made once, the tests named failed, the change undone): 24 changes: the
two halves of F1's rule, F2's proven end, both of F3's ends, the three order rules, the N state on a loss, a gap
judged with a request in flight, the newest-entry choice, the cap, the short entry, the day that never rolls and
the old day rule, the gap bound, the verb's check, the unwritten count, the four report sites and
`OldestInFlight` ignoring its target. All died.

Limits kept, on purpose (they underclaim): a measured target whose run began before an unmeasured target's last
answer opens no outage while that run lasts (D13); a stall shorter than the echo timeout while requests are in
flight is not seen as a gap; a not-measured stretch of five rounds ends an open outage, which a line that is
still down opens again 15 s of proof later (two rows, 15 s apart, where one would be true); an honest entry
carried over two restarts with few losses between is shortened by F5's bound.

The test bed of the routerd tests (N10): in a line that answers, the engine also wakes for replies, and a
clock moved between its reading of the time and its arming of the timer leaves that timer late, which the
timer count cannot show. `outageBed.ticked` moves the clock on by a millisecond while the engine's timer is
armed and the due round is not sent. Seen as a hang of one test in about thirty runs before; none in ten
repeats of the whole set after.

### 7.1 Runs of round 2

Same PC and limits as section 6; a gate and another agent ran beside.

| What | Commit | Result |
| :--- | :--- | :--- |
| `go test -p 1 -count=1 ./...` (amd64) | 325f651 | exit 0, 71 packages ok |
| `go test -race` `./internal/probe/...`, `./internal/routerd -run Outage` (twice) | 325f651 | exit 0 |
| `./internal/routerd -run Outage`, ten times in a row | 325f651 | exit 0 (before the bed's fix one hang in three runs, `TestOutageFilesFollowNoLink`; two assertions that raced the recorder and the log were found by the repeats and fixed) |
| `go vet ./...` amd64, arm64, arm, mips, mipsle; `-tags router` amd64, mips | 325f651 | exit 0, seven times |
| `tools/router/build.sh --no-test` | b69f15f | exit 1: 11 of 12 steps ok, `router:size` FAILED (xz); `router:seccomp-trace` and `router:seccomp-drift` ok |
| `tools/build-matrix.sh`, `tools/analyse.sh` (all 12 steps), `tools/scan.sh tree` | b69f15f | exit 0 each |
| mips: `go test -tags router -exec qemu-mips-static ./internal/probe/... ./cmd/nmbd ./internal/routerd` | b69f15f | exit 0 (`routerd` 152 s, `outage` 7 s, `engine` 12 s) |
| Fuzz, 30 s each | round-2 code before 9bc6819 | `FuzzDetector` 36,377 runs, `FuzzState` 72,039 runs, no finding |
| `tools/router/qemu-selftest.sh` | not run again | `tools/` is unchanged since its run in round 1 (313 cases) |
| malta guest 2 (as guest 1; started at load 1.73; ipk and nmbd of the build of b69f15f) | b69f15f | exit 0, **all 33 steps ok**; `system:outage`: `line: down`, `outage_current: 2026-11-25T23:02:50Z all_targets_lost lost_timeout 0 lost_unsendable 1680`, the open row in `nmbd --outages`, `outage_start` logged 15.1 s after the first refused ping; no `outage_gaps`, no `probe_stopped` row, no `details_dropped`; own memory 2,240 kB (bound 3,328 kB) |

Size at b69f15f: stripped 5,111,999 B (unchanged), `xz -9e` 1,264,096 B: 2,604 B more than round 1, 24,276 B more
than int/2 c29b533 (1,239,820 B). `tools/router/build.sh` and its budgets were not touched.


## 8. Round 3 (the recheck of 9da5c08: one major, a test gap)

The verifier's files (`r2/zz_verify*_test.go`, `outagebed-script.patch` in the session's scratch folder) were read;
`TestX_DayBackwardStep` and `TestX_DayMsRounding` reproduced R2-1 at 9da5c08 (the count at 0 after a step back of
1 s, the counts started again 9 times in 20,000 results after one midnight).

| Item | What changed | Test |
| :--- | :--- | :--- |
| R2-1 major | `outageWatch.dayEnd`: the next midnight as one monotonic instant, worked out once when the period begins; `feed` rolls only when a result's send time is at or after it, then works the next one out from that result's wall time (`untilMidnight`). No comparison of a millisecond wall time with a nanosecond monotonic time is left | `routerd.TestOutagesTodayAndTheWallClock` (forward five days, back two hours, back 1 s and 3 ms), `TestOutagesTodayRollsAtMidnightOnly` (a real midnight, steps back after it, 20,000 results with jitter, a result known late, two midnights in one stall). Planted: never rolls, the round-2 rule put back, the day end not worked out again: all die |
| R2-2 tests | the bed has the verifier's script as `lineSlowAnswer`; `lineLost` is a reply after the timeout (the probe bed's wait hung on a request with no reply at all) | `routerd.TestDaemonRequestInFlightProvesNothing` (real engine: no row; with the wiring a no-op a row of 14,500 ms: dies), `engine.TestOldestInFlightOfSeveral` (the newest instead of the oldest dies), `engine.TestVoidedRequestIsResolvedBeforeItsResult` (the old order dies) |
| R2-4 tests | none in the product | `outage.TestLastProvenLossOfAnOpenOutage` (`proven := true` dies; `stopped()` ending at the latest sample dies), `outage.TestRestartRefusesAShortEntry` |
| R2-4 guard | `if stopped { return ev, true }` in `Feed` is not dead: it is what returns the stop's event (without it the code does not build; "and nothing else changed" cannot be false, so there is no second condition to remove) | `TestUnobservedTimeEndsAnOpenOutage` |
| R2-5 | `checkEnded` asserts `target_macro 2` again. The value is deterministic in the record of the third tick after the end; the record the end itself publishes at once can be from between the two targets' answers of one round (the loop and the engine are two goroutines), so the test reads the later one | `routerd.TestDaemonRecordsOutage` |
| R2-3 | no code; brief D16 and one sentence in `docs/cli/nmbd.md` | |
| R2-6, R2-7 | `outage_gaps` counted a target's gaps only; an outage ended for a stretch without a measurement was not in it. It is now (`Counts.Gaps`), so every `probe_stopped` end inside a run of nmbd is counted there; no new member. Brief D17 | `outage.TestLastProvenLossOfAnOpenOutage` |

### 8.1 Runs of round 3

Same PC and limits; a gate and another agent ran beside. All tests on fake clocks.

| What | Commit | Result |
| :--- | :--- | :--- |
| `go test -p 1 -count=1 ./...` (amd64) | 87ab042 | exit 0, 71 packages ok |
| `go test -race` `./internal/probe/...`; `./internal/routerd` outage tests | 87ab042 | exit 0, exit 0 |
| routerd outage tests, ten times in a row | the tree of 87ab042 | exit 0 |
| `go vet ./...` amd64, arm64, arm, mips, mipsle; `-tags router` amd64, mips | 87ab042 | exit 0, seven times |
| `tools/build-matrix.sh`, `tools/analyse.sh` (12 steps), `tools/scan.sh tree` | 87ab042 | exit 0 each |
| mips: `go test -tags router -exec qemu-mips-static ./internal/probe/... ./cmd/nmbd ./internal/routerd` | 87ab042 | exit 0 (`routerd` 158 s) |
| `tools/router/build.sh --no-test` | 87ab042 | exit 1: `router:size` and `router:seccomp-drift` FAILED: the scan no longer finds the runtime's `Syscall6` as a function value, so the line reviewed in round 1 (88d8f70) had to go again, as in M-01's rounds 2 and 3: the finding comes and goes with the link layout |
| the same | c057a88 (that line removed) | exit 1: 11 of 12 steps ok, only `router:size` FAILED |
| guest | none | the daemon's wiring changed in the day counter only |

Size at c057a88: stripped 5,111,999 B (unchanged), `xz -9e` 1,265,176 B: 1,080 B more than round 2, 25,356 B more
than int/2 c29b533.


## 9. M-02a-fix1, round 1: losses known after the answer that followed them (KF-0500, KF-0501)

(The design of this round, the last counted episode kept as a span, did not hold; section 10 replaces it. The
cause and what is right stand.)

Found on the real router (device test 7 part 3, main e35978c; four targets every 500 ms, echo timeout 1.5 s, all
four lost for 60 to 78 s): (A) after each outage `outages_today` showed `target_micro 4` beside `target_macro 4`;
(B) the row's `lost_timeout` was 340 where the probe counted 348, and 612 against 624.

**Cause.** The stream is in the order the outcomes are known (D2). The request of the tick at which the line
comes back is answered at once; the two or three requests of the 1.5 s before it are in flight and time out one
after another in the ticks that follow.

- A: `Detector.lost` told such a late loss (sent before the target's latest answer) from an episode of its own by
  `t.epAns != t.ans`: "the answer that ended the last counted episode is the target's latest answer". That holds
  for the first late timeout only; by the next tick the request of that tick has been answered and `t.ans` is
  newer, so the second late timeout was counted as a micro episode (and made `epAns` equal again, so a third was
  not). The tester's reading was right in the effect and near in the cause: not "a new short loss run" (no run
  is made, the run's counters are untouched) but the late-loss rule itself, and not only after outages: every
  loss burst of two or more timeouts that an answer ends was counted twice (`TestLateBurstIsOneEpisode` on
  main: 2 for a burst of 2, 3, 4 or 6).
- B: `Detector.answered` made the row (`closeAt`) at the first answer and cleared the open outage; the late
  timeouts then took the late-loss path, which books nothing on a row.

**What is right.** M-02 3.4 and RFC 3357 section 4 define the episode as a run of consecutive losses in send
order, so a loss sent before the answer belongs to the run before it; N4 says the row counts the runs' losses to
the end. The Python reference decides neither: it has one counter per target that an answer sets to 0 and a
timeout raises (`engine.py@ad3758c:282, 296`), so there, too, a late timeout starts a new count of 1 after the
answer, which shows nowhere because Python counts no episodes; its outage row holds start, end and cause, no loss
counts; and it stamps a lost sample with the time the timeout was noticed, not the send time
(`engine.py@ad3758c:298-299`). The four new vectors are "same" in what Python decides (the outage and its cause).

**What changed.**

- `late.go`, `target.ep` (replaces `epAns`): the last counted episode is kept as a span of send times, from the
  answer before the run (or from the beginning) to the answer that ended it. A late loss inside the span belongs
  to it. One outside is a micro episode of its own, kept as the span from that loss to the target's latest
  answer, which later late losses join. (That upper end is the latest answer then known, not surely the first
  after the loss: two late losses with an answer between them and both before a second answer already known can
  still be taken for one episode. It needs a request answered while one sent more than an interval before it is
  still in flight and a third answered before that; with the router's 500 ms and 1.5 s it does not occur in the
  beds' streams, `late-timeouts-two-episodes` is the nearest case.)
- `Detector.closeOrHold`, `held`, `release`, `Flush`: an outage that an answer ends while a deciding target has
  a request in flight that was sent before that answer is ended as before (end, duration, counters, line state,
  `Open`), but its `Closed` event waits. Each loss that then becomes known, was sent before the end and is of a
  run that made the outage (the target has no answer between the outage's start and the loss) is added to the
  row. The event is returned by the `Feed` that leaves no such request in flight: at most one echo timeout after
  the end. No row is rewritten: the daemon's list, the stick's file and the log line are made from that one
  event (brief D18). `Entry` gives the held outage while it waits, so the state file is not emptied early.
  `outageWatch.flush` takes a row still held at the stop (the engine resolves its requests at the stop, so this
  is a net for an engine that was cut short).
- The row can no longer open the next outage early: `judge` opens nothing while a row waits. With an engine
  that answers `InFlight` truthfully this cannot be reached (the held target's request in flight also keeps its
  next run unproven), so no test kills it; it is a guard for the bound below.
- Bound: a result sent more than the gap bound plus 2 s (3.5 s on the router) after the end hands the row over
  whatever `InFlight` says (`TestHeldRowIsBounded`). An echo timeout above that bound would cut the wait short
  and miss losses again; the router's is 1.5 s.

**Seen while at it, not changed.**

- An episode's class is decided at the answer that ends it, from the losses known then (N5). A target lost for
  5.0 to about 6 s by timeouts is so counted `micro` (its known span is 1.0 to 1.5 s short). Raising the class when the
  late losses come would mean taking 1 off `target_micro`, and the day's counts are differences of unsigned
  counters (`outageMembers`); the clean way is to count the episode only when its last request in flight is
  known, as the row now does. The same holds for a line episode below the threshold.
- A loss burst shorter than the echo timeout that is ended by an answer makes no run (every timeout is known
  late), so it is a target episode but never a line episode: `line_micro` misses total losses of up to three
  timeouts (`AATTATTAAAAAA` on one target: `target_micro 2`, `line_micro 0`).
- `probe_minutes` counts target-minutes (`Stats.minuteDone` is called per target's summary; 8 after two minutes
  of four targets). The code's comment says "the minutes emitted", which is what it does; the command reference
  said "finished since the start". The reference and the comments now say target-minutes; no behaviour changed.

### 9.1 Proof and runs of M-02a-fix1

On main (9cfd6e1) the new tests fail: `TestLateTimeoutsAreNoNewEpisode` (`TargetMicro:4` beside `TargetMacro:4`),
`TestRowCountsTheLossesInFlightAtTheEnd` (472 for 480), `TestLateBurstIsOneEpisode`,
`routerd.TestOutageRowHoldsTheLossesInFlight` (M-01's engine: 78 for 82), and all four new vectors
(`probe.outage_decide.late-timeouts-*`: rows of 28 for 32, `target_micro` 2 for 0, 2 for 1, 3 for 2). Planted
faults in the new conditions (each loss rule of `heldLoss` and `lateLoss`, the span's lower end, the bound, the
state entry, the stop's flush) each fail a test; the guard in `judge` cannot be reached (above).

PC with 4 threads shared with another agent: `GOMAXPROCS=2`, `go test -p 1`, `nice`; fake clocks only.

| What | Result |
| :--- | :--- |
| `go test -p 1 -count=1 ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/ ./tools/speccheck/...` (amd64) | exit 0 |
| the same with `-race`, `./internal/probe/... ./internal/routerd/` | exit 0 |
| `go vet ./...` amd64 and mips, `go vet -tags router ./...` amd64 and mips | exit 0, four times |
| mips: `go test -p 1 -count=1 -tags router -exec qemu-mips-static ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/` | exit 0 (`routerd` 195 s) |
| `tools/analyse.sh` | 11 of 12 steps ok; `govulncheck` finds nothing in the source and then stops at "no binaries in dist/" (`tools/build-matrix.sh` was not run) |
| `tools/scan.sh tree`, `specfmt -check` | exit 0 |
| `speccheck` | 1 finding, `modules_missing` (`spec/modules.json`), the same as on main |
| `tools/router/build.sh --no-test` | exit 0, 12 steps ok, `router:seccomp-drift` among them |
| guest, real router | not run (no access in this package): the `outage_end` line now comes up to 1.5 s after the end |

Size (router build): stripped 5,111,999 B (budget 5,570,560), `xz -9e` 1,267,504 B (budget 1,376,256),
load-writable 204,920 B.

## 10. M-02a-fix1, round 2: what is counted is counted in send order (KF-0500, KF-0501, KF-0502)

The independent check of 6dbba19 failed round 1 (one major, minors). Its tests (`verify_test.go`,
`verify_enum_test.go`, `verify_order_test.go`, `verify_engine_test.go` in the session's scratch folder) were read
and run at 6dbba19 and here; they are in the packages' own tests now, in other words.

**MAJOR-1, the cause.** Round 1 kept one counted episode per target as a span of send times and let late losses
join it. A second episode inside the echo timeout (the closing target refused once and answered again) replaced
the span, and the outage's late timeouts were then an episode of their own and missed the row. More generally
the count still followed the order of the outcomes, with rules that happened to be right only for an echo timeout
of three intervals and an engine that handles a tick's expiry before its answer. At 6dbba19: 2,838 of 4,096
timeout-only streams miscounted at 250 ms, 1,147 of 4,096 at 500 ms with the answer first; rows of 77 for 80 and
39 for 40; with M-01's engine at 250 ms a row with 2 refused sends that were sent after its end.

**The design.** Two things were mixed in the detector: deciding and counting. They are apart now.

- *Deciding* (down, start, end; R5-R10, D13) stays exactly as it was, on the outcomes as they become known
  (`Detector.decide`: the body of the old `Feed`). An outage must end at the first answer that is *known*; that
  cannot wait.
- *Counting* (target and line episodes, the row's lost probes) is done by `order.go` on the same results in
  **send order**: a result waits in its group's window until no request sent before it is in flight
  (`Config.InFlight`, the engine's `OldestInFlight`, taken over all targets of the group), and is then applied,
  oldest send first. The deciding targets are one group (the line's episode and the row need one order across
  them); every other target is a group of its own, so a gateway's slow request delays nothing of the line.

Why it is right for any order: the applied sequence is the sequence of sends. The engine gives every due request
exactly one outcome, and a result is applied only after every earlier-sent request of its group has its outcome,
so the order of application is fixed by the send times alone; the round trips, the echo timeout, its ratio to
the interval and the order of the engine's loop change only *when* a result is applied, never what is applied
before what. Episodes are then RFC 3357's loss periods by construction (a run starts at a loss, ends at an answer,
an unmeasured request or a hole longer than the gap bound), and their class is the span between first and last
loss. The per-target sequencing the coordinator proposed is this, with the deciding targets merged; another
design (history of recent answers per target) would again have needed a rule per case.

The row, in the same order: at an outage's start the episodes that reach it are claimed with all their losses
so far (N4); from then on a deciding target's loss sent at or after the start and before the end is added when
it is applied, until that target's own first answer inside the outage (it has left the runs that made the
outage); a run that an unmeasured request or a hole splits stays the outage's. The end is set when the answer
that ends the outage is fed, *before* that answer is put into the window: at that moment nothing sent at or after
the end can have been applied (the answered request itself was in flight until now), so no count ever has to be
taken back. The row is handed over when no deciding request sent before the end is in flight (D19); by then
everything before the end is applied. The line's episode of an outage is the outage's (`shadow`): it is not
counted a second time.

Bounds. Memory: `Window` results per target (router: 1.5 s / 500 ms + 3 = 6; 24 slots of 3 words for its four
targets), allocated once; no allocation per result. When a window is full the oldest waiting result is applied
at once. A result sent before one already applied can then come (or from an engine that does not say what is in
flight, as the fuzz test's): a loss joins its target's open episode or is a micro episode of its own, an answer
changes nothing. Time: a count is up to one echo timeout late; no decision is.

**Per finding.**

| Finding | What changed | Test |
| :--- | :--- | :--- |
| MAJOR-1 displaced episode, order dependence | `order.go` (above); `late.go` keeps only the hold; `lateLoss`, `heldLoss`, `episode` are gone | `TestEpisodesInSendOrder`, `TestEpisodeAfterTheEndTakesNothing` (250 and 500 ms, three orders), `TestRandomOutagesInEveryOrder`, `routerd.TestOutageRowWithAnEpisodeAfterTheEnd` (M-01's engine at 250 ms); vectors `episode-after-the-end`, `episode-after-the-end-answer-first` |
| open point 2, class against D5 (KF-0502) | the class is the span in send order; the line's episodes are counted in send order too, so a loss of the line shorter than the echo timeout is a line episode now (the queued `line_micro` item) | `TestEpisodeClassInSendOrder`, the oracle of `TestEpisodesInSendOrder`; vectors `class-five-seconds-macro`, `class-below-five-seconds-micro` |
| MINOR-2 extra micro after an unmeasured request | by the design: an unmeasured request ends the run once, where it was sent | `TestNotMeasuredAfterTheEnd`, alphabet `ATUN` of the enumeration |
| MINOR-4 (a) `owed` without `deciding` | no code | `TestRowIsMadeAtOnceWhenNothingIsOwed` (a gateway's timeouts in flight) |
| MINOR-4 (b) always holding | `hold` always keeps the row and `release`, in the same `Feed`, hands it over when nothing is owed | the same test (the event is made at the answer's instant) |
| MINOR-4 `TestOutageRowHeldAtTheStop` | dropped: the engine resolves its requests at the stop, so it passed on main | `routerd.TestOutageFlushHandsOverTheHeldRow` stays for the flush |
| MINOR-4 the guard in `judge` | it can be reached after all: with a threshold below the echo timeout the result that completes a row can prove the line down again. Kept, tested | `TestNoOutageOpensOverAHeldRow` (without the guard the new outage's booking wipes the waiting row) |
| MINOR-5 the hold has no clock | no code; stated at `Detector.release` and in D19 why it needs none in the daemon | |
| MINOR-3 back to back (queued) | no code; one sentence in the command reference and in KF-0501 | `TestNoOutageOpensOverAHeldRow` pins the present rule (the second row counts target 1's whole run) |

Other changes: `Config.Window` (0: 8; refused above 1,024), set by the daemon from the interval;
`internal/routerd/outagestatus.go` holds the status members that were in `outage.go` (the 500-line limit; the
verb code may not move: only the status path's files may import `ipc`); the probe bed's allowance for requests
without a reply follows the interval (it assumed 500 ms). Changed expectations of older tests: an episode is
counted when the requests before its end are known, so `TestGatewayAloneIsNothing` and `TestFlapping` wait one
echo timeout before they read the counters; in `TestLastProvenLossOfAnOpenOutage` the refused send that is known
while an older request is in flight is in the state entry only once that request is known (the row is the same).
A restart: the row counts the losses sent from the one that carries the outage on (before: the ones known from
then on).

**Not changed, open.** A row that ends `probe_stopped` counts what was applied when it was made; a refused send
known while an older request was in flight can be missing from it. Back-to-back outages (MINOR-3).

### 10.1 Proof and runs of round 2

`TestEpisodesInSendOrder`: every one-target stream over `AT` (12 ticks), `ATU` (8), `ATUN` (6) and `AT.` (8, holes)
between answers, 21,314 streams, at 500 ms and 250 ms (echo timeout 1.5 s: three and six intervals), each in three
orders of a tick (the bed's: expiry, then the tick; the engine's on time: refused sends, expiry, answers; a late
loop: refused sends, answers, expiry): 127,884 runs against an oracle that reads the script in send order (count
and class of the target's episodes, and the line's the same): 0 differ. Planted faults in the conditions of
`order.go` and `late.go`, in the guard of `judge` and in the places that set the shadow each fail a test. Two
conditions that no test could tell from their absence were removed instead: a lower end of the shadow (no line
episode from before an outage's start is left when it opens) and "the run began before the start" in `bookLoss`
(it never differed from its other branch).


At 6dbba19 the tests of the independent check fail as it said (250 ms: 2,838 of 4,096 and 1,732 of 6,561 streams;
answer first: 1,147 of 4,096 and 593 of 6,561; rows 77 for 80 and 39 for 40), and
`routerd.TestOutageRowWithAnEpisodeAfterTheEnd` fails there too (M-01's engine at 250 ms: a row with 2 refused
sends that were sent after its end, `line_micro 2 target_micro 1`).

Same PC and limits as 9.1 (`GOMAXPROCS=2`, `-p 1`, `nice`, another agent beside); fake clocks only. Run on the
code commit 50ea808; the commits after it change two daemon tests' tolerances and documents only (see the last rows).

| What | Result |
| :--- | :--- |
| `go test -p 1 -count=1 ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/ ./tools/speccheck/...` (amd64) | exit 0 |
| the same with `-race`, `./internal/probe/... ./internal/routerd/` | exit 0 |
| `go vet ./...` amd64 and mips, `go vet -tags router ./...` amd64 and mips | exit 0, four times |
| mips: `go test -p 1 -count=1 -tags router -exec qemu-mips-static ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/` | `probe/...` and `cmd/nmbd` ok; `routerd` failed once in `TestOutageRowHoldsTheLossesInFlight` (round 1's test): `duration_ms` 20,501 for 20,500, the bed's round sent 1 ms late under qemu (outagebed_test.go's own note). The test now takes the end as sent; `routerd` again: exit 0 (205 s) |
| `tools/analyse.sh` | exit 0, 12 steps ok. (Its `govulncheck` step scans the source and the binaries under `dist/`; `tools/build-matrix.sh` was not run, so `dist/` held only the router build that `tools/router/build.sh` had left there, and only that binary was scanned. In round 1 `dist/` was empty and the step failed for that.) |
| `tools/scan.sh tree`, `specfmt -check` | exit 0 |
| `speccheck` | 1 finding, `modules_missing`, as on main |
| `tools/router/build.sh --no-test` | exit 0, 12 steps ok, `router:seccomp-drift` among them |
| `go test -fuzz FuzzDetector -fuzztime 40s` | no failure in 181,836 runs. Before, in the first 30 s run, it found an `Opened` row with 2 losses counted: the fuzz stream says nothing of what is in flight and feeds late results, so its "at least 3 losses in the row at the open" no longer holds and is not judged any more (the row's losses so far are the ones applied in send order) |
| `routerd.TestOutageRowWithAnEpisodeAfterTheEnd` 40 times, 6 times with `-race` | exit 0 (as first written it read the status record too early and fixed times the bed does not keep at 250 ms under load) |
| `routerd.TestOutageRowHoldsTheLossesInFlight` with `-race` | failed once in three runs: the bed skipped the round of 20.5 s (a round behind under the race detector), the outage ended at 21.0 s. The test takes the end and the count as the bed gave them (20.5 s or one round later; the row's count equal to the probe's) |
| the daemon tests of this package after that: 30 times, 12 times with `-race`; then on the final head `-race` and mips of `./internal/routerd/` | exit 0 each |
| guest, real router | not run (no access in this package) |

Size (router build): stripped 5,111,999 B (as round 1; budget 5,570,560), `xz -9e` 1,271,388 B (3,884 B more than
round 1; budget 1,376,256), load-writable 204,924 B.

## 11. M-02a-fix1, round 3: the row and the line's episodes around an unmeasured request; the window

The recheck of 506c6f7 closed MAJOR-1, MINOR-2, MINOR-4 and the class fault and found the deciding identical to
main over 3,000 random streams. Two minors were left. Its tests (`repro2/vr2_*_test.go` in the session's scratch
folder) were read and run at 506c6f7 and here.

**R2-1, the cause.** The decision and the count disagreed on where a run begins. A request that was not
measured is fed at once, the timeouts sent just before it 1.5 s later: the decision's run is ended by the
unmeasured request and then begins again with those earlier losses, so its first loss, and with it the outage's
start, lies *before* the unmeasured request. In send order the same request cuts the episode. Round 2 claimed, at
the open, the send-order episodes still open: the losses between the start and the unmeasured request were
missing from the row (40 for 42 in the smallest case; 122 of 1,516 rows in the verifier's streams, up to 28
short), and the line episode that the unmeasured request ended was counted beside the outage (`line_micro 1`).
The same happens with a target that is unmeasured at the open (its runs cut several times since the start; the
verifier's seed 1532: 45 short).

**What changed.**

- `book.go` (the row). An outage starts at the first loss of some deciding target's present run in the decision,
  and nowhere else. So every deciding target keeps, for each deciding target's present run, how many losses it had
  applied before that run's first loss (`tally.from`, set by `Detector.setMark` when a run begins or is found to
  begin earlier; at that moment nothing sent after it is applied yet in the group). At the open the row takes, of a
  target in a run, the losses since its own run's first (N4, as main counted: the decision's run), and of a
  target that is not measured, the losses since the start. Later losses are added as they are applied, as before.
  Nothing depends on the send-order episodes any more, so an unmeasured request or a hole inside the outage
  cuts nothing off. The episode totals and the claim rules of round 2 are gone.
- `line.go` (the line's episodes; brief D20). A line episode that ended with no deciding answer sent after it
  waits (at most 8): dropped when an outage opens that starts no later than its last loss, counted when a
  deciding target answers a request sent after it or when an outage opens after it. A line episode that reaches
  an outage's start from before is the outage's too (the 9.5 s of loss before an unmeasured request in the
  middle of 30 s are one episode with the outage, not a second macro).
- R2-2 (a): a result too late for the order is counted once (`Detector.stale`; brief D21): the fault was a
  forced application followed by an insertion without a second look at the order, and a stale loss was a micro
  each time. (b), (c): `Counts.Unordered`, status `outage_unordered` (only when not 0, documented),
  `Detector.Window`.

**The row's rule, and the verifier's oracle.** `TestVR2RowMissesInsideTheSpan` (no row holds fewer losses than
were sent inside its own span): 0 of 1,516 rows now. `TestVR2Oracle`'s row check still differs in 202 of 1,544
rows: its `vrow` adds, before the start, the send-order episode that the start lies in (round 2's wording),
where the row adds the decision's run. They differ where an unmeasured request cut the decision's run later
than the send-order episode began (173 rows hold fewer than `vrow`, none fewer than what was sent inside the
span) or where the decision's run reaches over an unmeasured request that cuts the send-order episode (29 hold
more). The brief (D19), the command reference and KF-0501 now state the rule as built. Its line check differs in
1 of 4,000 streams: a single loss that is the last proven loss of an outage that ended `probe_stopped` (the row
ends at it, inclusive); it is the outage's, the oracle's span is exclusive.

**Surviving plants of the recheck.**

| Plant | Now |
| :--- | :--- |
| `stopped()` keeping the booking; `judge` not resetting it; `handOver` keeping it | one reset is left, in `beginBook` at an outage's start; `TestNoOutageOpensOverAHeldRow` (the second row's counts) kills its removal |
| `left` without the start check | the check is gone (no answer from before the start is applied that late) |
| the whole-episode claim in `bookLoss`; `beginBook` claiming episodes ended before the start | both gone with the episode totals; what a target brings is a difference of its tally (`TestNotMeasuredInsideAnOutage`, `TestUnmeasuredTargetBringsItsLossesFromTheStart`, `TestUnmeasuredTargetBringsNothingOfBefore`) |
| an answer keeping `blind` | `TestAnswerEndsUnmeasured` |
| `front` inclusive | `TestSameInstantWaitsForTheRequestInFlight` |
| daemon sets no window; window without the spare | `routerd.TestOutageWindowAndUnordered` (6, 9 and 18 for 500, 250 and 100 ms); `TestWindowHoldsWhatWaits` (every stream of `ATUL` over 6 rounds beside a second target, three orders, 500 and 250 ms: nothing out of order with timeout / interval + 3; without the 3 a stream is) |
| stale path | `TestStaleResults` |

Planted again in `book.go`, `line.go`, the stale path, `judge` and `owed`: each fails a test; three conditions
that none could tell from their absence were removed (the skip of a forced application for a stale result, and
two cases of `settleLine`).

**Found, not changed (the decision; older than this package, also on main).** A hole is not judged when the
first result after it is known while an older request of the target, sent after the hole, is in flight
(`Detector.gap`: "judged only when no older request is in flight", round 2 F3), and the timeout that comes later
is sent before the latest result, so it is no hole either. `AA` + 10 refused sends + 5 rounds with no request +
a timeout + refused sends: one outage from 1.0 s over the 3 s hole, `outage_gaps` 0; with a refused send first
after the hole the outage starts after it and the gap is counted. M02A-R10 says time the probe did not observe
is never outage evidence. The row and the episodes follow the decision here (the row counts from its start).

**Open.** A `probe_stopped` row counts what was applied when it was made (10 of 28 such rows differ from the
verifier's oracle by one or more). Back-to-back outages (MINOR-3). R2-3: an episode that ended in the last echo
timeout before midnight can be counted in the next day (one sentence in the command reference).

### 11.1 Proof and runs of round 3

At 506c6f7 `TestNotMeasuredInsideAnOutage` fails (rows of 40 for 42, `LineMicro:1`), as do
`TestRowHoldsWhatWasSentInsideIt` and the new vector `probe.outage_decide.not-measured-inside-the-run`. Here:
`TestRowHoldsWhatWasSentInsideIt` 1,500 random lines with unmeasured requests in the three orders, no row short;
the verifier's `TestVR2RowMissesInsideTheSpan` 0 of 1,516 rows short, its `TestVR2WindowMargin` as it found it
(500 ms: windows 6 and 4 right, 3 wrong in 5 of 600 streams; 250 ms: 9 right, 6 wrong in 19), its target episodes
0 wrong of 4,000 streams.

Same PC and limits as before (`GOMAXPROCS=2`, `-p 1`, `nice`, another agent beside); fake clocks only. Run on the
code commit e1f6988; the commit after it flattens three tests of `order3_test.go` for the nesting limit (which
`tools/analyse.sh` found: its `cleancode` step failed at e1f6988 on those three, nothing else) and holds the
documents.

| What | Result |
| :--- | :--- |
| `go test -p 1 -count=1 ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/ ./tools/speccheck/...` (amd64) | exit 0 |
| the same with `-race`, `./internal/probe/... ./internal/routerd/` | exit 0 |
| `go vet ./...` amd64 and mips, `go vet -tags router ./...` amd64 and mips | exit 0, four times |
| mips: `go test -p 1 -count=1 -tags router -exec qemu-mips-static ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/` | exit 0 |
| `tools/analyse.sh` | at e1f6988: 11 of 12 steps ok, `cleancode` failed (above). After the test change: `gofmt`, `gocyclo`, `cleancode`, `staticcheck`, `gosec`, `nosec`, `hermeticcheck` ok; the other steps were not run again (`govulncheck` as in 10.1: the source and the router binary in `dist/` only) |
| `tools/scan.sh tree`, `specfmt -check` | exit 0 |
| `tools/router/build.sh --no-test` | exit 0, 12 steps ok, `router:seccomp-drift` among them |
| `go test -fuzz FuzzDetector -fuzztime 40s` | no failure in 87,551 runs |
| after the test change: `go test`, `-race` and mips of `./internal/probe/outage/` | exit 0 each |
| guest, real router | not run (no access in this package) |

Size (router build): stripped 5,111,999 B (unchanged; budget 5,570,560), `xz -9e` 1,271,408 B (20 B more than
round 2; budget 1,376,256), load-writable 204,924 B.

## 12. M-02a-fix2: holes by send time, the unmeasured request as an end, line episodes that wait

On `int/2` 8622d4b (M-02a-fix1 merged). The recheck's tests (`repro3/vr3_*_test.go` in the session's scratch
folder, with `repro2/vr2_gen_test.go`) were read and run on 8622d4b and here.

**1. The hole (KF-0503; brief D22).** `Detector.gap` compared the result being fed with the latest result, and
only when no older request was in flight. Two things were wrong with that. A result that comes while the first
request after a hole is in flight was skipped (it has an older request in flight); and the timeout of that first
request, fed later, is sent *before* the latest result, so its distance is negative. The hole was never judged.
Now (`hole.go`): when a result is fed, the sends between the latest result so far and it are walked through the
engine's new `InFlightAfter(target, after)` (the earliest request in flight sent after a time; every request
sent in that span is in flight, or it would be the latest result). More than the gap bound between two
consecutive sends is a hole. It is found at the first result of *any* request sent after it. Then, as before at
a gap: the run ends, an open outage ends at its last proven loss (`probe_stopped`), `Gaps` is counted. New: the
first request after the hole is the target's floor, so the timeouts of before the hole that come later (an
interval below a third of the echo timeout) and the request in flight behind the hole are sorted rightly: a
loss before the floor joins no run, one at or after it begins the new run, also when it is known last.
`Config.InFlightAfter` nil: the old rule (`TestHoleWithoutTheEnginesList`). The walk reads at most 1,024
requests for one result.

The daemon passes the engine as one value for both questions (`outageWatch.flying`), so the wiring of
`OldestInFlight` and of `InFlightAfter` cannot come apart.

What a hole is not: a restart (the new detector has seen nothing; R15's state rule ends or carries on the
outage, and a carried-on outage ends at a later hole like any other: `TestHoleAfterARestart`), and a hole of
one target while the others are probed (the engine sends to all targets in a round or to none; with two beds'
targets stalled apart, an outage that the other target's answer ends first is not ended at the hole).

**3. The unmeasured request (KF-0504; brief D23).** The same floor: `notMeasured` raises it to its own send
time. The timeouts sent before it and known after it join no run; they are still the last proven loss of an
open outage, and the target stays "not measured" until a result sent after the unmeasured request (before, such
a late timeout made it "measured" again for a moment: `TestLastProvenLossOfAnOpenOutage` sees the stretch
without a measurement begin 0.5 s earlier). The change is one condition in `lost` and one line in
`notMeasured`. The outage's start no longer depends on the order of a tick, and R3-3 is gone with it: 9.5 s of
loss, an unmeasured request, 20 s of loss are a macro line episode and the outage (`LineMacro` 2, as main).
D20's "touches" rule stays for the case that is left (below).

**2. Waiting line episodes (KF-0505; brief D24).** After D23 a line episode can end before its outage opens in
one way only: one deciding target stops being measured (the line's episode ends) while another is still lost
(its run goes on; the outage opens without the unmeasured one and starts where that run began). So an episode
waits only while a deciding target is in a run of the decision that began no later than the episode's last
loss, and is counted when the last such run ends (`settleRuns`, at every end of a deciding run), at a deciding
answer sent after it, at an outage that starts after it, and at `Flush`. 6 s of loss followed by unmeasured
requests for good: one line macro, nothing waiting.

**4. R3-2.** `TestWaitingLineEpisodesAreBounded` (ten episodes wait at once: two are counted at the bound,
eight wait, all eleven are counted in the end) and `TestLineEpisodeWaitsForTheRunsThatReachIt` (an outage that
starts at the episode's one loss takes it).

**The differential proof.** `TestDecisionIsThatOfInt2`: 1,400 random lines of 1 to 3 targets (a gateway in a
quarter of those with more than one target), 140 ticks each, up, down or flaky for stretches, answers at once or
1.4 s late, in the three orders of a tick. After every tick: each event with its whole row, the line state,
whether an outage is open; one digest per line. `testdata/decision-int2.txt` holds the digests of this same test
file run on 8622d4b (its `decisionDigests`, written out there by a throw-away test of three lines, in a
detached worktree of 8622d4b). 800 lines with neither hole nor unmeasured request and 200 with unmeasured requests and
refused sends as the only losses (nothing is known late there): all 1,000 identical. 400 with unmeasured
requests and timeouts: 238 differ; the test only requires that such a line has a timeout up to three ticks
before an unmeasured request of the same target (the one situation D23 changes), which nearly every such line
has, so for this class the proof is the rule itself and the vectors, not the digest.

**The oracle with holes.** `TestHolesAgainstTheSends`: every script of one target over answers, refused sends,
timeouts and ticks with no request (7 ticks: 16,384; 9 ticks without timeouts: 19,683) in the three orders,
threshold 1 s. The oracle reads the script (the list of sends) alone: its stretches of losses between answers
and holes, and its holes. Every row must be a stretch's (start at its first loss; ended by its answer, or
`probe_stopped` inside it and at least the threshold long), so none reaches over a hole; `Gaps` must be the
holes; and a stretch of refused sends only (known at once, so the order of outcomes cannot matter), three or
more over the threshold, must have its row, to its last loss when a hole ends it. `TestRandomLinesWithHoles`:
400 lines of two targets with stalls of the probe, no row holds a hole, the gaps are the holes.
With the old rule put back (`Config.InFlightAfter` ignored) both fail, with `TestHoleBehindARequestInFlight`
and `TestOutageAfterAHole`.

**The verifier's tests here.** `TestVR3FalseOutageOverAHole`, `TestVR3HoleInsideLoss`: no outage over a hole,
one gap each (two with two targets), the open outage ends `probe_stopped` after 19.5 s.
`TestVR3WaitingLineEpisodes`: nothing waits in any case, the 6 s case is one line macro, the 9.5 s cases have
`LineMacro` 2. `TestVR3RowHoldsMore`: 0 of 1,475 rows hold more than what was sent inside them plus the
unbroken send-order stretch before the start, 0 fewer than what was sent inside. `TestVR2Oracle`: target
episodes 0 wrong of 4,000; answered rows 16 of 1,490 differ from its `vrow` (202 before): the ones looked at
hold one or two refused sends fewer than the send-order stretch before the start, in lines with answers up to
1.4 s late. Why the decision's run begins later there was not looked into (it is not a hole and not an
unmeasured request);
line episodes 1 of 4,000 (the last proven loss of a `probe_stopped` outage, section 11); `probe_stopped` rows 8
of 39.

**Changed expectations of older tests.** `TestGapNeedsNothingInFlight` is `TestGapIsBetweenSends` (requests in
flight that bridge the distance: no hole; a hole behind one request in flight: a hole, which the old test
called none). `TestNotMeasuredInsideAnOutage`: the outage starts after the unmeasured request, the loss before
it is an episode. `TestLastProvenLossOfAnOpenOutage`: 5 unmeasured requests in the row for 6 (above). Vector
`not-measured-inside-the-run` (start 2000 to 3500 ms; its history says so). `TestLineEpisodeEndedByAnUnmeasuredRequest`
is replaced by the four tests of D24.

**Planted faults.** In `hole.go` (the old rule always, no floor at a hole, no floor at an unmeasured request,
a loss before the floor not booked on the open outage, the bound as "at least", no end of the run, no count),
in `line.go` (no look at the runs, any run, a gateway's run, no settling at a run's end, no flush, the start
itself not dropped, the oldest dropped at the bound): each fails a test. The walk without its bound hangs the
bound's test. Two conditions that nothing could tell from their absence were removed (a result sent before the
latest one is not walked: the loop does nothing then; a request "in flight" that is not after the walk's
position: the bound covers it).

**Open.** The daemon test with M-01's engine (`routerd.TestOutageEndsAtAStallOfTheProbe`: a stall of 60 s, the
wake-up round times out, two rounds refused, answers) passes with the old rule too: in that bed the outage is
ended at the stall either way, later. It shows the whole path once; what tells the rules apart is
`routerd.TestOutageWatchAsksForTheRequestsInFlight` and the detector's tests. Not in this package: back-to-back
outages (N4), `probe_stopped` row counts, the 16 rows above.

### 12.1 Runs of M-02a-fix2

PC with 4 threads, a full gate of int/2 and another agent beside: `GOMAXPROCS=2`, `go test -p 1`, `nice`; fake
clocks only. Run on the code commit da8b4e9; the commit after it holds documents only.

| What | Result |
| :--- | :--- |
| `go test -p 1 -count=1 ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/ ./tools/speccheck/...` (amd64) | exit 0 |
| the same with `-race`, `./internal/probe/... ./internal/routerd/` | exit 0 |
| `go vet ./...` amd64 and mips, `go vet -tags router ./...` amd64 and mips | exit 0, four times |
| mips: `go test -p 1 -count=1 -tags router -exec qemu-mips-static ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/` | exit 0 (`outage` 220 s: the enumerations; `routerd` 192 s) |
| `tools/analyse.sh` | 11 of 12 steps ok; `govulncheck` finds nothing in the source and stops at "no binaries in dist/" (this worktree had none yet: the analysers ran before the router build, and `tools/build-matrix.sh` was not run) |
| `tools/scan.sh tree`, `specfmt -check` | exit 0 |
| `speccheck` | 1 finding, `modules_missing`, as on int/2 |
| `tools/router/build.sh --no-test` | exit 0, 12 steps ok, `router:seccomp-drift` among them |
| `go test -fuzz FuzzDetector -fuzztime 40s` | no failure |
| `routerd.TestOutageEndsAtAStallOfTheProbe` 10 times | exit 0 |
| guest, real router | not run (no access in this package) |

Size (router build), against int/2 8622d4b built the same way: stripped 5,243,071 B (the same; budget
5,570,560), `xz -9e` 1,290,228 B (140 B more; budget 1,376,256), load-writable 204,960 B (the same).

## 13. M-02a-fix3: the decision in send order (KF-0506, KF-0507)

On `pkg/M-02a-fix2` db9fb94. The recheck's tests (`fix2/repro/vf2_*_test.go` in the session's scratch folder)
were read and run on db9fb94 and here.

**F2-1 and what it showed.** `Detector.settle` moved a run's proven end to the run's last loss or to the result
being fed, not to "the latest loss sent before every request in flight" (R5), so refused sends and timeouts in
turns near the threshold were an outage in one order of a tick and none in another. Making `settle` exact would
have closed that case and left the rest: with the decision made on outcomes as they become known, an answer that
is known before the timeouts that complete the 15 s ends the run in one order and not in the other (31
timeouts and an answer: an outage only if the expiry of the timeout sent 1.5 s before the answer is handed over
before that answer); the same with an unmeasured request, and with a hole. Each of those needs "a run that has
ended but may still be proven by losses known later", for answers, unmeasured requests and holes, across
several targets. That is the send order, rebuilt case by case. So the decision was moved to where the counting
already was since M-02a-fix1.

**The design (brief D25).** One sequence: every result waits until all requests sent before it have their
outcome (`order.go`; one order for all targets, by send time and within one instant by the targets' order, as
a round sends them), and is then applied. `decide.go` reads the decision from that sequence with the brief's
rules as they are written: a run is consecutive losses; down when every measured deciding target has a run of
3 that reaches the threshold past the latest first loss; the end is the first deciding answer; a hole or a
stretch with every deciding target unmeasured ends the outage at its last loss; an unmeasured request ends a
run. The same sequence feeds the episodes and the row. Because the applied sequence is fixed by the sends and
their outcomes alone, so is everything read from it: this is the whole proof of "no dependence on the order of
the outcomes", and the tests below check it against a reference that never sees an outcome's time.

Gone with it: the rules for late losses (R9, D2), `settle` and the proven end, the hole walk and
`engine.InFlightAfter` (D22), the floor (D23), the held row and its bound (D19), the per-run tallies of round 3
of fix1 in their lazy form (what every target has lost when a run begins is noted when that loss is applied),
and four files (`judge.go`, `book.go`, `late.go`, `hole.go`). What is left: `outage.go` 278 lines, `decide.go` 268,
`order.go` 248, `line.go` 100.

What it costs. A transition is made when the result that decides it is *applied*: up to one echo timeout after
it is known (an outage's start was already that late with timeouts; its end now waits for the requests sent
before the answer, as its row did since fix1). The line state says `up` as soon as an answer that will end the
outage is known. A gateway's request in flight delays the decision like any other (the cause needs the
gateway's answers in the same order); before, a gateway kept nothing waiting.

`Feed` returns the first transition and `More` the rest: the batch of results that one outcome releases can
end an outage and open the next (`TestTwoTransitionsFromOneResult`), and more (`TestManyTransitionsFromOneResult`:
at most four wait; applying stops there and goes on when they are taken).

**Items of the recheck.**

| Item | What changed | Test |
| :--- | :--- | :--- |
| F2-1 R5 short with refused sends and timeouts mixed; order of a tick | the decision in send order | `TestOutageInEveryOrder`, `TestEveryScriptInEveryOrder`, `TestRandomLinesInEveryOrder`; vectors `refused-and-timeouts-at-the-threshold(-answer-first)`, `threshold-complete-after-the-answer(-answer-first)` |
| F2-3 stall between a restart and the first result (KF-0507, D26) | `Detector.restarted`: while an outage of the run before is not carried on, every applied result checks R15's 120 s against its own send time; past it the outage ends where the run before left it and `Gaps` counts it. `Resume`'s check at the start stays | `TestRestartThenNothingForALongTime` (60 and 89 s: carried on; 91 and 300 s: ended at 19.5 s, one gap); `TestRestartAtExactlyTheLimit` (first request exactly 120 s after the last loss: carried on; 120.001 s: ended) |
| F2-2 untested conditions of fix2 | the floor, the walk, the release bound and `engine.InFlightAfter` are gone. Of what is left: a gateway's hole does not end an outage, a gateway's answer does not make the line `up`, an old gateway answer is no cause | `TestGatewayTakesNoPart` |
| round 2-3: `cause()`'s `!down` term | none; the term stays. A gateway's run begins at or after its latest answer, so a gateway that is down and answered within the threshold needs the answer and the run's first loss at the same send time (both are applied: neither is sent before the other). That is the reachable case: answer and loss at 0 s, every target lost at 0 to 3 s, threshold 3 s: the gateway is down and the cause is `all_targets_lost`. (Round 2's claim that the term was unreachable missed equal send times; its panic plant met no such case in the suite or in 290 144 `FuzzDetector` execs.) | `TestDownGatewayAnsweredAtItsFirstLoss` (fails with `(!down \|\| true)`) |
| the walk's bound failing open | no walk | |

**Tests of the order.** `sameInEveryOrder` plays a script in the three orders of a tick (the bed's: timeouts
due, then the round; refused sends and unmeasured, timeouts, answers; the same with the answers before the
timeouts) and requires the same events with their whole rows and the same counters, no result out of order, and
the outages of `reference`, which reads the script round by round and target by target (start, end, kind of
end). `TestEveryScriptInEveryOrder`: every one-target script of 6 ticks over `ATUN.` (15,625) and over `ALT.`
(4,096; `L` is an answer 1.4 s late), every two-target script of 4 ticks each over `ATU` (6,561), threshold
1 s. `TestRandomLinesInEveryOrder`: 500 lines of 1 to 3 targets (a gateway in a quarter of those with more than
one), 160 ticks, with stalls, unmeasured requests and late answers: 527 outages. In the engine's orders the bed
keeps a request that is answered in flight until its answer is handed over (it fed it at once before, which
told the detector of a later send before an earlier one).

**The differential against pkg/M-02a-fix2.** `TestOutagesAgainstFix2`, `testdata/outages-fix2.txt`: the outages of
1,200 random lines as db9fb94 decided them (this test file's `outagesText`, run there in a detached worktree
by a throw-away test), in the three orders by seed.

| Lines | Outages of fix2 | The same now | Now, more | What must hold (and does) |
| :--- | ---: | ---: | ---: | :--- |
| refused sends only, answers at once (300) | 245 | 245 | 0 | the same outages |
| timeouts only (300) | 216 | 216 | 24 | every outage of before, same start, same end |
| timeouts, refused sends, unmeasured requests, stalls (300) | 291 | 273 | 14 | every outage of before is inside one now that starts no later |
| the same with answers 1.4 s late (300) | 359 | 307 | 14 | every outage of before overlaps one now |

So: nothing changes where nothing is known late. With timeouts, outages appear whose proof was complete only
after the answer became known. With unmeasured requests an outage can start earlier (15 s of loss whose last
timeouts were known after the unmeasured request were no outage; now the outage begins there and runs on
through the unmeasured requests: 18 of 291). With late answers an outage can also end earlier (the first answer
by send time; before, the first known) or start earlier (D2's late start after a slow answer is gone too,
though it was not asked for: it is the same rule). No outage of fix2 is gone in any class; none starts later.
The coordinator's expectation "only mixed refused/timeout runs near the threshold" is the smallest of these
classes; the others follow from the same cause and could not be kept apart from it.

**The verifier's tests here.** `TestVF2ProvenEndShortOfR5`: the outage 1000..17500 ms in all three orders.
`TestVF2StallBeforeTheFirstResultAfterARestart`: ended at 19.5 s, `probe_stopped`, 80 losses, one gap.
`TestVF2RestartThenHole`: as before.

**Changed expectations of older tests.** `TestHeldRow*` are `TestOutageWaitsForTheRequestsBeforeItsEnd`
(the outage is open until its ending answer is applied; the line is up), `TestStuckRequestDoesNotKeepTheOutageOpen`
(the window, not a bound in time) and `TestOutageEndsAtTheFirstAnswerSent` (19.25 s, was 20.0 s).
`TestRowIsMadeAtOnceWhenNothingIsOwed` is `TestRowIsMadeWhenNothingBeforeItsEndIsInFlight` (a gateway's
request in flight does delay it now). `TestNoOutageOpensOverAHeldRow` is `TestTwoTransitionsFromOneResult`.
`TestGapIsBetweenSends`, `TestAnswerInsideRun` and the order rules of `TestOrderRulesPlants` feed their results
through `feedAt`, which now says which requests are in flight meanwhile (they fed results out of send order
with nothing in flight, which no engine does). `TestLastProvenLossOfAnOpenOutage`: the stopped row ends at
20.5 s (the refused send known while a timeout was in flight is a loss of the outage once that timeout is
known). `TestRestartCountsFromTheCarryOn`: 39 losses of the new run for 38 (the loss that carries the outage on
is the second target's of the same round). Vector `hole-inside-loss`: the first row is made at 26,500 ms (was
25,500). The daemon's tests pass unchanged but one (`TestOutageFlushHandsOverTheHeldRow`: the outage is still
open before the stop).

**Planted faults.** In `decide.go`, `order.go`, `line.go` and `outage.go` (the conditions of the judgement, the
tally a target brings, the cause, the unmeasured stretch, the restart's limit, the tie of one instant, the
bound of the waiting transitions and its release, the line state, the gateway's part): each fails a test. Six
conditions that nothing could tell from their absence were removed: a once-only flag of the restart check (it
is checked until the outage is carried on), the check being for deciding targets only, counting a waiting line
episode at an answer (it is counted when the run that reaches it ends), `answeredAfter`, and two conditions of
the out-of-order answer.

**Open.** A result out of order (`Unordered`) can still move an outage's end (an answer that comes too late for
the order ends the outage at its own send time). Back-to-back outages (N4) and the target that is unmeasured
every few seconds are not in this package. Guest and real router: not run.

### 13.1 Runs of M-02a-fix3

PC with 4 threads, a gate and another agent beside: `GOMAXPROCS=2`, `go test -p 1`, `nice`; fake clocks only. Run
on the code commit 70f3c9d; the commit after it holds documents only.

| What | Result |
| :--- | :--- |
| `go test -p 1 -count=1 ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/ ./tools/speccheck/...` (amd64) | exit 0 |
| the same with `-race`, `./internal/probe/... ./internal/routerd/` | exit 0 |
| `go vet ./...` amd64 and mips, `go vet -tags router ./...` amd64 and mips | exit 0, four times |
| mips: `go test -p 1 -count=1 -tags router -exec qemu-mips-static ./internal/probe/... ./internal/routerd/ ./cmd/nmbd/` | exit 0 (`outage` 274 s: the enumerations; `routerd` 234 s) |
| `tools/router/build.sh --no-test` | exit 0, 12 steps ok, `router:seccomp-drift` among them |
| `tools/analyse.sh` (after the build, so `govulncheck` had the router binary in `dist/`; not the build matrix) | exit 0, 12 steps ok |
| `tools/scan.sh tree`, `specfmt -check` | exit 0 |
| `speccheck` | 1 finding, `modules_missing`, as on int/2 |
| `go test -fuzz FuzzDetector -fuzztime 40s` | no failure |
| guest, real router | not run (no access in this package) |

Size (router build), against pkg/M-02a-fix2 db9fb94 built the same way (stripped 5,243,071 B, `xz -9e`
1,290,228 B): stripped 5,243,071 B (the same; budget 5,570,560), `xz -9e` 1,284,712 B (5,516 B less; budget
1,376,256), load-writable 204,960 B (the same). The 131,072 B of stripped size between the bases of fix1 (main
9cfd6e1: 5,111,999 B at fc6264b) and of fix2 (int/2 8622d4b: 5,243,071 B) are M-04b: between fc6264b and
8622d4b lie the merges of pkg/M-04b (e425776) and of pkg/DOC-wayback (documents only), nothing else.
