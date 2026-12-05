# M-01 implementer's notes (first round: the probe on the router)

Implementer's record of package M-01 (brief `docs/briefs/M-01.md`, branch `pkg/M-01` at `3f941c9`; its review was
not finished and the owner ruled code before more brief rounds). Base: `int/2` at `72a92d7`, branch
`pkg/M-01-impl`. Where the brief was unclear the Python reference (`nmb/probe/icmp.py`, `engine.py` at `ad3758c`)
decided; where the router addendum of the orchestrator (TP-Link TL-WR1043ND v1, OpenWrt 22.03.7, kernel 5.10, mips
soft-float, GOMAXPROCS 1, soft memory limit 5 MiB, data limit 9 MiB, user `nmb` 372 under ujail with its own seccomp
filter) needed something the brief did not say, the decision is here.

## 1. What this round holds

| Part | Where | Brief |
| :--- | :--- | :--- |
| Echo request and reply (pure) | `internal/probe/echo` | 3.4.2, 3.4.3 |
| RTT selection (pure) | `internal/probe/timing` | 3.4.4 |
| Minute statistics, RFC 3550 estimator, file format 1 | `internal/probe/minute` | 3.6.2, 3.7 (minute part) |
| Datagram ICMP socket with kernel receive timestamps | `internal/probe/sock` | 3.4.1, 6.2, 6.5 |
| Send/receive loop, pending table, outcomes, minutes | `internal/probe/engine` | 3.4.4, 3.5, 3.6.1 (finish timing), 6.2 |
| ICMP echo fake, datagram form (F-06 5.5.5) | `internal/testbed/fakes/icmp` | 8.3 |
| Router wiring: engine, recorder, files, status, log | `internal/routerd/measure*.go`, `cmd/nmbd/profile_router.go` | router addendum |
| seccomp rules for the echo socket | `internal/sandbox` | router addendum |
| `ping_group_range` | `tools/router/files/etc/init.d/nmbd` | 6.6, router addendum |
| Trace workload, guest step | `tools/router/daemonprobe --probe`, `seccomp.sh`, `guest-steps.sh probe`, `qemu-daemon.sh system:probe` | router addendum |

**Not in this round** (open, section 5): the `targets` part (Local Gateway, ISP First Hop, `config.watch`, kv
memories, target identity in a store), the store (`AddSamples`, the flush of 3.6.1 and its queue: there is no C-02
store yet; the minute summaries are computed in-process and written to files instead), `probe.stats` and
`probe.status` verbs, the outcomes to M-02, the bridge (direction A), link following (no netd), IPv6 on the router,
`spec/probe/limits.json`, `spec/status/probe.schema.json`, the event registry entries (B7), P-10's `nmb-probe`.

## 2. Decisions

- **D1 Datagram ICMP, not raw** (brief 6.6, O-F04-378; router addendum "pick one"). The kernel filters replies by
  the socket's identifier and fills the checksum, so nmbd parses only its own replies (the router's CPU is a 400 MHz
  24Kc; a raw socket would hand it every ICMP packet the router receives), and no capability is needed for it. The
  cost is `net.ipv4.ping_group_range`: the init script (`ping_range_ready`) sets the kernel default `1 0` to
  `372 372`, leaves a range that holds 372, and leaves any other value alone with one line on stderr (the brief's rule
  for a package on another system; the NMB image ships this package, so the image gets `372 372` the same way).
  The sysctl is set at each service start (it is not persistent across reboots; `/etc/sysctl.d` was not used
  because it would write the value unconditionally). Since the merge of int/2 dbcd7b9 (SPD-1) the capability file
  holds five empty sets: the echo socket needs no capability, and the filter allows no raw or packet socket.
- **D2 No `golang.org/x/net/icmp`.** REQ-RM-0017 and REQ-RM-1413 name it; the router build links no x/net (router
  deps are reviewed per package, and the size budget is tight) and the echo format is eight header bytes. The
  parser is written by hand, tested against F-05's golden and fuzzed. REQ-RM-1413's intent (no Python, no ping
  program) holds; the letter ("x/net/icmp") is a recorded difference for the gate (open item O2).
