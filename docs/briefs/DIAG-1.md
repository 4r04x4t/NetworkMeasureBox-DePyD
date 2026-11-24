# Brief DIAG-1: three malta-guest daemon-step failures on the merged router daemon

Package DIAG-1, queued by the orchestrator on 2026-11-24 after the M-01 checker's guest run at `5c37d3c` (output
`steps2.out`, console `work2/console.log` of that check) and the M-04a checker's memory split. Written by the
implementer (skill `nmb-native-implement`) on `pkg/DIAG-1` from int/2 `eda4c64` (M-01 ICMP probe, SPD-1 speed
foundation, M-09a iperf3 engine; nmbd runs with empty capability sets), before the code; section 6 is filled in by
the runs. Three items:

- **G1** right after `system:respawn` (7 kills) the first `system:stop` ended the PID within 2 s, but run.json had
  no `"stop":"clean"`, logread no `component_stop` and the next start counted unclean 8; a later stop of the same
  run was clean.
- **G2** `system:rss` VmRSS 6,452 kB against the step's 6,144 kB bound.
- **O6** `--status` call 1 sometimes answers `no_answer` right after `fw4 restart` or the 7 kills; call 2 a few
  seconds later is fine.

## 1. Facts read

| Fact | Source |
| :--- | :--- |
| procd sends SIGTERM to a jailed instance (ujail) and sets **no** timer of its own (`if (!in->has_jail) uloop_timeout_set(...)`); procd passes `-t term_timeout` (default 5) to ujail | procd `service/instance.c` `instance_stop` (866-879 at the 2023-06 tree), 291-302, 1623 |
| ujail forwards every signal but SIGCHLD/SIGPIPE/SIGSEGV/SIGSTOP/SIGKILL to the jailed process and, for SIGTERM, sets its own timer of `term_timeout` (5 s) after which it sends SIGKILL; it prints `jail: jail (<pid>) exited with exit: N` or `... with signal: N` on its stdout, which procd passes to the log | procd `jail/jail.c` `jail_handle_signal`, `jail_process_timeout_cb`, `jail_process_handler`; `jail/log.h` `INFO` |
| The init script sets no `term_timeout`: procd's default 5 s holds | `tools/router/files/etc/init.d/nmbd` |
| nmbd's stop (int/2 `eda4c64`): publish stopping, **`stopMeasure`** (engine up to `engineStopBound` = 1.7 s, recorder up to 0.3 s), **then** the clean run marker, then `closeServer` (0.5 s), `stopSpeed` (unbounded: `speedstore.Store.Close` takes the store's lock, which a write to the stick may hold), the stop line (0.5 s). Worst case 3.0 s plus `Close`, against the brief's 2 s (RT-1043b 3.1 point 6, B-R05) and the comment of `stop()` itself ("the marker is on its place before anything can hold the stop up") | `internal/routerd/routerd.go` `stop`, `measure.go` `stopMeasure`, `status.go` `closeServer`, `speed.go` `stopSpeed`, `speedstore/store.go` `Close` |
| The status client's bounds: 1 s to connect, 2 s for the answer; a client that gets no answer prints `daemon: unknown` / `reason: no_answer`, exit 1 (`{"known":false,"reason":"no_answer",...}` with `--json`) | `internal/routerd/statuscli.go`, `internal/ipc` |
| The malta guest's kernel has no `/proc/<pid>/smaps` (CONFIG_PROC_PAGE_MONITOR off): the binary's resident pages cannot be counted per mapping | repro guest, section 6 (`no smaps`) |
| On the malta initramfs `/usr/sbin/nmbd` (4,653,247 B, 4,545 kB) is on the root tmpfs: its mapped pages count in RssShmem. On the device the binary is on squashfs/overlay: RssFile, droppable | repro guest (`exe_fs tmpfs`); M-04a checker's split (RssAnon 2,068 kB, RssShmem 4,612 kB) |
| `system:status-hour` (RT-1043b6) judges RssAnon growth (`SH_GROWTH_KB` 2,304, `SH_FLAT_KB` 256) | `tools/router/qemu-shour.sh` |

## 2. Findings and causes

### G1: the unclean stop after the kills

