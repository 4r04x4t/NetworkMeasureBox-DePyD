# M-09a notes: iPerf3 protocol client and engine (router first)

Implementer round of package M-09a from `docs/briefs/M-09.md` (pkg/M-09 `6222979`, accepted 2026-11-13), on
`pkg/M-09a` from int/2 `72a92d7`. Scope given by the orchestrator: the iPerf3 control protocol, the client and an
engine for the M-04 runner, **without** the public list, server names and the local server (M-09b, M-09c), and not
wired into nmbd's schedule (SPD-1 and M-04 do that). First speed engine of the TP-Link TL-WR1043ND v1 (linux/mips
softfloat, GOMAXPROCS 1, GOMEMLIMIT 5 MiB, RLIMIT_DATA 9 MiB, user nmb under ujail). Nothing ran on the router.

Sources read: the brief whole; the Python reference `nmb/speed/iperf.py@ad3758c` (client part, 1-300); the readiness
analysis of 2026-11-23 (topics "briefs" and "capacity"); upstream `esnet/iperf` at tag 3.16 (shallow clone of
`https://github.com/esnet/iperf`, commit `f9481e1cd35159929458513692e4a8f9fdd1bd6f`, read 2026-11-23 in the
session scratch folder, not kept): `src/iperf_client_api.c` 82-155 (stream creation, bidir order), 280-378 (client
state handling, `SERVER_ERROR` with two integers), 532-790 (run loop: the client keeps reading its receiving
streams until `IPERF_DONE`); `src/iperf_api.c` 2084-2165 (parameter and result exchange order), 2168-2265
(`send_parameters` members), 2367-2665 (`send_results`, `get_results`: required members, `omitted_*` pair rule,
stream ids looked up), 2668-2730 (`JSON_write`/`JSON_read`), 4531-4556 (`iperf_add_stream`: ids 1, 3, 4, ...),
1785-1800 and 1871-1905 (`--server-bitrate-limit` averaged over 5 s by default); `src/iperf_server_api.c` 558-625
(rate limit close, `--idle-timeout` with `-1` exits). The second source for every wire fact is the real 3.16 server
of the interop test (T-01 below), which accepts what the native client sends.

## Decisions (router addendum and what the brief leaves to the implementer)