- **D3 No `golang.org/x/sys/unix` in the product.** It carries `go:linkname` lines, which `router:deps` allows in
  no linked package. `SO_TIMESTAMPNS_NEW` (64) and `SO_TIMESTAMPNS_OLD` (35) are constants of
  `internal/probe/sock` (literals: hermeticcheck's init rule refuses a package-level value that refers to
  `syscall`), and `SO_TIMESTAMPNS_NEW` of `internal/sandbox/seccomp_linux_mips.go`; `TestOptionNumbers` (every
  GOARCH) and `TestMipsEchoSocketRules` pin them against x/sys/unix, which only tests import. Under
  qemu-mips-static both timestamp options are refused (ENOPROTOOPT, seen in the trace): the probe then has no
  kernel stamp and takes the monotonic RTT, as designed.
- **D4 The seccomp filter's narrowest rules.** A new rule kind, `altRule` (alternatives of argument conditions,
  each `(arg & mask) == value`), in `internal/sandbox/bpf.go`. `socket` keeps AF_UNIX in any form and adds exactly
  `AF_INET, SOCK_DGRAM (| SOCK_NONBLOCK | SOCK_CLOEXEC), IPPROTO_ICMP`; `setsockopt` is allowed only at `SOL_SOCKET`
  with `SO_TIMESTAMPNS_NEW`, `SO_TIMESTAMPNS_OLD`, `SO_RCVBUF`; `sendto` and `recvmsg` are allowed (they act on
  sockets the process has; the only network socket it can make is the echo socket). IPv6 echo sockets stay refused
  on the router (no IPv6 target there). `recvfrom`, `sendmsg`, `shutdown`, `ftruncate` stay refused: `ftruncate` is
  reached only by statefile's Appender after a torn write, whose EPERM makes that writer refuse later writes
  (fail closed).
- **D5 Minute summaries in process, files instead of a store** (router addendum). Formulas of F-04b 3.5.4 / C-02
  2.5: sent, lost, min, avg = floor, max, p95 nearest rank `(95n+99)/100 - 1`, jitter = floor(sum |d| / (n-1)) over
  consecutive answered RTTs in send order. A sample belongs to the minute of its send wall time (KF-0361). A
  minute is finished at its end + 1.5 s + 100 ms (brief 3.6.1) and only when none of its requests is still in
  flight (so a forward wall step does not cut a reply off; a minute older than 2 minutes on the monotonic clock
  is finished whatever the wall says). The minute open at the stop is not written (it would show a short count).
- **D6 "RFC 3550 jitter" of the addendum.** Both figures are written: `jitter_us` (Python's stored figure, mean
  absolute difference) and `jitter_rfc3550_us` (RFC 3550 6.4.1/A.8 integer form `J += |D| - ((J + 8) >> 4)` in 1/16
  µs, over RTT differences in send order, carried across minutes, value at the minute's end). Python's live
  estimator (`int(J + (d - J)/16.0)`, `engine.py@ad3758c:277-279`) truncates at every step and therefore drifts
  low by up to about 15 µs; the native one follows the RFC's own code (NF-M01-9's naming).
