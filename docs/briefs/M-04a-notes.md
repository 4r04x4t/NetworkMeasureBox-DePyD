# M-04a notes (implementer)

Notes to brief M-04a, round 1, on `pkg/M-04a` (int/2 `9341d56` with `pkg/SPD-1` merged, then int/2 `dbcd7b9`
merged when SPD-1 was accepted).

## Decisions taken while writing the code (beyond brief M-04a section 4)

| # | Decision | Why |
| :--- | :--- | :--- |
| I1 | `netx.Dialer.DialDirect` (new, `internal/netx/direct_linux.go`): TCP connect by the system calls (socket non-blocking, SO_BINDTODEVICE when pinned, the descriptor on Go's poller through an `os.File`, `connect(2)` inside the poller's write callback, SO_ERROR, getpeername, `net.FileConn`). The router profile hands it to the runner instead of `DialContext` | `net.Dialer.DialContext` links Go's resolver even for an IP literal: +131 KB of `net` and +20 KB of `dnsmessage` text in the router build (measured, `go tool nm`). The first version called connect before the poller was armed and lost the edge of a fast connect about one dial in thirty (seen as `server_unreachable` and `stream_failed`); `TestDialDirectManyConnects` holds the order |
| I2 | D19 settled: the router build resolves no names (`RunDeps.Resolve` nil). A server name gives an error row `dns_failed` | the size (below); `[iperf] target_host` on the router is an IP literal |
| I3 | `speedstore.Row.Prepare` lets an `error` row with `reason_code` `partial` keep its measured direction (M-04 3.6.1; the rule M-04 B1 asks F-04b K-b2/K-b3 to take). Every other non-ok row still refuses a measured value | without it the store refused every partial row of the engine |
| I4 | `speedstore.Store.UsageView` (new, `view.go`): a copy of the counters rolled to now's windows, and `ok` false when the stick's usage file was refused or the clock is before 2020 | the admission needs the windows of now and the fail-closed fact; nothing is written |
| I5 | The runner's log lines carry codes and numbers only: `speedtest_result` (job_id, class, status, stored, reason), `speed_count_failed`, `speed_row_refused`, `speed_engine_panic`, `speed_job_panic`, `speed_stop_timeout`, `speed_log_dropped` | D17; the logger's own levels (info, warn) |
| I6 | A person's job that ended without the lock (600 s, or a stop while waiting) writes one `skipped_busy` row (`busy`, `cancelled`) | M-04 3.6.2 "one row per due engine" |
| I7 | M-04's rule wins over M-09a's drain decision: a run whose context ended is aborted whatever the engine returned, also when the cancel came during the drain after a complete test (the engine's record in `raw_json` keeps what it measured) | M-04 3.11; the runner cannot tell a drain from a window by its result |
| I8 | `getrusage` is ruled to `RUSAGE_SELF` (argument 0) in the filter, not allowed in every form | least privilege; the engine reads only its own process |
| I9 | The engine's `client_version` is `NetworkMeasureBox` or `NetworkMeasureBox/<12 hex of the revision>` | no invented version |
| I10 | The schedule's first timer is made in `Start`, not on the loop's goroutine | a clock step between `Start` and the goroutine's first statement moved the first cycle (found by `TestScheduledRunThroughTheDaemon` failing once in the full run) |
| I11 | `qemu-system.sh` gets `NMB_QEMU_IPERF_PORT` (only with `--daemon-steps`): one restricted user-mode NIC (`restrict=on`) whose only way out is `guestfwd` of 10.0.2.100:PORT to the PC's 127.0.0.1:PORT through `nc`; unset, the guest has `-nic none` as before. The step `system:speedtest` (qemu-speed.sh, guest-steps.sh `speedtest`) runs `nmbd --speedtest` and `--results` as root | the order's guest step; the PC runs the iperf3 3.16 server. The guest measures the download only: the forward queues an upload, the server's receiving time comes out about ten times the client's window, and M-09a's check refuses it as `impossible_result` (guest run 2) |

## Size (R16) — over the stripped budget

go1.27.4, linux/mips GOMIPS=softfloat, `-tags router -trimpath -ldflags='-s -w'`, `-p 1`, GOMAXPROCS=2.

| Build | Stripped | xz -9e |
| :--- | ---: | ---: |
| int/2 `dbcd7b9` (SPD-1 round 3) | 4,522,175 | about 1,117,600 |
| M-04a, dialer `netx.Dialer.DialContext` (Go resolver linked) | 5,111,999 | 1,260,900 |
| M-04a, the same with the name resolver of resolv.conf | 5,111,999 | 1,259,556 |
| **M-04a as committed (DialDirect, no resolver)** | **4,915,391** | **1,198,668** |
| budget of `tools/router/build.sh` | 4,784,128 | 1,245,184 |

The xz figure is inside its budget (46,516 B left). The stripped file is 131,263 B over: two 64 KiB steps. The
file is the sum of three LOAD segments padded to 64 KiB plus the section names (191 B): text 0x2824fc (padded
0x290000), read-only 0x1f1db8 (0x200000), writable file size 0x11000 (0x20000). Fitting needs three steps fewer
(about 9.4 KB of text, 7.5 KB of read-only data and 4.1 KB of writable data, or more of one), and the writable
data is the standard library's (`internal/strconv.pow10Tab`, `syscall.errors`), not this package's (+228 B).
What this package adds (text, `go tool nm`): runner 57 KB, iPerf3 engine with client and proto 77 KB, netx
15 KB, routerd 13.5 KB, speedstore 6.6 KB, budget 3.4 KB; `.gopclntab` +108 KB and `.go.type` +30 KB follow
the code. The order's estimate ("the engine adds about 131 KB") was M-09a's figure for the engine alone.

Writable LOAD MemSiz 0x31ff8 (204,792 B; budget 262,144): router:mem holds. The budget was **not** raised: that
is the orchestrator's decision (a new measurement is here; the image size rule of RT-1043a3 6.4 is the limit).

## Requirements and tests

| Id | Tests |
| :--- | :--- |
| M04A-R1 | `TestIdentityAndRunWiring` (cmd/nmbd, router tag), `TestScheduledRunEndToEnd` (netns) |
| M04A-R2 | `TestNoServerNoRow`, `TestServersOf`, `TestPlanOf`, `TestNames`, `TestSpeedTestNotConfigured` |
| M04A-R3 | `TestScheduleFixedInterval`, `TestScheduledRunThroughTheDaemon`, `TestScheduledRunEndToEnd` |
| M04A-R4 | `TestPersonRunStoresOneRow`, `TestVerbs`, `TestSpeedTestThroughTheDaemon`, `TestSpeedTestWithoutDaemon`, `TestSpeedTestOptionsOnTheLine` |
| M04A-R5 | `TestScheduledBusyRow`, `TestQueueOrderAndBound`, `TestWaitTimesOut`, `TestLockOrder` |
| M04A-R6 | `TestCancelAbortsTheRun`, `TestShutdownAbortsTheRun`, `TestEngineDeadline`, `TestEngineErrorAndPanic`, `TestSpeedCancelThroughTheDaemon` |
| M04A-R7 | `TestPersonRunStoresOneRow`, `TestRowStatuses`, `TestLinkMissing`, `TestLongRecordIsCut`, `TestPartialRowKeepsItsValue` |
| M04A-R8 | `TestCounting`, `TestCountAndSampler`, `TestSysLinksRouteAndBytes`, `TestScheduledRunEndToEnd` (counter `ok`, usage on `wan0`) |
| M04A-R9 | `TestAdmit`, `TestCapReachedSkips`, `TestUsageUnreadableFailsClosed`, `TestBudgetHandedToEngine`, `TestUsageView`, `TestSysLinksClass` |
| M04A-R10 | `TestAdmit` (person rows), `TestPersonUnlimited` |
| M04A-R11 | `TestBudgetAfterWindowAndStatus` |
| M04A-R12 | `TestBudgetAfterWindowAndStatus`, `TestSpeedTestThroughTheDaemon` (`speed_last_cpu_limited`) |
| M04A-R13 | `TestScheduleFixedInterval`, `TestScheduledBusyRow`, `TestBudgetAfterWindowAndStatus`, `TestSpeedTestThroughTheDaemon` |
| M04A-R14 | `TestPersonRunStoresOneRow` (the NULL columns) |
| M04A-R15 | `TestMipsGetrusageRule`, `TestMipsStatefileCallsAllowed`, `TestStatusRunWithSpeedTest` (daemonprobe), router:seccomp-trace and -drift |
| M04A-R16 | router:deps, memory.sh deps; router:size (over, above) |
| M04A-R17 | `TestHelpMatchesReference` (the usage block of docs/cli/nmbd.md) |
| I1 | `TestDialDirect`, `TestDialDirectRefusals`, `TestDialDirectManyConnects` |

## What ran (2026-11-24, PC: WSL2, 4 threads, GOMAXPROCS=2, -p 1, nice; other agents running)

| Run | Result |
| :--- | :--- |
| `go test -p 1 ./...` | exit 0 (round 3, after the I10 fix; round 2 had one failure of `TestScheduledRunThroughTheDaemon`, the race I10 fixes) |
| `go vet` linux amd64, arm64, arm, mips, mipsle; mips `-tags router` | exit 0 each |
| mips tests under `qemu-mips-static` (`internal/speed/...`, netx, speedstore, sandbox, routerd, cmd/nmbd) | exit 0 |
| netns bed `TestScheduledRunEndToEnd` (`NMB_TESTBED_TIERS=netns`) | ok, 6 of 6 runs after I1's fix (download 2 streams, 3 s, row ok, counter `ok`, usage on `wan0`) |
| `tools/analyse.sh` | exit 1: gosec G115 at `internal/routerd/callheap_test.go:196` only (int/2's file, unchanged here); every other step ok |
| `tools/scan.sh tree` | exit 0 |
| `tools/router/build.sh --no-test` | exit 1: router:size (over, above) and router:seccomp-drift (the `?` site, below); router:seccomp-trace ok (getrusage traced; the person's iPerf3 run against the PC's iperf3 3.16 on loopback, download and upload, `speedtest exit 0 rows 1`), deps, build, mem, ipk, probes, docs, recipe, nokey, fw-netns ok |
| `tools/router/qemu-selftest.sh` | exit 0, 228 cases |
| malta guest 1 (`--daemon-steps --ram 64`, `NMB_QEMU_IPERF_PORT`, ipk of 1442be9) | exit 1. `system:speedtest` FAILED: no default route yet (the guest's `ip` calls raced netifd's bring-up of br-lan), so the row is the skipped one: `{"status":"skipped_busy","reason_code":"link_missing","stored":true}`, also in `nmbd --results`. `system:status` FAILED (call 1 `stale` right after `fw4 restart` while netifd brought up the new NIC). `system:rss` FAILED: VmRSS 6,664 kB (limit 6,144). Every other step ok |
| malta guest 2 (the same, with the address and route rows) | `system:status` ok; `system:speedtest` FAILED by its rule (an ok row): the jailed nmbd ran the person's test over the forward, download **6,432,930 bit/s** measured (2 streams, 3 s), the upload refused by M-09a's check (`impossible_result`, `server_time_outside_window`: the server's receiving time 31.7 s for a 3.2 s window, the forward's queue), row `error`/`partial` with the download kept, counter `ok` (32,156,800 B on br-lan against 30,894,976 B of the engine), CPU 21.4 s of 40.7 s, not cpu-limited. The step measures the download only since (not rerun in a guest). `system:rss` FAILED again: 6,332 kB. `system:crashloop` and `crashloop-early` FAILED ("the console did not answer", MemAvailable unread; both ok in run 1). Exit 1, 4 steps failed; the others ok. Outputs `~/nmb-work/M-04a/guest{1,2}-steps.out` and `.console.log` |

## Plants (each test fails without its code; scratch worktree, reverted)

| Plant | Caught by |
| :--- | :--- |
| scheduled run ignores the lock | `TestScheduledBusyRow` |
| `Count` returns the engine's bytes only | `TestCountAndSampler`, `TestCounting` |
| admission ignores unreadable usage | `TestAdmit` |
| admission gives a person no unlimited budget | `TestAdmit` |
| a run whose job context ended is stored as a result | `TestCancelAbortsTheRun` |
| a run past its deadline is stored as a result | `TestEngineDeadline` |
| the store refuses partial rows again | `TestPartialRowKeepsItsValue` |
| an empty server address stored as a value | `TestRowStatuses` |
| cap skip rows not throttled | `TestCapReachedSkips` |
| connect before the poller is armed (the first DialDirect) | `TestDialDirectManyConnects` was written after it was seen in engine runs (2 failed dials in 8 runs before the fix, 20 of 20 after) |

## Not verified, open

- router:size: over by two 64 KiB steps (above); the budget is the orchestrator's.
- router:seccomp-drift: `seccompgen linked` reports `? internal/runtime/syscall/linux.Syscall6 (its address is stored
  in the data: a function value)` in **daemonprobe**'s shipped build only. The word 0x000287a4 (that function's
  address) occurs twice in daemonprobe's `.go.type` section, which `addData` scans with the data sections; no
  function value of it is linked (`-dumpdep` shows none). A coincidence of layout in the test helper, left to the
  orchestrator (the tool, or a reviewed line in `linked_refused_linux_mips.txt`); nothing was changed in the tool.
- system:rss on the malta guest: VmRSS 6,664 kB after 5 minutes against the step's 6,144 kB (run 1). The binary
  is 393 KB larger than int/2's (its pages count in VmRSS); no split of RssFile and RssAnon was taken.
- The guest's download ran over QEMU's user-mode network and `nc`: its rate is the forward's, not a line's.
- `[usb_uplink] daily_limit_mb`, the refusal pause, M-09's rest rule, `speed.hold`, the cron schedule, M-03, C-11,
  R-01, M-12, events: not here (brief section 6). bound_iface/bound_ip stay NULL until RouteGet.
- The cancel during a connect in progress (DialDirect's deadline path) has no test: a black-hole address needs the
  netns bed's impairment.
- `gosec` in analyse reports `internal/routerd/callheap_test.go:196` (G115), a file of int/2 this package does not
  change.

## Round 2 (independent check of 6db81a4/833cec2: 1 blocker, 3 majors, minors; the coordinator's decisions applied)

| # | Finding | Change | Tests (each fails without the change: plants below) |
| :--- | :--- | :--- | :--- |
| B1 | A restart of nmbd or a detach of the stick forgot a reached cap: `UsageView` gave zeros as trusted | `speedstore.UsageView` returns `UsageTrust{PeriodKnown, DayKnown, Reason}`: a window is not known while the counters live in memory and began after it (Open, a detach; the first set clock when the store opened before it), when the stick's usage.json was refused, or before 2020. `budget.Admit` fails closed (`data_count_failed`) only for a cap of an unknown window; an uncapped link runs; a person's run stays Unlimited. The record shows `usage_period_known`, `usage_day_known`, `usage_unknown_reason` | `TestVerifyCapAfterRestart` (adopted), `TestUnknownUsageOnlyHoldsCappedRuns`, `TestUsageView`, `TestUsageViewMonth`, `TestUsageViewStickDetach`, `TestAdmit` |
| M1 | The budget could overshoot the cap: the counter holds headers | `MaxBytes = (remaining - (streams x 256 KiB + 1 MiB)) x 10 / 11`, 0 is `data_budget_reached` | `TestBudgetLeavesRoomForHeaders` (counter 1.07 x the engine's bytes), `TestBudgetHandedToEngine`, `TestAdmit` |
| M2 | Metered detection too narrow | `SysLinks.Facts` gives `budget.Facts{Class, Metered}` (`Links.Class` became `Links.Facts`): own DEVTYPE wwan, Python's tether drivers (rndis_host, ipheth, qmi_wwan, cdc_mbim, huawei_cdc_ncm, cdc_eem), CDC drivers unless `device/../idVendor` is a dongle maker's (0bda 0b95 0424 2001 13b1 0fe6 17ef; `nmb/netd/interfaces.py@ad3758c:360-394`), other USB Ethernet drivers wired; a link without a device named ppp*, 3g-*, wwan* or of type 512 (ARPHRD_PPP) metered; `[isp] connection_type` read (speedconf's generated subset now has the `isp` section; fwa or satellite: metered; the by_type cap of the declared type uses every link's period bytes, the safe side) | `TestSysLinksFacts`, `TestMeteredLinksNeedADecision`, speedconf tests |
| M3 | `nmbd --speedtest` reported unreachable for a run that happened (2 s answer limit) | the three verbs have `AnswerTimeout` 15 s (`runner.Specs`, the same rows for server and client); speed.run still answers at once; the client asks speed.job once a second, asks again on a new connection after a silent answer (at most 5 in a row), and ends with `speedtest_no_end: job N not ended after S s` | `TestSpeedTestThroughTheDaemon`, `TestSpeedCancelThroughTheDaemon`, `TestVerbs` |
| m1 | e2e flake (link_missing once) | the test reads the box's route tables from a copy taken before the bed enters the partner's node: `/proc/self/net` is the leader thread's namespace | `TestScheduledRunEndToEnd` -count=10: 10 of 10 |
| m2 | rows whose engine never ran stored bytes 0 | bytes only from an engine that returned its own result; a panic or an error: NULL in the row, the counter's delta for the usage | `TestVerifyBytesOfRowsWithoutEngine` (adopted) |
| m3 | person and schedule shared the hourly cap-row throttle | the key holds the class | `TestVerifyPersonMeteredAfterScheduled` (adopted), `TestCapNoteKey` |
| m4 | a stop before the first server wrote no row | one aborted row | `TestStopBeforeTheFirstServer`, `TestVerifyStopCancelsWaiters` (adopted) |
| m5 | six uncaught plants | tests: `TestVerifyDefaultFirstDelay` (adopted), `TestCycleBound`, `TestCounterSampledWhileRunning`, `TestVerifyStopCancelsWaiters`, `TestVerifySpeedVerbsOnlyForRoot` (adopted), `TestCapNoteKey` | plants below |

Also adopted: `TestVerifyScheduleAfterClockStep`, `TestVerifyEngineSeesNoTwoAtOnce`. The seccomp reviewed entry stays as it is.

Round 2 plants (scratch worktree at c9c97c1, each reverted): every one caught: B1 view always trusted, B1 admission
ignoring an unknown window, B1 no restart of the memory window at a detach (caught after the test opened its store
as the period began), M1 no header factor, M2 ISP type not metered, ppp* not metered, dongle vendor not excluded,
type PPP not read, m2 bytes always written, m3 cap-note key without the class, m4 no row for an early stop,
FirstDelay 3 min, cycle bound x100, no 5 s samples, Stop sparing the waiters, verbs open to any component, answer
limit 0, the client giving up at the first silent answer.

Merged int/2 `eda4c64` (M-01) in `c9c97c1`: conflicts in the sandbox constants and tests (M-01's echo socket
rules and M-04a's getrusage rule both kept), cmd/nmbd's reviewed imports, daemonprobe's doc comment, docs/cli and
the guest steps (system:probe and system:speedtest both run, in that order); `zallow_linux_mips.go` regenerated
(unchanged).

Round 2 runs (2026-11-24, after the M-01 merge; PC loaded by other agents, load 2.5-13):

| Run | Result |
| :--- | :--- |
| `go test -p 1 ./...` | exit 0 |
| `go vet` amd64, arm64, arm, mips, mipsle, mips `-tags router` | exit 0 each |
| mips tests under qemu-mips-static (speed/..., netx, speedstore, sandbox, cmd/nmbd, speedconf) | ok; `internal/routerd`: `TestDaemonMeasures` (M-01's) fails in the whole-package run, 2 of 2, and the package passed the 10-minute default once only with `-timeout 40m`; int/2 `eda4c64` alone fails the same test the same way (whole package, `-timeout 40m`), and the test passes alone on both (3 of 3 each): M-01's, not this package's |
| netns `TestScheduledRunEndToEnd -count=10` | 10 of 10 |
| `tools/analyse.sh` | exit 0 |
| `tools/scan.sh tree` | exit 0 |
| `tools/router/build.sh --no-test` | exit 1, router:size only (stripped 5,046,463 B with M-01 and M-04a; xz 1,238,428 of 1,245,184; load-sum 5,037,152 of 5,046,272); seccomp-trace and -drift ok after the reviewed `?` line was dropped (the M-01 merge moved the layout: `seccompgen linked` asked for its deletion) |
| `tools/router/qemu-selftest.sh` | exit 0, 233 cases |
| malta guest 4 (`--daemon-steps --ram 64`, `NMB_QEMU_IPERF_PORT=25201`, ipk of 4e9f1aa) | `system:probe` ok (M-01, no route to the probe targets: 120 of 120 lost each). `system:speedtest` FAILED by its rule (an ok row): the jailed nmbd ran the person's download (2 streams, 3 s; engine 15,138,816 B, link counter 15,616,559 B, counted the counter's), and the row is `skipped_busy`/`cycle_deadline`, `duration_ms` 32,896 against the engine deadline of 28 s (3 s + 15 s + 10 s): the PC's server pushed 14.4 MB into `nc` in 3.14 s (iperf3.log) and the guest drains the forward's queue at about 4-5 Mbit/s. A queue of the test bed (on a line the receiver's window bounds what is in flight); not changed here. `system:respawn-counts` FAILED: run folder 184 -> 186 bytes after the kills, the pid went 1247 -> 10625 (five digits, in two files): the step's byte count carries the pid's width (runs 1 and 2 stayed at four digits). `system:rss` FAILED: VmRSS 7,028 kB over 6,144 kB (the rule left as it is). The rest ok (place failed once in guest run 3 on a `sed: unmatched '/'` in the postinst's user lines, ok on the rerun with the same ipk) |

Round 3 (e8a2eb1):

| Item | Change |
| :--- | :--- |
| B1 rest | `speedstore.Options.Synced` (routerd passes the daemon's `ClockSynced`, the source of the status's `clock_synced`; a state not known is not synced). Not synced: `UsageView` is `clock_unsynced`, both windows unknown, on the stick too. `memSince` is never a pre-sync wall time: the open notes the monotonic time; at the first synced clock memSince = that wall time less the monotonic time since the open. Tests: the checker's repro (open 2026-10-28 09:00, StepWall to 2026-11-24 12:00: both windows unknown, memSince 11:58:30 after 90 s), an open with the state not known then unsynced then synced (whole from the month's start), and the daemon's record (`TestSpeedUsageWaitsForTheClockSync`). Plants: ignoring Synced, and memSince = the sync's wall time, are each caught |
| M2-new | Every PPP unit is virtual in sysfs (`/sys/devices/virtual/net`, `DEVTYPE=ppp`, type 512, no `device` link, no tty or Ethernet parent shown), so netifd's name is the signal: `pppoe-*`, `pppoa-*` wired and not metered (M-05 3.1.2); `3g-*`, `wwan*` USB and metered; any other PPP unit (`ppp-<if>` of proto ppp, a pppd's `pppN`, an unnamed type 512) wired and metered. TestSysLinksFacts: pppoe-wan, pppoa-wan, 3g-wan, ppp0, ppp-wan, ppp7, a type-512 tun0 |
| minor | `TestSpeedTestRedialsAfterSilence`: the fake daemon ends every connection at each silent answer; with `cl = redial(cl, dial)` removed the client ends `speedtest_no_end` (caught) |

Runs: `go test -p 1 ./...` exit 1 in the gate run on `TestDaemonNotMeasuring` (M-01's): it fails 2 of 6 single runs on e3b819b too, a load flake, not this round's; the rerun of `go test -p 1 -count=1 ./...` alone exit 0; vet 6 of 6 exit 0; mips tests (with routerd, `-timeout 40m`) exit 0; netns e2e `-count=10` 10 of 10; qemu-selftest exit 0; build.sh exit 1 on router:size only (stripped 5,046,463; xz 1,239,488 of 1,245,184; load-sum 5,038,308 of 5,046,272); matrix 0; analyse 0; scan 0.