The M-01 checker's console shows the sequence: call 1 of the counts step `no_answer` (the guest starved), call 2
16 s later ok (uptime 33 s, `probe_ticks_skipped` 4), then `stop`: `gone_s 2`, run.json without `stop`, no
`component_stop`, the next start `last_restart unknown`, `unclean 8`. The step printed neither ujail's exit line nor
the time the stop took, so the run alone cannot say how nmbd ended.

What the sources and the runs of section 6 show:

1. The marker is **not** written before the slow part: `stopMeasure` (up to 2.0 s) comes first. The design's own
   rule (comment of `stop()`, RT-1043b 3.1 point 6: "run marker rewritten ... all within 2 s") is broken by M-01's
   addition; nothing in the stop was budgeted as a whole (3.0 s worst case, more with `stopSpeed`).
2. procd does not kill: ujail kills 5 s after it forwarded SIGTERM. A stop that does not reach the marker within
   those 5 s (2 s of waits that run before it, plus whatever CPU the starved guest withholds from a GOMAXPROCS 1
   process) is killed before the marker and before the line: exactly the G1 picture.
3. The init script's `stop` itself takes 3.2 to 4.9 s on the guest before procd's SIGTERM is sent (section 6), so
   `gone_s` (counted from the return of the init script) does not show the time from SIGTERM.