| # | Decision | Why |
| :--- | :--- | :--- |
| D1 | Only the `net` package for the network; no `net/http`, `crypto/tls`, `crypto/rand`, `golang.org/x/sys` | Router addendum; `crypto/rand` brings the 32 MiB DRBG array back (RT-1043b2a); x/sys is a test-only module (docs/DEPENDENCIES.md), so `TCP_INFO` and `TCP_CONGESTION` are read with a raw `getsockopt(2)` on `syscall.TCPInfo` (only 8- and 32-bit members: one layout on every architecture) |
| D2 | The cookie and the payload seed come from an injected `func([]byte) error`; the engine's callers pass `internal/statefile/kernrand.Read` (brief said `crypto/rand`) | Router addendum; getrandom with flags 0 is what the router's seccomp filter allows |
| D3 | Upload payload: one block per stream, filled once from ChaCha8 (`math/rand/v2`) seeded with 32 kernel bytes per stream; not refilled per write (the brief's † refill) | Capacity analysis: ChaCha8 costs 33.6 MIPS instructions per byte, about the whole 400 MHz CPU at 100 Mbit/s; a pre-filled block is upstream's own method (brief 3.2 "Payload") |
| D4 | `RouterLimits()`: at most 4 streams, 15 s, 32 KiB send block and 32 KiB receive buffer per stream, results at most 64 KiB. `DefaultLimits()` keeps the brief's 16 streams, 60 s, 128 KiB block, 64 KiB receive buffer, 256 KiB results. The wiring (SPD-1) picks the router set in the router build | Measured heap per stream (below): about 33-44 KiB per further stream with 32 KiB buffers; 4 streams hold about 150-170 KB of client heap, far inside the 5 MiB budget and inside the first 4 MiB heap arena; `nofile 64` holds 1 control + 4 data sockets |
| D5 | Configured servers only: the engine takes `Target{Host, Port, RangeLast}` from the request and never looks anything up; no HTTPS list on the router | Router addendum; the list is M-09c and HTTPS-only |
| D6 | M-09a measures TCP download, upload and "both" (download, 3 s, upload, one retry after 8 s). UDP and `bidir` are refused as `plan_refused` (`protocol_not_in_m09a`, `direction_not_in_m09a`) and `omit` must be 0 | Scope of the order (upload and reverse download); on the router UDP needs the flood bounds of brief 3.2 and bidir doubles the streams; both stay open for a later M-09a round |
| D7 | The process CPU time (getrusage `RUSAGE_SELF`, user + system) is read at the start and end of the run; `cpu_limited` when it reaches 85 % of the elapsed time times the usable CPUs (min of GOMAXPROCS and NumCPU) | Router addendum; at GOMAXPROCS 1 a run that keeps one CPU busy cannot go faster, so the rate is the box's limit |
| D8 | Phase deadlines and the cancel close the sockets (`context.AfterFunc`) instead of socket deadlines | Socket deadlines are wall-clock times; the clock contract allows only the injected clock (F-04d 4.9.5), and with the fake clock the tests drive every deadline |
| D9 | Download rate: this side's bytes received inside its own window (TEST_RUNNING to its TEST_END) over that window; bytes still in flight after TEST_END are counted as data use, not in the rate. Upload rate: the server's received bytes over the server's receiving time (`end_time - start_time` of its streams), this side's window only when the server sends no times (recorded as `receiver_time: client_window`) | Brief 3.3, KF-0228 |
| D10 | Results sent to the server carry `cpu_util_*` 0 (the server requires the members; the client does not measure CPU per test in upstream's form) and, for an upload, `sender_has_retransmits` 1 only when `TCP_INFO` was read | Honest data: the server's record gets no invented retransmit counts |
| D11 | The minimal speed types are in `internal/speed` (Engine, Request, Result, Outcome, Refused, Budget, Usage, CPU, the reason codes) for M-04 to adopt; `Result.Reason` is "" (ok), `partial`, or the failed direction's own reason, and a cancelled or over-budget run keeps no value | Brief 6 shape, KF-0224 rule; M-04 has no contract yet (B1) |
| D12 | The fake server is a package of its own (`internal/speed/iperf3/fakeserver`, like `net/http/httptest`) because the client's and the engine's tests share it; it is test code and nothing in the product imports it | F-06's `fakes/iperf3` row (B8) is not built; a fake inside `internal/testbed` would be a shared file outside this package |
| D13 | A run ended by its context (cancel, budget, whole-run deadline) always sends CLIENT_TERMINATE before the sockets close, also when a step saw the end first (found by TestCancelKeepsNoValue under the race detector and qemu) | Brief 3.2 "Cancel" |

## Round 2 (independent check of ed5f4f1: 1 blocker, 2 majors, 2 minors)

| # | Finding | Fix | Test (fails without the fix: checked with a planted fault) |
| :--- | :--- | :--- | :--- |
| B-1 | A TEST_END from the server during the running phase made the running step return no reader channel and no error; the results step then waited on a nil channel for ever (cancel and deadlines could not end it) | Every state byte during the running phase is out of phase (TEST_END included, only the client sends it): a stated error keeps its reason, anything else is `protocol_error`; the running step never returns without an error or a reader; the results step refuses a missing reader and every receive selects on the phase's context | `TestServerTestEndDuringRunEnds` (the checker's repro, renamed), `TestStatesOutOfPhase` (every valid state byte in every phase where it is not the next one: 73 cases) |
| M-1 | The upload rate trusted the server's results (a fake claiming 10 GiB in 1 s gave 85.9 Gbit/s "ok" while 9.3 MB were sent) | `check.go`: per stream the server's bytes must be at most this side's sent bytes for that stream plus 37 (the cookie, for a server that counts it), and the server's receiving time must lie within 0.5 to 1.5 times this side's window; else `impossible_result`, no value, `check_failed` in the record (`server_bytes_over_sent`, `server_time_outside_window`) | `TestUploadServerClaimsChecked` (1 TiB, 10 GiB, end_time 0.01 s, end_time 3 s); `TestUploadRateIsTheReceiversCount` now has the fake claim half of what it read and checks the rate follows that claim and stays below what was sent |
| M-2 | No test proved the download rate is this side's own count | The fake claims ten times what it wrote | `TestDownloadRateIgnoresTheServersClaim`; `TestDownloadRateAndItsValues` now checks the exact rate (all bytes of the preload over the window) |
| m-1 | The engine test driver gave the loopback path 100 ms of real time | The driver waits for a condition: in a test window (the client's sleep and its run's deadline both scheduled) until the receivers read the payload (this side's new `Progress` in a download, the fake's count in an upload), polled through the bed's bounded wait and ended by the test's real deadline; every dial starts a new count | the whole engine suite; it also got faster (about 5 s a run) |
| m-2 | The server's cpu_util_* went to the record unchecked | Decoded as `CPUValid` only when all three are finite and 0..100; otherwise left out of the record (not an error) | `TestServerCPUOutOfRangeDropped`, `TestDecodeResults` |

A test whose fake acts while running gives the driver a payload no window reaches, so the window ends only by the
fake's message (otherwise the client's own TEST_END could come first and the byte would land in the results phase;
seen once under the race detector and once under qemu-mips-static before this rule).