- **D7 Files** (router addendum): `RUN/nmbd/probe.txt` always (header + last minutes, at most 4 KiB: two of the
  run tmpfs's 32 names and 8 KiB of its 64 KiB while it is replaced), and on the USB stick
  `/mnt/nmb-data/nmb/pm-YYYYMMDDTHH.txt` by UTC hour, appended, at most 15 KiB per file (the init script's `fsize`
  is 16 KiB per file; a full file goes on in `-2` ... `-9`). The stick's folder is opened anew for each write
  (never through a handle of a pulled stick). vfat with `umask=0077` gives every file mode 0700 and refuses a
  chmod that clears an x bit, so the file rule there is 0700. No retention on the stick (about 320 KB a day;
  FAT32's 65,534 names per folder last about 7 years of hourly files). Format: `docs/cli/nmbd.md`.
- **D8 Status**: the probe's members follow the daemon's own (`probe`, `probe_stamps`, `probe_targets`,
  `probe_minutes`, `probe_minute`, `probe_<n>`, `probe_store`, counters when not 0). Without the IPv4 socket the
  record is `degraded` with `probe_unavailable` (so `nmbd --status` exits 1: the probe is the daemon's job now).
  Target addresses are shown: they are the public defaults, not personal data; the scrubber masks only registered
  addresses. When gateways come (targets part) their addresses are class I and must be registered with C-04.
- **D9a Seccomp trace workload**: `daemonprobe --probe` (trace helper only) runs the daemon body with its probe on
  127.0.0.1 until the `probe_socket_open` line; `seccomp.sh trace_probe` runs it inside `unshare --user
  --map-root-user --net` with that namespace's `ping_group_range` set to `0 0` and `lo` up, because the gate's own
  environment has the range off (EACCES seen in the first build). The PC's sysctl is never touched.
- **D9b Payload send time**: bytes 16-23 of the payload carry the send wall time (brief 3.4.2, diagnosis only;
  the RTT never comes from it). The ICMP fake uses it to time its reply from the request's own send time.
- **D9 Randomness**: the 64-bit nonce from `internal/statefile/kernrand` (getrandom flags 0, already allowed);
  `crypto/rand` is not linked (`memory.sh deps` passes). The sequence number is one 16-bit counter of the engine,
  the request counter 32-bit; the socket generation is in the token.
- **D10 Targets on the router**: the default of `[probe] targets` in `spec/config/keys.json` (Python's four public
  resolvers), fixed in the router profile (`TestRouterProbeDefaults` compares them); the router build reads no
  `nmb.conf` yet. Refused classes (brief 3.3.1 †): unspecified, loopback, multicast, limited broadcast, link-local,
  zoned. `engine.Config.AllowLoopback` exists for the trace helper only (`daemonprobe --probe` pings 127.0.0.1 so
  that the trace holds `recvmsg`); no profile sets it (`TestRouterProbeDefaults`).
- **D11 Ticks**: fixed rate on Mono (`t0 + k·interval`); a tick more than one interval late skips the missed ticks
  (counted `probe_ticks_skipped`) and sends one round. Timeout 1.5 s from the request's own Mono; a reply read after
  it is late even when the expiry sweep had not run yet.
- **D12 Outcomes** as brief 3.5 and KF-0025: ENETUNREACH, EHOSTUNREACH, ENETDOWN, EHOSTDOWN, ENODEV,
  EADDRNOTAVAIL, EPERM (FIX-eperm, KF-0510) → lost at once with the tick's send time, counted as `lost_unsendable`; every other send error
  (EACCES, EINVAL, EMSGSIZE, ENOBUFS, EAGAIN, ENOMEM ...) → not measured, no sample. No socket → not
  measured. A request in flight when its socket's reader ends → not measured (taken out of sent and of its
  minute). A request that does not fit the minute's buffer is not sent (dropped). ICMP errors the kernel
  reports on the socket are read errors (counted inside sock); their request times out (lost). `sent` is always
  answered + lost_timeout + lost_unsendable + in flight (`TestOutcomesAddUp`).
- **D13 Q1** (priority, DSCP): the brief's default, no marking. **Q2** (p99): not computed.
- **D14 Golden** (F-05 3.7 "ICMP echo reply"): no component group has been captured through `tools/pyref.sh` yet,
  so `spec/vectors/probe/echo-parse.json` was made by running `parse_echo_reply` of `nmb/probe/icmp.py@ad3758c`
  (source extracted with `ast`, run with `python3 -I`, Python 3.12.3 of the PC, not the harness's Debian 13 root)
  on 13 byte strings; each vector carries Python's answer in `python_note` and a verdict (`same` 7,
  `python_wrong` 5: Python accepts replies that cannot carry the token and replies of code 1; `not_comparable` 1:
  the raw-socket form). A capture through the harness replaces it later (open item O3).
- **D15 Memory**: per engine 7.9 KB of state for 4 targets at 500 ms (pending table 32 slots: 4 x (1.5 s / 0.5 s + 3) =
  24, rounded up to a power of two; two 122-sample minute buffers per target); no allocation per request or reply in the engine (6 B per request in the unit test, from
  summaries); the reader allocates the source address per datagram (syscall.Recvmsg). In the daemon, the probe and
  the recorder allocate about 4.2 KB per minute (the recorder's lines and the RAM file); the heap after GC grows
  only by the fake's own record over 20 simulated minutes (`TestProbeHeapFlat`, method of RT-1043b6).

## 2b. Rounds 2 and 3 (device test 6 and the independent check of 0cf5d8c)

Device test 6 (nmbd of 0cf5d8c on the TP-Link, no WAN default route, every `sendto` ENETUNREACH) showed
`probe_1: 1.1.1.1 sent 120 lost 120` with no word of why. Round 2 (43a6c50..8e6639f) took that, by the
orchestrator's first message, as "unsendable is neither sent nor lost"; the orchestrator withdrew that: KF-0025,
brief 3.5, REQ-RM-1144 and docs/cli/nmbd.md require a ping that cannot be sent to count as lost, like a timeout,
and towards an outage (Python does the same since 6673b88, `engine.py@ad3758c:224-229`, but stores no cause).
Round 3 keeps `sent 120 lost 120` and adds the cause:

- **D16** The minute file is format 2 (`#nmb-probe-minutes/2`, 14 fields): `sent lost lost_timeout lost_unsendable
  not_measured dropped` before the figures. `lost_unsendable = lost` reads as "nothing left the box". The status
  has per target `probe_<n>_why` (that minute's split, `nothing_left_the_box`) and `probe_<n>_total`, the totals
  of brief 3.9 (`probe_sent`, `probe_answered`, `probe_lost_timeout`, `probe_lost_unsendable`,
  `probe_not_measured` always; the rest when not 0) and `probe_send_error` (errno code). One `probe_send_failed`
  line per new errno code.
- **D17** (finding 1) A socket that is open but made no sample since the last 5-second tick puts the probe into
  `not_measuring`: state `degraded`, error `probe_not_measuring`, a line with the errno code (or `no_samples`).
- **D18** (finding 4) At a stop the engine sends nothing more, resolves the requests in flight (1.5 s at most),
  emits every minute that is over by the wall clock, then returns; `stopMeasure` waits 1.7 s for it. The
  daemon's stop can therefore take up to about 2.7 s when requests are in flight to a target that does not
  answer (ujail kills after 5 s; the guest's `system:stop` allows 3 s).
- **D19** (finding 3) `ParseLine` takes only the text `AppendLine` writes: canonical numbers and addresses, no
  unspecified address, counts that add up; the verifier's crasher is a committed seed.
- Findings 5-10: a full minute buffer is not sent to (dropped, counted, in the file); tests that fail under the
  plants cut-ignore-inflight (`TestForwardStepWaitsForInFlight`), late-read-accepted
  (`TestLateReadIsNotAnAnswer`), token-counter-unchecked (`TestWrongCounterIsForeign`), rfc-noround
  (`TestRFC3550ExactVector`), each seen failing with its plant; `TestOutcomesAddUp`; a reply for an already
  finished minute is lost by timeout there; a reader's end voids its requests in flight
  (`TestReaderEndIsNotMeasured`); the recorder splits a batch at the hour (`TestRecorderSplitsAtTheHour`); D15
  corrected (32 slots).
- **D20** (micro-round N1 after the recheck of 5c37d3c; brief 3.6.2, REQ-CL-0152, F-04b `sent >= 1`) a minute
  without samples (`sent` 0: every due request failed locally, e.g. `ENOBUFS`, or was dropped) is not emitted: no
  line in `probe.txt` or on the stick, no `probe_<n>`, not counted in `probe_minutes`/`probe_minute`, as no
  minute is written without a socket. Its gaps stay in `probe_<n>_why` (the engine's reading keeps it as the
  latest minute), `probe_<n>_total` and `probe_not_measured`. Tests `TestMinuteWithoutSamplesIsAbsent`
  (engine) and `TestDaemonNotMeasuring` (routerd, after 70 s), each seen failing with the fix taken out.

## 3. Requirement and test trace (this round)

| Id | Test |
| :--- | :--- |
| REQ-RM-0005, REQ-PP-0028, NF-M01-3, NF-M01-7 (selection, fixed rate) | `timing.TestRTTSelectVectors`, `engine.TestFixedRateAndSkippedTicks`; the netem timing run of T-M01-01 is open |
| REQ-RM-0017, REQ-PP-0032, REQ-AR-0008, REQ-RE-0227, O-F04-378 | `sock.TestEchoSocketInNode`, `sock.TestEchoSocketRefusedOutsideGroupRange` (netns), `echo.TestBuildLayoutAndRoundTrip`, `sandbox.TestMipsEchoSocketRules`, `qemu-user.sh init_ping_range` |
| REQ-RM-0018, REQ-RE-0070, NF-M01-9 | `minute.TestSummaryEqualsTwoPass`, `minute.TestRFC3550Estimator`, `minute.TestAccumulatorAllocatesNothing` |
| REQ-RM-1144, REQ-CL-0223, KF-0025, REQ-TS-0075 | `engine.TestSendErrors`, `engine.TestMinuteOfOnlyUnsendable`, `engine.TestNoRouteIsUnsendable` (netns: real socket, no route), `minute.TestOutcomeCounts`, `routerd.TestDaemonWithoutRoute`, `routerd.TestDaemonNotMeasuring`, `engine.TestNoSocketNoSamples`, `routerd.TestDaemonWithoutICMPSocket` |
| REQ-CL-0152, KF-0361 | `minute.TestUnmeasuredIsAbsent`, `engine.TestSampleStampedWithSendTime` |
| KF-0222 | `echo.TestGoldenEchoReply`, `echo.FuzzICMPEcho`, `engine.TestRepliesThatDoNotCount` |
| KF-0052, KF-0253 | `engine.TestWallStepBetweenSendAndReply`, `timing.TestRTTSelectVectors` |
| REQ-RE-0069 (500 ms, default targets) | `engine.TestFullMinutes`, `cmd/nmbd TestRouterProbeDefaults` |
| REQ-TS-0041 (runs continuously) | `engine.TestRunLoop`, `routerd.TestDaemonMeasures`, guest `system:probe` |
| brief 6.5 (byte order, 32-bit timespec) | `sock.TestKernelStamp`, `sock.FuzzTimespecCmsg`, all probe tests under qemu-mips-static |
| router addendum: files, status, memory | `routerd.TestDaemonMeasures`, `routerd.TestRecorderPartsAndBounds`, `routerd.TestProbeHeapFlat`, `engine.TestSteadyStateMemory`, `minute.TestLineRoundTrip`, `minute.FuzzMinuteLine` |
| router addendum: seccomp | `sandbox.TestAltRule`, `sandbox.TestMipsEchoSocketRules`, `router:seccomp-trace` (daemonprobe --probe), `router:seccomp-drift` |
| F-06 5.5.5 fake | `fakes/icmp.TestEchoLossPatternDelayDuplicate`, `fakes/icmp.TestEchoWrongIdentifierAndErrors` |

## 4. The golden's script (D14)

```python
import ast, json, struct, sys
src = open(sys.argv[1]).read()          # git show ad3758c:nmb/probe/icmp.py
tree = ast.parse(src); ns = {"struct": struct}; code = ""
for node in tree.body:
    if isinstance(node, ast.Assign) and any(getattr(t, "id", "") == "ICMP_ECHO_REPLY" for t in node.targets):
        code += ast.get_source_segment(src, node) + "\n"
    if isinstance(node, ast.FunctionDef) and node.name == "parse_echo_reply":
        node.returns = None
        for a in node.args.args: a.annotation = None
        code += ast.unparse(node) + "\n"
exec(code, ns)
for c in json.load(open(sys.argv[2])):   # [{"name", "hex", "raw"}]
    r = ns["parse_echo_reply"](bytes.fromhex(c["hex"]), c["raw"])
    print(c["name"], None if r is None else list(r))
```

## 5. Open

- O1 closed by SPD-1 (int/2 dbcd7b9): `/etc/capabilities/nmbd.json` has five empty sets; M-01 needs none (D1).
- O2 REQ-RM-0017/-1413 name `x/net/icmp` (D2): the gate or the owner accepts the hand-written parser.
- O3 F-05's golden through the harness (D14).
- O4 The rest of the brief (section 1 "Not in this round"), with T-M01-01 (netem timing pair), -06, -08, -10,
  -11, -13 (config), -15 .. -22, -24 .. -27, -29, -30, -31 on the Pi 4, and the vectors files of 8.4 other than
  `echo-parse.json` and `rtt-select.json`.
- O5 Not run on the real router; the guest run is QEMU malta (section 6).

## 6. Runs (development PC, WSL2 kernel 6.18, go1.27.4; GOMAXPROCS=2, -p 1, nice; load 8-16 from other agents)

| What | Result |
| :--- | :--- |
| `go test ./...` (amd64) | all packages ok but the two reviewed-list tests of `cmd/nmbd` and the reviewed-names tests of `internal/routerd` and `seccompgen` on the first run; all fixed, re-run per package |
| `go vet ./...` on amd64, arm64, arm, mips, mipsle, and `-tags router` (amd64, mips) | exit 0 each |
| `tools/analyse.sh` | gofmt, vet, staticcheck, gosec, govulncheck, gocyclo, cleancode, hermeticcheck, shellcheck, scriptrules, nosec, gosecvet-module: ok after the fixes of commits 5dd59c9, f80b322 (cyclomatic splits, hermetic literals and init, gosec reasons, doc comments) |
| `tools/scan.sh tree` | ok (137 s) |
| `tools/router/build.sh --no-test` at 2881338 | all 12 steps ok (deps, build, size, mem, seccomp-trace, seccomp-drift, ipk, probes, docs, recipe, nokey, fw-netns) |
| `tools/router/qemu-selftest.sh` at 2881338 | 224 cases passed |
| netns tier (`tools/test.sh N`) | all 88 tests passed, among them `TestEchoSocketInNode` and `TestEchoSocketRefusedOutsideGroupRange`; the run's "repository unchanged" check failed because a build ran beside it (re-run alone: see the final report) |
| mips under qemu-mips-static | `GOARCH=mips go test ./internal/probe/... ./internal/sandbox` ok; router:seccomp-trace runs the daemon with its probe (socket, setsockopt, sendto, recvmsg in the trace; both timestamp options ENOPROTOOPT under qemu-user) |
| sizes (router build) | stripped 4,325,567 B (int/2: 4,194,495 B; +131,072 B; budget 4,784,128), xz -9e 1,087,912 B (budget 1,245,184) |
| malta guest 1 (`qemu-system.sh --daemon-steps --ram 64`, ipk of 2881338) | 30 steps, 2 failed: `system:status` (call 1 answered `unknown`, reason `ahead`: the record stamped later than the client's own boot clock; call 2 ok; not a path of the probe, see O6) and `system:crashloop` (49 log lines for 5 starts against 8 per start: the probe's start lines; the bound is 11 now, b50f660). `system:probe` ok: `ping_group_range` 372 372, probe.txt with 25 lines, `probe: ok`, `probe_stamps: new`; every ping lost (the guest's user network answers no ICMP), 115-120 requests a minute (skipped ticks: the host stalled the guest). VmRSS 6,088 kB after 5 minutes (b3 runs: 5,180-5,236 kB; limit of the step 6,144 kB), VmData 6,108 kB (5,720), go_sys_kb 5,903 (5,515). Output `~/nmb-work/M-01/guest1-steps.out` |
| malta guest 2 (same ipk, `qemu-daemon.sh` of b50f660) | all 31 steps passed, among them `system:status`, `system:probe` (`probe: ok`, 21 lines in probe.txt, `probe_1: 1.1.1.1 sent 120 lost 120`), `system:crashloop`, `system:rss` (VmRSS 6,000 kB, VmData 6,040 kB, go_sys_kb 5,835 after 5 minutes), `system:writes`, `system:tmp-full`. Output `~/nmb-work/M-01/guest2-steps.out` |

- Round 3 runs (aa9b8b3 unless named): `go test ./...` 0; mips probe and sandbox tests 0; netns
  (`TestNoRouteIsUnsendable`, `TestEchoSocket*`) 0; FuzzMinuteLine 120 s 0, FuzzICMPEcho 30 s 0; `go vet` on five
  arches and `-tags router` 0; `tools/analyse.sh` 0; `tools/scan.sh tree` 0 (after 467764f: a fuzz seed held a
  non-documentation address); `tools/router/build.sh --no-test` 0 (12 steps; stripped 4,391,103 B, xz
  1,093,236 B); `qemu-selftest.sh` 224 passed (1610470); `tools/test.sh N` 0. Malta guest 3 (1610470: the
  guest's user network gave no route, so every send was ENETUNREACH, as on the device): `system:status` and
  `system:rss` (VmRSS 6,244 kB) failed; guest 4 (aa9b8b3, the allocation fix): `system:rss` ok (VmRSS 6,000 kB,
  VmData 6,364 kB, go_sys_kb 6,159); 30 of 31 steps ok, `system:status` failed again (call 1 `no_answer`), see O6.
  Outputs `~/nmb-work/M-01/guest3-steps.out`, `guest4-steps.out`.
- O6 `system:status` call 1 `ahead` in guest 1: the status client judges the record by its own `/proc/uptime`
  (10 ms steps) and the daemon stamps it from its start's boottime plus the monotonic clock; a record touched
  less than 10 ms before the client reads can be "ahead". Guests 3 and 4 answered call 1 `no_answer`
  (the client's 1 s connect, 2 s answer), call 2 16 s later was ok. Call 1 comes right after `fw4 restart`,
  which keeps the emulated CPU busy; the daemon skipped 7 ticks in that time (`probe_ticks_skipped: 7`), so it
  was not scheduled for seconds. With the probe this failed in 3 of 4 guest runs, without it in 1 of 20
  (RT-1043b3..b6): the probe's extra work (8 sends a second) makes a starved daemon miss the 2 s more often.
  Not seen on the device (device test 6: probe ok). Open: for RT-1043b's owner (the step's bounds under QEMU) or a
  later M-01 round (less work per tick).
- O8 `seccompgen linked` saw `? internal/runtime/syscall/linux.Syscall6` ("its address is stored in the data")
  in the shipped nmbd of 43a6c50 only, and not in 1610470: the entry was added (8e6639f) and removed again. The
  scan's function-value detection depends on the link layout; for the owner of `tools/router/seccompgen`.
- O7 VmRSS after 5 minutes is 6,088 kB, 56 kB below `system:rss`'s 6,144 kB: the probe costs about 0.9 MB of RSS
  in the guest (two goroutines, the socket's poller registration, the buffers). The device check (RT-1043f)
  should look at it; lowering it (e.g. one goroutine less: the recorder on the loop's tick) is a later round.