**Cause (shown, section 6.1):** under starvation the stop does not reach the run marker within ujail's 5 s, and
**ujail kills nmbd with SIGKILL** (`jail: jail (<pid>) exited with signal: 9` in logread) before the marker and the
stop line. Neither procd nor `stopMeasure` alone is the cause: procd only sends SIGTERM, and with every send failing
(`enetunreach`) nothing is in flight; what fails is that the work placed before the marker (the record of the state
stopping with its details, the probe's stop and its last write) can take longer than the kill timer on a guest that
gets a fraction of the CPU. Reproduced on int/2 `eda4c64` by stalling the whole guest from the PC (SIGSTOP/SIGCONT
of QEMU, `drive3.sh`) while a stop runs: 3 of 12 stops unclean, each by signal 9; none without stalls (also none in
4 cycles of 7 kills and a stop without stalls, `g.sh`). With the fix: 0 of 12 unclean in the same experiment.

Fix (product): the run marker is the first thing the stop does, before even publishing `stopping` (the record's
details read the memory figures and take the speed store's lock); every later part runs in
what is left of one budget (`stopBudget` = `StopBound` 2 s less 200 ms for the exit): `closeServer` and the new
bounded `stopSpeed` (300 ms, on a goroutine of its own) first, then the probe (engine and recorder up to
`until - flushBound`), then the stop line in the rest, but never less than `stopLineFloor` (100 ms, inside the 200 ms kept for the exit). A part cut short is named in the stop line (`stop_cut`:
`probe`, `recorder`, `speed_store`). The step judged rightly and is not loosened; it now prints the evidence
(every log line of the stop, ujail's exit line, `stop_ms`, `gone_ms`, the run folder, the crash files).

Cost of the fix: a stop during an outage (requests in flight for up to 1.5 s) now gives the engine 1.3 s at most
instead of 1.7 s; when it is cut, the minute that was over is not written (only a stop within the first 1.6 s of a
minute has such a minute) and `stop_cut: probe` says so. Before, that stop could take 3 s and, starved, lose the
marker instead.

### G2: system:rss

VmRSS on the malta guest is RssAnon + RssFile + RssShmem, and RssShmem is the binary on the initramfs tmpfs. The
6,144 kB bound was set on the b3 daemon (5,180-5,236 kB VmRSS); every package since added code, so the binary's
share grew with it without any growth of the daemon's own memory. The bound measured the size of the binary.

Fix (step): `system:rss` judges the daemon's own memory, `own_kb` = RssAnon + the RssShmem that is not the
binary's. Without smaps the binary's share cannot be counted exactly; it is at most the binary's size, and only
when the binary is on a file system whose pages are Shmem (tmpfs, ramfs, rootfs). So `own_kb` = RssAnon +
RssShmem - min(RssShmem, size of the binary) there, and RssAnon + RssShmem elsewhere (the device). A Shmem beyond
the binary's size is the daemon's and counts. VmRSS, VmData, RssFile and go_sys_kb stay printed. Bound
`RSS_OWN_MAX_KB` from the measurement of section 6.2. `system:status-hour` judges the same `own_kb` (one
definition, in `qemu-daemon.sh`), with its RT-1043b6 growth rules unchanged.

### O6: status call 1 no_answer under starvation

The guest is starved at those points (fw4 restart, seven respawns with their ujail and Go runtime starts; the
probe counts skipped ticks there), and a GOMAXPROCS 1 daemon that gets no CPU for 2 s cannot answer inside the
client's answer bound. The client's bound is right for the device and is not changed.

Fix (step): every status call of the guest half is asked again when, and only when, it answered `no_answer`
alone (text: `daemon: unknown` and `reason: no_answer`; JSON: `"known":false` and `"reason":"no_answer"`; exit 1),
at most `ASK_TRIES` = 3 tries 5 s apart. Each try asked again is a row, and the PC half prints it (`call status1:
no_answer 1 times, then asked again ...`) and fails a call with more than `STATUS_TRIES` tries or without its tries
row. Any other answer (degraded, refused, stale, `ahead`) is judged as it came. A daemon that does not answer at
all is still `no_answer` after 3 tries (10 s) and fails as before.

### Addition (coordinator, 2026-11-24): four more guest-step problems from the M-04a guest runs

DIAG-1 merged `pkg/M-04a` (`e3b819b`, the speed runner and `system:speedtest`) to fix them on top of it
(`fa9d8f9`); the stop now also ends the speed runner within its share (`stop_cut: speed_runner`).

- **A1 `system:respawn-counts` and the PID's width.** run.json and starts.json both carry the PID; from 4 to 5
  digits the folder grows by 2 bytes (184 to 186 in DIAG-1 guest 3 and M-04a guest 4). The rule now wants the
  same entries and exactly the bytes of the first start plus 2 per PID digit gained (`f48fe51`, fake
  `pid-digits-ok`); any other growth still fails (`tree-grows`).
- **A2 the postinst's user lines (most important).** Cause, shown: OpenWrt's `/etc/uci-defaults/13_fix-group-user`
  runs `add_group_and_user` for every installed package with `Require-User` at first boot. The runner's
  `opkg install` came while the boot still ran (prompt `root@(none)`), so the postinst's `default_postinst` ran
  the same function at the same time: both found no `nmb` and both appended (`group_add`, `user_add` are
  `>>`), and `group_add_user` then built `sed -i "s/$grp/$grp$delim$2/g"` from a two-line `$grp`: `sed:
  unmatched '/'` (busybox; GNU sed: "unterminated `s' command"), the group without its member or with
  `nmbnmb`. Seen in M-04a guest run 3 and in DIAG-1 guests 4 and 5 (started at load below 1, so the install
  came earlier in the boot). Reproduced on the PC with the image's own `lib/functions.sh`: two runs at once
  wrote the nmb lines twice in most of 20 tries (`qemu-selftest-postinst.sh` `pi_stock_race`, run when
  `NMB_ROUTER_ROOTFS` names a rootfs). On a real router the race needs an install during the first boot
  (the image's own path runs the postinst offline in the ImageBuilder), but the stock function would break
  the nmb group the same way on any second writer.
  Fix: no `Require-User` in the control file (ipktool), so the stock code never touches nmb; the postinst
  writes the three lines itself with awk on plain field compares (`$1 == "nmb"`; no expression is built from
  the files' text), keeps the first nmb line and drops later ones, lists nmb as a member after the members
  already there (dropping the `nmbnmb` artifact), writes each file to a new file of its own name (`.$$`) that
  replaces the old one with its mode (passwd, group 0644, shadow 0600), and on a running system holds the
  stock locks `/var/lock/group` and `/var/lock/passwd` meanwhile (the stock writers hold them too). The lines
  are those the stock code wrote (router:user's `USER_LINES`). Cases: `qemu-selftest-postinst.sh` (fresh,
  again, the race's state repaired, `nmbnmb` repaired, 8 runs at once, text with `/`, `.`, `[`, `*` kept byte
  for byte, the uid clash refused); the int/2 postinst fails 6 of the 10.
- **A3 `system:speedtest`'s forward.** `nc` read the PC's iperf3 server as fast as it sent (14.4 MB in 3 s,
  M-04a's iperf3.log) into QEMU's forward, which the guest drains at 4-5 Mbit/s; the control connection waited
  behind it and the run overran the engine's 28 s deadline (`skipped_busy`/`cycle_deadline`). The forward is
  now `tools/router/qemufwd`, a relay built from the repo (standard library only) that QEMU's guestfwd runs
  per connection: it reads each side only as fast as a token bucket allows (`FWD_BPS` 1 Mbit/s per
  connection, 4 KiB chunks, a 16 KiB receive buffer on the PC's side), so the server's socket fills and TCP
  holds the server back. On the PC (iperf3 3.16, `-R -t 3 -P 2` through it): 512 KB received in 3.0 s
  (1.40 Mbit/s), the run done in 2.7 s. Unit tests with a fake clock (`TestCappedCopyKeepsTheRate` fails when
  the bucket does not wait). The step's rule (an ok row with a download rate) is unchanged.
- **A4 `TestDaemonMeasures` on mips under load.** The same class as FIX-emutime's: the test moved the fake clock
  by a whole tick in one step (see the test fixes below), which under emulation lets the loop's tick run before
  the engine has sent anything. Fixed by `probeTick`; the mips runs are in section 6.4.

### Round 2 (the independent check of `f16c394`: 1 blocker, 2 majors, 6 minors)

- **F1 (blocker) a full disk replaced passwd or shadow with a short copy.** busybox awk exits 0 when its writes
  fail, so `awk ... >copy || fail` never failed and the short copy was renamed over the file (the checker's
  `full.sh` on a 64 KiB tmpfs: shadow without its root line, rc 0). Now a copy replaces its file only when it is
  proven complete: the line count read back from it equals the old count less its nmb lines plus one, it has one
  nmb line, and every other line is the old one byte for byte and in order (a second awk reads both files);
  `sync` follows. Otherwise the copy is removed, the file is left, one message, exit 1. The self-test runs it on
  a filled 64 KiB tmpfs (user and mount namespace), with the group file present and absent, through an awk in
  front of the PC's that gives a failed write busybox's status 0; the postinst of `f16c394` fails both cases
  (`result rc 0 etc/shadow changed`), the new one leaves the three files intact with exit 1. Under the image's
  busybox (the checker's rootfs, chroot in a user namespace) the same: rc 1, originals intact, no copy left.
- **F2 (major) the copy of shadow was 0644 under the caller's umask.** The work runs in a subshell with
  `umask 077` and an EXIT trap that removes every copy; a copy is 0600 from its creation and gets the old file's
  owner and mode only after the check. Test: a `chmod` in front of the real one notes each copy's mode when it
  is called, under umask 000: `-rw-------` for all three.
- **F3 (major) the stop waited on the speed store's lock.** `publish(stopping)` read `Store.Facts` (and
  `UsageView`) under the store's lock, which `Append` and `AddUsage` hold across the write to the stick. The
  record now reads `Store.Snapshot`: a `TryLock`, and while the lock is held the last snapshot (none before the
  first: the members are left out). Every record, not only the stop's, so a tick does not wait on the stick
  either. Not changed: the store still holds its lock across the stick write (its callers are the runner's
  goroutine and the verb; the loop's `Check` once a minute also does, see Open). Tests: `TestStopWhileTheStickHangs`
  (the Stick function blocks inside `Append`, then SIGTERM: exit 0 inside the budget, `stop_cut speed_store`; the
  locked read hangs it), `TestSnapshotDoesNotWait`, `TestSnapshotNoneYet`.
- **F4** `TestStopWhileASpeedTestHangs`: a cancelled test whose last row waits on a hanging stick holds the
  runner's close for its StopWait; the stop names `speed_runner` (an unbounded `run.Close` gives `speed_store`
  instead); the store case of F3 hangs with an unbounded `st.Close`.
- **F5** `TestStoppingRecordAfterTheMarker`: the first record after the signal sees run.json clean; fails with the
  record published before the marker.
- **F6** a symlinked passwd, group or shadow is refused (exit 1, nothing replaced); each copy gets its file's own
  mode and owner (`ls -ln`, as busybox has no stat on every build).
- **F7** a missing passwd or group is an error; a missing shadow is allowed.
- **F8** a trailing CR is dropped from the nmb line read and written; every other line keeps its bytes.
- **F9** another passwd entry whose primary gid is 372 is refused.
- Not graded: `system:clock-again` before rss, hour and status-hour.

- **F10 (round 3, major) a copy cut inside its last line, the nmb line, passed the check.** With the nmb line last,
  a cut at the end of the only free page left the line count, the other lines and the one nmb line as expected;
  `/etc/passwd` then ended in `nmb:x:372:372:nmb` without a newline, and a later stock `user_add` glued the next
  user onto it (the checker's `full3.sh`). Now `in_full` also wants the copy to end in a newline and its nmb line
  to be byte for byte the one the first pass made (`entry ... line`, handed through the environment so awk reads
  no escapes in it). An nmb line that is cut or joined to another (wrong field count, an id or a member that is
  not of its form) is refused with exit 1 and left for the administrator: no safe repair is known. And all three
  copies are proven before any file is replaced, so a full disk now changes none of them (before, group could be
  replaced and passwd left). Cases `postinst-cut-nmb-line-passwd`, `-group` (64 KiB tmpfs, one page free, the nmb
  line across the page end) and `postinst-malformed-nmb-17-*`, `-50-*`; the postinst of `f31fc65` fails all six.
  In the checker's busybox chroot: `full3.sh` with CUT 5, 20 and 60 gives rc 1 and nothing changed; `cases.sh` as
  before.

Open: the store still holds its lock across a stick write (the runner and a verb wait).

## 3. Requirements and tests

| Id | Requirement | Test |
| :--- | :--- | :--- |
| DIAG1-R1 | The clean run marker is written before any part of the stop that waits or reads (record, probe, server, speed store, stop line) | `TestStopMarkerBeforeTheProbe` (fails with the old order: no clean marker while the clock stands still) |
| DIAG1-R2 | The stop's work keeps inside `stopBudget` whatever the probe does; each part gets the lesser of its bound and what is left; a cut part is named in the stop line | `TestStopMarkerBeforeTheProbe` (fails without the budget: `stop_cut` missing), `TestStopShares` |
| DIAG1-R3 | `stopSpeed` is bounded (the store's lock) | `TestStopShares` (`bounded` leaves a part that never ends after its share) |
| DIAG1-R4 | `system:rss` judges `own_kb` against `RSS_OWN_MAX_KB`; VmRSS printed only | self-test `daemon-rss-anon-seen`, `-rss-shmem-seen`, `-rss-flash-seen`, `-rss-nofs-seen`, `-rss-none-seen`, `-rss-high-seen`, `daemon-rss-vmrss-ok-passes` (VmRSS 6,452 kB passes) |
| DIAG1-R5 | `system:status-hour` judges the same `own_kb` | self-test `daemon-shour-shmem-seen` and the RT-1043b6 cases |
| DIAG1-R6 | A status call is asked again only on `no_answer`, at most 3 tries, each retry printed; more tries or no tries row fail | self-test `daemon-status-tries4-seen`, `-status-notries-seen`, `-counts-tries4-seen`, `-stop-tries4-seen`, `-probe-tries4-seen`, `-hour-tries4-seen`, `-shour-tries4-seen`; passes: `-status-retry-ok`, `-counts-retry-ok`, `-stop-retry-ok`, `-probe-retry-ok`, `-hour-retry-ok`, `-shour-retry-ok` |
| DIAG1-R7 | `system:stop` prints the stop's evidence (log lines, ujail's exit, times, folder, crash files) | the guest runs of section 6 |
| DIAG1-R8 | `system:respawn-counts` is independent of the PID's width | self-test `daemon-pid-digits-ok-passes`, `daemon-tree-grows-seen` |
| DIAG1-R9 | The postinst writes exactly one line of nmb in passwd, group (member nmb) and shadow, whatever runs at once and whatever the files hold; no expression from data | `qemu-selftest-postinst.sh` cases `postinst-*` |
| DIAG1-R11 | The status record (also the stop's) never waits on the speed store's lock | `TestStopWhileTheStickHangs`, `TestSnapshotDoesNotWait`, `TestSnapshotNoneYet` |
| DIAG1-R12 | Files are replaced only when all copies are proven complete (newline at the end, the nmb line exactly the one made); a cut or joined nmb line refused; copies 0600 from creation, removed on every exit; symlinks, missing passwd or group, another user of primary gid 372 refused; CR kept except in the nmb line; mode and owner kept | `postinst-full-disk-group-present`, `-absent`, `postinst-cut-nmb-line-*`, `postinst-malformed-nmb-*`, `postinst-temp-mode`, `-symlink-*`, `-mode-kept`, `-group-missing`, `-passwd-missing`, `-shadow-missing-ok`, `-crlf-*`, `-primary-gid-*` |
| DIAG1-R10 | The guest's forward caps each connection | `tools/router/qemufwd` tests; self-test `daemon-iperf-nic` (the relay on the guestfwd line) |

Test fixes in the same package (needed for `go test` of it on a loaded PC, both also failing on int/2 `eda4c64`:
`TestDaemonMeasures` 1 of 6 and `TestDaemonNotMeasuring` 1 of 15 runs): the bed moved the fake clock by a whole tick
in one step, so the loop's tick could run before the engine had sent anything (the probe looked stalled), or read
the record once before its renewal. `probeTick` moves the clock in 10 ms steps with the engine's replies;
`checkNoRowWithoutSamples` waits for the renewed record; `stopProbe` moves the clock only while the stop waits on
it (with the stop's budget, steps the daemon never saw ate the stop line's share). 20 of 20 runs pass after.

### Open after the addition

- (closed by the merge of int/2 `75abef2`: budget 5,570,560, the build is green) `tools/router/build.sh --no-test` failed `router:size` only: nmbd with M-04a is 5,046,463 B stripped against the
  budget of 4,784,128 B (M-04a's notes record the same figure; DIAG-1's own changes do not change it). The
  budget is raised only with a new measurement (build.sh); left to M-04a and the owner. Before the merge
  (`d796982`'s parent line, DIAG-1 alone on int/2) the build passed whole.
- `linked_refused_linux_mips.txt`'s reviewed `?` line of the runtime's Syscall6 follows the program's layout:
  it was needed after the merge and not after the dead `stopRunner` went; it is not in the file now.
- Twice `router:seccomp-trace` failed with "daemonprobe --probe: no setsockopt in its trace" while another build
  ran at the same time: the trace line glued to another thread's line, fixed on int/2 by `75abef2` (merged).
- The PC's wall clock steps: one self-test run saw bash's SECONDS go back 11 s (the host's time sync), so
  `system:clock` measures the PC's time with /proc/uptime. Whether such steps also drive the guests' clock was
  not shown.
- The guests' clock: two runaway boots in 15 (now failed early by `system:clock`) and a slow clock under load
  (handled by the long steps' waits and `--timeout 900`). The cause in QEMU or the host was not found.

## 4. Decisions

- D1 The product is fixed for G1 (the order and the budget); the step is not loosened: its rules (gone within 3 s,
  `component_stop`, run.json clean, last_restart clean) are the brief's and judged rightly.
- D2 No `term_timeout` in the init script: ujail's 5 s is well above the budgeted 2 s.
- D3 The retry is in the guest half only (the guest runner), keyed on the `no_answer` answer alone, bounded and
  printed; the client's 2 s bound stays the device's.
- D4 The binary's share of RssShmem is bounded by its size (no smaps on the guest kernel); the fs condition keeps
  the device's Shmem whole.

## 5. Out of scope

`system:hour` (`--hour`) still judges VmRSS growth (256 kB); it was not part of the failures. The device figures
(RT-1043f) are not taken here.

## 6. Runs

Scripts and consoles are kept in `~/nmb-work/DIAG-1/repro/` (`g.sh`, `g3.sh` guest halves; `drive.sh`, `drive3.sh`
PC drivers), the daemon-step guests in `~/nmb-work/DIAG-1/guest<n>-steps.out` and `guest<n>/console.log`. All guests:
malta/be 22.03.7 initramfs (`47a80b28...ac33b7`), 64 MiB, under `~/nmb-work/qemu.lock`, nice, started at load below 5.

### 6.1 G1

| Run | Build | What | Result |
| :--- | :--- | :--- | :--- |
| `w1` | int/2 `eda4c64` | 4 cycles: 7 kills (each a respawn), two status calls, a stop with capture, 40 s, a plain stop | 8 of 8 stops clean; the init script's `stop` takes 2.9-4.9 s before procd's SIGTERM, nmbd's own stop 0.1-0.4 s (run.json `stopped_ts` to the `component_stop` line); ujail's exit line `exited with exit: 0` each time |
| `w3old` | int/2 `eda4c64` | 3 rounds of 4 stops; during the stop the PC stalls QEMU: L0 none, L1 1 s stopped / 1 s running, L2 2 s / 0.5 s, L3 3 s / 0.3 s | **3 of 12 unclean** (L1-r1, L3-r1, L3-r3): each `jail: jail (<pid>) exited with signal: 9`, no `component_stop`, run.json without `stop`, the next start `last_restart unknown`, `unclean` +1. L0: 3 of 3 clean |
| `w3new` | DIAG-1 | the same | **0 of 12 unclean**; 2 stops (L3-r1, L3-r2) still killed by ujail (signal 9) and 1 more (L3-r3) without the stop line: the marker was written each time (`last_restart clean`). L0-L2: 9 of 9 clean with the stop line |

Residual: at 10 % of the CPU (L3) nmbd can still be alive 5 s after SIGTERM although its own work is bounded at
1.8 s; the stop line is then lost (the run is still counted clean). Where that time goes (signal delivery or the
Go runtime's exit on a stalled guest) was not measured.

### 6.2 G2: fresh memory figures (int/2 `eda4c64`, `w1`)

| When | VmRSS | RssAnon | RssFile | RssShmem | binary | own_kb |
| :--- | ---: | ---: | ---: | ---: | :--- | ---: |
| 60 s after start | 5,704 kB | 1,288 kB | 4 kB | 4,412 kB | 4,545 kB on tmpfs | 1,288 kB |
| 300 s more (after 9 stops and starts) | 6,384 kB | 1,968 kB | 4 kB | 4,412 kB | 4,545 kB on tmpfs | 1,968 kB |

No `/proc/<pid>/smaps` on the guest kernel. The M-04a checker's split of its build: RssAnon 2,068 kB, RssShmem
4,612 kB. Bound: the highest (2,068 kB) plus 1,024 kB, rounded up to 256 kB: `RSS_OWN_MAX_KB` = 3,328 kB.

### 6.3 The daemon-step guests (DIAG-1 build)

`qemu-system.sh --daemon-steps --ram 64` with the package of the DIAG-1 tree (guest 1: `8ba50c3` less the stop
line's floor; guests 2 on: the final product code), `--bin` its nmbd, `--init` the package's init script.

| Guest | Result | Notes |
| :--- | :--- | :--- |
| 1 | 30 of 31 steps ok; `system:rss` FAILED | the step's own fault: its command (300 s, then the reads) ran past the runner's 300 s wait, the rows came after it gave up (console: RssAnon 1,968 kB, RssShmem 4,420 kB, own 1,968 kB). Fixed: `RSS_STEP_EXTRA_S` 60 s, as the crash loop has. `system:stop` after the kills: clean, `jail: jail (8397) exited with exit: 0`; no status call needed a retry |
| 2 | not valid | the guest's clock ran away (kernel time 21,823 s minutes after boot, RCU stall reports, probe minutes of 1 request): every status call `no_answer` after 3 tries, so `system:status` and `system:probe` FAILED (the retry hid nothing); stopped by its PID |
| 3 | 30 of 31 steps ok; `system:respawn-counts` FAILED | the step's own fault: the run folder 186 bytes against 184, the PID 4 digits at the first start and 5 after the kills (10672), in both run.json and starts.json. Fixed (`f48fe51`): the bytes of the first start plus 2 per PID digit gained. `system:rss`: own 2,000 kB (VmRSS 6,424 kB); `system:stop` clean |
| 4, 5 | `system:place` FAILED | the postinst race (A2): started at load below 1, the install came while the first boot's uci-defaults ran; two passwd lines and `nmb:x:372:nmbnmb` (4), `sed: unmatched '/'` and `nmb:x:372:` (5) |
| 6 | stopped | the addition came in |
| 7 | with the M-04a merge, the new postinst and the relay, `NMB_QEMU_IPERF_PORT`: `system:speedtest` **ok** (`down_bps` 2,056,846, stored, in `--results`); `system:rss` FAILED and, after it, `system:writes` and `system:crashloop` | the rss command ran past 300 + 60 s of the PC's time (the guest's clock ran slow on a loaded PC), so the runner sent the next command into it; console: RssAnon 2,128 kB, RssShmem 4,776 kB, the binary 4,929 kB, own 2,128 kB. Fixed: the step waits 240 s beyond, and never less than `--timeout` |
| 8 | not valid | the guest's clock ran away from the boot on (kernel time 539 s where the boot takes 10 s, 85,885 s later); `system:fw` and `system:status` FAILED; stopped. Since then `system:clock` (`b05c44e`) fails such a guest before any step |
| 9 | not run | the runner script was being edited when it started (syntax error) |
| 10 | `system:clock` ok (uptime 15 s after 22 s); `system:rss` FAILED as in 7 (the 300 s took more than 540 s); stopped | fixed in `d796982`: the long steps wait at least `--timeout`; the guests after it run with `--timeout 900` |
| **13** | **all 31 steps ok** | final tree (`d796982`; package of the M-04a merge with the new postinst), `NMB_QEMU_IPERF_PORT`, `--timeout 900`: `system:clock` 25 s after 13 s; `system:speedtest` ok, `down_bps` 1,986,947; respawn-counts `6 184` unchanged; stop clean in 2 s; own memory 2,264 kB; no status call needed a retry |
| **14** | **all 31 steps ok** | the same: speedtest `down_bps` 2,004,924; own memory 2,108 kB; stop clean in 2 s |
| **15** | **all 31 steps ok** | the same: speedtest `down_bps` 3,040,822; own memory 2,180 kB; stop clean in 2 s |

| **16** | **all 31 steps ok** | after the merge of int/2 `75abef2` (`486cf34`; budgets re-set, M-04a round 3): `NMB_QEMU_IPERF_PORT`, `--timeout 900` |

| 17 | 31 of 32 ok; `system:clock-again` FAILED | round 2 (`6aee770`): the new postinst placed the package (`system:place` ok); the second clock look reused the boot's mark and read nothing (fixed in `2095fb2`) |
| **18** | **all 32 steps ok** | round 2 at `2095fb2`, `NMB_QEMU_IPERF_PORT`, `--timeout 900`, load 2.2: clock 16 s after 17 s, again 622 s after 593 s; speedtest `down_bps` 1,998,905; stop clean in 2 s; own memory 2,140 kB |

### 6.4 The other runs of the addition

| Run | Result |
| :--- | :--- |
| stock race on the PC, the image's `lib/functions.sh`, 20 double runs | the nmb lines twice in most, GNU sed's "unterminated `s' command" (busybox: "unmatched '/'") |
| `qemu-selftest-postinst.sh` | 10 of 10 (12 of 12 with `NMB_ROUTER_ROOTFS`); the int/2 postinst fails 6 |
| iperf3 3.16 through `qemufwd` on the PC (`-R -t 3 -P 2`) | 512 KB in 3.0 s, 1.40 Mbit/s, done in 2.7 s (the server's 4.75 MB stay in its own socket) |
| `internal/routerd` on mips (qemu-mips-static), `-run 'TestDaemon|TestStop' -count 5` | PASS, 1 m 56 s |
| `internal/routerd` on mips, whole package, `-timeout 60m`, while a router build ran | PASS, 3 m 24 s |
| `build.sh --rootfs` (22.03.7 rootfs) | router:opkg (no Require-User), router:user (the postinst under the image's busybox: the three lines exact, refusals) ok |