The round-2 `Progress` callback is replaced in round 3 (N-1) by the polled `speed.Meter`. The checker's other repros
(no goroutine or descriptor left after a cancel or a stall in any phase, either direction) pass with the fixes; they
use the real clock and are not committed.

## Round 3 (recheck of 63930b6: B-1, M-1, M-2, m-2 confirmed fixed)

| # | Finding or decision | Fix | Test |
| :--- | :--- | :--- | :--- |
| N-1 | A blocking Progress callback held Run for ever, also after a cancel (called synchronously from the stream goroutines) | No callback: `speed.Meter` (two `atomic.Uint64`) in `Request.Meter` and `client.Deps.Meter`; the streams store into it, the runner polls `Meter.Load()`; the engine sets it to 0 at each try. The test driver polls it too | `TestStuckMeterReaderDoesNotHoldRun` (the checker's TestZZ2BlockingProgress, adapted: a stuck and a spinning reader; Run returns within 1 s of a cancel) |
| m-1 | The budget tests asked for more than the driver's default 64 KiB window payload | `TestBudgetStopsTheRun` waits for 1 MiB (the window ends by the budget stop), `TestUnlimitedBudgetRunsToTheEnd` for its whole 1 MiB, now asserted exactly; the other tests' payload targets were checked against what they assert (exact-rate tests wait for their whole preload; the others assert only a measurement above zero, or no data) | `go test -count=10 ./internal/speed/iperf3/` under nice |
| N-2 | Orchestrator's decision: a budget crossed after the window keeps the measurement | The client stops the run at the budget only inside the window; after it (bytes in flight at TEST_END, the drain) it sets `budget_exceeded_after_window` (per try and on the record) and keeps the value and reason. A download now drains its streams after IPERF_DONE until the server closes them (at most 10 s, not a failure), so the data use counts every byte | inside the window: `TestBudgetStopsTheRun` (data_budget_reached, no values, no flag); before it: `TestSpentBudgetConnectsNothing`; after it: `TestBudgetCrossedAfterTheWindowKeepsTheValue` (the fake sends a tail after TEST_END: value kept, reason ok, every byte counted, flag set). Plants: no flag, or no drain, make the last one fail |

Decided (orchestrator, after round 3): in "both", a download that crossed the budget after its window leaves no budget
for the upload, which then does not start; the row is `partial`, the download value and its
`budget_exceeded_after_window` kept, the upload `data_budget_reached` with no value (`stoppedBy` in result.go skips a
try that never started for a spent budget). Test: `TestBothKeepsDownloadWhenBudgetSpentAfterItsWindow` (fails with the
old rule).

## Round 4 (recheck of bd22dab: N-1, N-2 and the "both" rule confirmed)

| # | Finding or decision | Fix | Test |
| :--- | :--- | :--- | :--- |
| R3-1 | Nothing proved that the drain counts the bytes after the end (the fake's tail came before EXCHANGE_RESULTS) | The fake's `AfterDone` writes bytes on the streams after IPERF_DONE, before it closes them (`DoneSent`, `KeepOpen` let a test hold them open) | `TestDrainCountsBytesAfterTheEnd`; planted `drain()` returning at once: it fails (131,072 of 327,680 bytes), and so does `TestCancelDuringDrainKeepsTheValue` (131,072 of 196,608) |
| R3-2 | `TestUploadTCPInfoValues` could see no loaded latency: the sampler could miss every fake tick. The same holds on a real box for a 1-s test, whose first tick is its end | Root cause fixed in the product instead of only in the driver: the window's last reading (already taken for the retransmits) adds its RTT too, so a window always has at least one RTT sample | `TestLastSampleCarriesRTT` (client package; the fake clock never moves, no tick at all; fails without the fix); `TestUploadTCPInfoValues -count=50` three times while other packages' tests ran: 150 of 150 |
| Test fix | `TestCancelKeepsNoValue` could cancel during the pause and then wait for ever for a second test on the fake (seen once under the race detector) | It drives until the upload's three connections are in, then cancels in the upload's window, bounded by a real deadline. The engine test driver also prints every goroutine when a run hangs to its real deadline | the race runs below |
| Decision | A cancel during the drain (after IPERF_DONE) keeps the measured value: the test was complete | The client sends no CLIENT_TERMINATE after a complete test unless the cancel came during the drain itself; the drain ends at the cancel, the value and the bytes read until then stay | `TestCancelDuringDrainKeepsTheValue` |

## Figures

Heap per stream (`TestHeapPerStream`, client package, heap profile at rate 1 after two collections, bytes in use
from the client package's allocations while the streams run; router buffers 32 KiB):

| | 1 stream | 2 | 4 | per further stream |
| :--- | ---: | ---: | ---: | ---: |
| amd64 upload | 56,608 | 100,544 | 167,360 | 37-44 KB |
| amd64 download | 67,888 | 101,520 | 168,080 | 33-34 KB |
| mips (qemu-mips-static) upload | 46,960 | 86,312 | 152,560 | 35-39 KB |
| mips (qemu-mips-static) download | 53,512 | 86,816 | 153,128 | 33 KB |

Bound in the test: 44 KiB per further stream (one 32 KiB buffer and at most 12 KiB of connection bookkeeping).
The whole test process heap stayed below 0.6 MB (amd64) and 0.52 MB (mips). The scratch probe process on mips
(router limits, 4 streams, 5 s) had `HeapSys` 3.8 MB (the first heap arena) and allocated 0.25-0.65 MB in total
per run: no second 4 MiB heap step.

Loopback throughput (development PC, WSL2, 4 host threads, other agents' gates running; `iperf3` 3.16 as the server;
loopback, so these are CPU figures of the PC, not a line and not the router), 4 streams, Mbit/s:

| Run | down | up | both (down / up) |
| :--- | ---: | ---: | ---: |
| netns test, amd64, 3 s, DefaultLimits (three runs) | 1,849-4,004 | 1,534-4,659 | 2,212-5,357 / 1,737-4,922 |
| scratch probe, amd64, 5 s, DefaultLimits, GOMAXPROCS 2 | 2,395 | 3,194 | 3,336 / 2,893 |
| scratch probe, amd64, 5 s, RouterLimits | 3,151 | 2,941 | - |
| scratch probe, mips under qemu-mips-static, 5 s, DefaultLimits, GOMAXPROCS 1 | 2,063 | 2,342 | 2,378 / 2,229 |
| scratch probe, mips under qemu-mips-static, 5 s, RouterLimits, GOMAXPROCS 1 | 2,193 | 1,389 | - |

Process CPU on mips under QEMU (host time of the emulator): 3.7-5.5 s for 5-s runs at one CPU, 0.55-0.82 of the
elapsed time, so not `cpu_limited` (threshold 0.85). Every probe run exited 0 with reason "".

Size if linked into the router build (`go build -overlay` in scratch, `-tags router -trimpath -ldflags='-s -w'`,
linux/mips softfloat, int/2 `72a92d7`): nmbd 4,194,495 B; with the engine reachable and a dialer that does not
resolve names 4,325,567 B (**+131,072 B**); with `net.Dialer.DialContext` as the dialer (TCP dial and the Go
resolver) 4,653,247 B (+458,752 B). The resolver's share belongs to the bound dialer of the wiring. Writable LOAD
MemSiz 0x31e10 / 0x32310 (base 0x31d30): no new large BSS.

## Tests (brief T-ids)

| Test | Proves |
| :--- | :--- |
| proto `TestCookieForm`, `TestCookieValid` | T-04 |
| proto `TestFrames`, `TestDecodeResults`, `TestEncodeResultsRoundTrip`; engine `TestServerResultsChecked` | T-05, KF-0278 |
| proto `TestStates`, `TestServerErrorReport`, `TestParamsValidate`, `TestStreamIDs` | 3.1 points 2, 4, 10 |
| proto `FuzzIperf3Results`, `FuzzReadFrame`, `FuzzControlStream` | 8.2 (results decode, frame, state stream) |
| `TestParametersOnTheWire` | T-03 (parameter bytes, cookie form), T-12 (no `congestion`, omit 0), REQ-CT-0007 |
| `TestUploadRateIsTheReceiversCount`, `TestDownloadRateAndItsValues` | T-09, KF-0228, N5, REQ-CL-0350 |
| `TestUploadTCPInfoValues`, `TestNoTCPInfoMeansNoValue` | T-14, KF-0127, N4, REQ-CL-0198 |
| `TestDirectionsRun` | T-13, N13 |
| `TestBothIsOneRowDownloadFirst`, `TestFailedUploadIsRetriedOnce`, `TestBothUploadsFailedIsPartial`, `TestRefusedUploadIsNotRetried`, `TestRefusedDownloadMeansNoUpload`, `TestUploadWithoutDataIsPartial`, `TestProbableRefusalNotRetried` | T-11, KF-0224, REQ-CL-0079, -0107 |
| `TestBusyIsNotARefusal`, `TestUnreachable` | T-15, T-16, N2 |
| `TestRefusalForms` (15 vectors: 3.16, 3.20, 3.21/3.22 forms) | T-45 (a)-(e) |
| `TestBusyRangeTriesTwoFurtherPorts`, `TestBusyThenFreePort`, `TestBusySinglePortNoFurtherTry` | T-47, Q6 |
| `TestCancelKeepsNoValue` | T-19, cancel with CLIENT_TERMINATE |
| `TestBudgetStopsTheRun`, `TestUnlimitedBudgetRunsToTheEnd`, `TestUndecidedBudgetConnectsNothing` | T-28, T-29 (engine side) |
| `TestPlanRefusedBeforeConnecting` | T-07, T-44, N14, T-35 (no connection) |
| `TestImpossibleResult` | 3.6 "Impossible result" |
| `TestPhaseDeadline` | 3.2 phase deadlines |
| `TestCPURecordAndLimit`, `TestProcessCPUTime` | router addendum, REQ-RM-0025 |
| client `TestHeapPerStream` | router addendum (RT-1043b6 method), REQ-PP-0084 |
| `TestInteropUpstreamServer` (tier netns) | T-01 against `iperf3` 3.16: down, up, both at 4 streams, busy, and O-1 (3.16 `--server-bitrate-limit 1M/1`: a close in phase running, no refusal) |

The interop test runs in its own network namespace (netns tier, `Node.Exec` of `/usr/bin/iperf3 -s -1
--idle-timeout 20`), so the partner's port is private and nothing leaves loopback. Without `/usr/bin/iperf3` it ends
as not run with reason `profile-missing` (the tier package has no reason for a missing partner program; see open
items).

The same interop under qemu-mips-static ran as a scratch probe (not committed): the engine built for linux/mips
softfloat through `go build -overlay` (a `main` in scratch), run by `qemu-mips-static` against `iperf3 -s` on a
random loopback port of the PC, GOMAXPROCS 1. The netns tier does not run in QEMU user mode (namespaces and netlink
are not emulated, tools/router/qemu-user.notrun), and the test bed has no knob for a mips peer binary.

## Open

- UDP (jitter, loss, the flood bounds of brief 3.2) and `bidir`: refused for now (D6).
- `spec/vectors/speed/iperf3/` (brief 8.2): no `protocols` meta-schema exists yet; the fuzz seeds are in Go.
- Router seccomp: the filter allows only `socket(AF_UNIX)` (internal/sandbox `seccomp_linux_mips.go`); the engine
  needs `socket(AF_INET/AF_INET6, SOCK_STREAM)`, `connect`, `setsockopt` (TCP_NODELAY), `getsockopt`
  (TCP_INFO, TCP_CONGESTION, already allowed), `getrusage`, and the net poller's calls on TCP sockets. SPD-1's wiring
  must add them with argument rules; until then the router build cannot run the engine.
- Under qemu-mips-static the upload's `TCP_INFO` reads came back with zero retransmits on every run, while
  the amd64 runs show 98-129; whether QEMU user mode translates `struct tcp_info` for a big-endian guest is not
  checked. The device must confirm RTT, cwnd and retransmits.
- The `tier` package has no reason for a missing third-party program; `profile-missing` is used.
- T-01's `tbf`/`netem` shaping (rate within 2 % of a shaped link), T-41 (Pi 4), T-43 (ARM guests), T-45 (g) with
  3.22 and the authentication options (O-2), T-17 (runner's lock token), T-18 (bound dialer), T-20..T-27, T-49:
  runner, M-05 or other packages, or later rounds.
- KF-0224's register entry: M-09 is to be added to its "also" list (brief 2.3), F-03's.
