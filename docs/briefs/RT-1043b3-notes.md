# Notes RT-1043b3: guest proof of the router daemon

Implementer round of sub-package b3 of brief `docs/briefs/RT-1043b.md` (section 9, section 15 item 3,
B-R30..B-R44), on branch `pkg/RT-1043b3` from `dc9216f` (RT-1043b2 + RT-1043b2a). Nothing ran on the router;
`tools/gate.sh` was not run. Every guest run was the malta/be 22.03.7 initramfs
(`openwrt-22.03.7-malta-be-vmlinux-initramfs.elf`, SHA-256 `47a80b28...ac33b7`, equal to the signed
`sha256sums`) under `tools/router/qemu-system.sh`, `-m 64`, no network, one guest under
`~/nmb-work/qemu.lock`. Console logs and runner output of each run: `~/nmb-work/RT-1043b3/`.

## 1. What was written

| File | What |
| :--- | :--- |
| `tools/router/guest-steps.sh` (new) | the guest half: busybox ash, runs in the guest as root, observes and prints rows only (`NMB-K`, `NMB-S<n>`, `NMB-W`, `NMB-L`); no judgement |
| `tools/router/qemu-daemon.sh` (new) | the PC half, sourced by `qemu-system.sh`: one function per step of section 9, every rule applied to the rows |
| `tools/router/qemu-system.sh` | `--daemon-steps` and `--hour`; the guest half goes in as a second raw IDE disk (`index=1`, `/dev/sdb`, checked by SHA-256 in the guest: `system:gs`); `system:procd` looks again 50 s later (same PID 60 s after start); `NMB_QEMU_POLL` (self-test only); rules corrected by the first real run (section 3) |
| `tools/router/qemu-fakes/guest-steps-fake` (new), `qemu-system-fake` | the fake guest half (healthy rows, `FAKE_D=<fault>`), the second disk, Seccomp 2, the real shapes of `Groups`, the limits rows and the opkg status |
| `tools/router/qemu-selftest.sh` | 50 new cases (184 in all) |
| `tools/router/files/etc/init.d/nmbd`, `qemu-user.init.want` | `data="9437184 9437184"` (B-R33) |
| `docs/briefs/RT-1043.md`, `tools/router/build.sh` (`router:docs`) | row b corrected, the probe as its own row (B-R44) |

The PID is always taken from `/proc/<pid>/exe`. The order inside one guest is the one the counters need: start,
jail, limits, oom, fw, status (`starts: 1`), respawn (`starts: 8`, `unclean: 7`), stop, rss, writes, etc-ro,
etc-full, tmp-full, crashloop, ssh, boot-order, log, user-clash. `--hour` runs start .. status and then
`system:hour` only, in its own guest.

## 2. `data=` (B-R33)

`VmData` of the daemon after 5 minutes in the guest: **5,720 kB** (runs 1, 2 and 3 alike; VmRSS 5,180-5,184 kB,
`go_sys_kb` 5,515). Plus 50 %: 8,580 kB, rounded up to 1 MiB: **9 MiB = 9,437,184 B** (below the 12 MiB cap).
Set in the init script; `system:limits` checks the row `Max data size 9437184 9437184 bytes`; `user:init`'s
want-file has it. Seen in the guest (runs 2, 3, 4): the daemon runs under it, `system:rss` passes.

Found on the way: the limit is set by procd **before ujail runs**, so it bounds ujail too. ujail's own VmData is
1,081,344 B (kernel line in run 2: `mmap: ujail (9926): VmData 1081344 exceed data ulimit 65536`). A data limit
below about 1.1 MB stops ujail and nmbd never runs. 9 MiB is far from that. The device re-measures (RT-1043f).

## 3. Runner rules that were wrong and only a real guest showed (B-R42)

| Rule (from RT-1043a3/c2) | Real guest | Now |
| :--- | :--- | :--- |
| `Seccomp: 0` | `Seccomp: 2` on all 7 threads (nmbd's own filter) | 2; `FAKE_JAIL=seccomp` plants 0 |
| `Groups: 372` | `Groups: 372 372 ` (procd's setgroups lists the group twice, trailing space) | only 372, one or more times; `372 0` still fails |
| limits rows end in the unit | the kernel pads the Units column: `bytes     ` | trailing spaces allowed |
| opkg status `install ok installed` | `Status: install user installed` (opkg 22.03 marks a package named on its command line) | both accepted |

These four rules never ran against the real daemon before (the a3 guest steps ran on `jailprobe` or not at
all); each fake now prints the real shape.

## 4. Guest runs

| Run | Package (init script) | Mode | Result | Exit code |
| :--- | :--- | :--- | :--- | :--- |
| 0 | `dc9216f` build, no `data=` | `--daemon-steps` | stopped at `system:place` (the opkg rule, section 3) | 1 |
| 1 | the same | `--daemon-steps` | measuring run: jail/limits rules wrong (section 3); status, respawn, counts, stop, rss, writes, etc-ro, etc-full ok; **tmp-full filled `/tmp` and the guest kernel panicked** ("System is deadlocked on memory"); every later step void | 1 (runner edited during the run; output kept as evidence only) |
| 2 | `data=9437184` | `--daemon-steps` | all ok but crashloop (64 KiB limit stopped ujail, nothing to count) and fw | 1 |
| 3 | the same | `--daemon-steps` | all ok but fw and log (the rule took the runtime's stack lines of the crash loop for cut log lines; fixed, re-judged on the recorded console: ok) | 1 |
| 4 | the same | `--daemon-steps --hour` | all ok but fw; `system:hour` ok | 1 (fw only) |

`system:fw` fails in every run: the package ships no fw4 include (known since RT-1043c2 notes, point 3); it is
not a row of section 9.

## 5. Pre-flash table (brief RT-1043b section 9, B-R43)

G = run in the malta guest (run number); F = fake only. Figures are the guest's, not the device's.

| Step | Req | Evidence | Where |
| :--- | :--- | :--- | :--- |
| `system:daemon-start` | B-R30 | one PID 10 s after start, the same 60 s after; `Uid`/`Gid` 372, `Groups` 372 only, every capability set `0x2000`, `NoNewPrivs: 1`, `Seccomp: 2` on all 7 threads; parent `/sbin/ujail` | G 2, 3, 4 |
| `system:status` | B-R31 | `--status` twice: exit 0, `daemon: ok`, `sandbox: installed`, `gomaxprocs: 1`, `mem_limit_bytes: 5242880`, `starts: 1`, `uptime_s` 136 -> 151 (run 3) | G 1, 2, 3, 4 |
| `system:stop` | B-R31 | PID gone in 1 s; `component_stop` in logread; `run.json` `stop: clean`; after start `last_restart: clean` | G 1, 2, 3 |
| `system:respawn` | B-R31, A3-R22 | 7 kills, a new PID each time within 40 s; `starts: 8`, `unclean: 7`; run folder 5 entries / 184 bytes before and after | G 1, 2, 3 |
| `system:rss` | B-R32 | after 300 s: VmRSS 5,180 kB, VmData 5,720 kB, `go_sys_kb` 5,515, MemAvailable 8,992 kB (64 MiB guest); limit 6,144 kB | G 1, 2, 3 |
| `system:limits` | B-R33, A3-R24 | core 0, nofile 64, fsize 1048576, **data 9437184** | G 2, 3, 4 |
| `system:oom` | B-R33, A3-R25 | `oom_score_adj` 500 | G 1, 2, 3, 4 |
| `system:writes` | B-R34 | real minus control: only `/tmp/nmb/nmbd`, `run.json`, `starts.json`, `ctl.sock`; `/tmp/lock/procd_nmbd.lock` in both (rc.common) | G 1, 2, 3 |
| `system:etc-ro` | B-R35 | `mount -o remount,ro /` works on the initramfs root (U-B6: yes); `/etc` not writable; start, `--status` ok, stop: no process left | G 1, 2, 3 |
| `system:etc-full` | B-R35 | 64 KiB tmpfs on `/etc/nmb`, 0 kB free: the same | G 1, 2, 3 |
| `system:tmp-full` | B-R35 | **changed from the brief** (section 6.1): a full 64 KiB tmpfs on `/tmp/nmb` before start: start exit 0, 0 bytes added, one process, `--status` answers `degraded`, `run_write_failed`; `/tmp` filled under the running daemon as far as RAM allows (1,324 kB, keeping 8 MiB free): `--status` ok; the shell answers | G 2, 3 |
| `system:crashloop` | B-R36 | init copy with only the data value changed to 2 MiB: in 300 s 8 starts (30 s respawn), 293 log lines (about 37 per start: the runtime's `fatal error` and stack, then `jail: jail (...) exited with exit: 2`), MemAvailable 10,476 -> 10,432 kB, no file changed but rc.common's lock, console answers | G 3 (run 2: 64 KiB, ujail refused, not countable) |
| `system:ssh` | B-R37 | `SSH-2.0-dropbear` on 127.0.0.1:22 within 5 s with nmbd running, stopped, crash-looping, SIGSTOPped, binary removed (U-B7: dropbear listens on loopback, busybox `nc` exists) | G 2, 3 |
| `system:boot-order` | B-R37 | `S19dropbear`, `S20network`, `S99nmbd`; init script text: no loop, sleep, wait or network tool | G 2, 3; text rule PC |
| `system:log` | B-R38 | a 512-byte stdout line of a procd instance arrives whole in logread (U-B4: at least 512); every JSON line of nmbd in logread ends in `}` (56 lines kept by the ring, longest 237 bytes). **Masking of a planted secret on this path: not run** (section 6.2) | G 2 (length), G 3 (re-judged) |
| `system:hour` | B-R41 | 12 rounds of 5 min, one PID (1152) throughout, every `--status` exit 0; VmRSS 5,384 kB at 5 min, 5,556 kB at 60 min (+172; highest 5,584 at 30 min); limit +256 | G 4 |
| a3 steps on the real daemon | B-R42 | jail, limits, respawn, oom, user-clash (foreign uid 372: refused, no process) all on `nmbd --daemon` | G 2, 3 |
| fake self-test | B-R30..R41 | `qemu-selftest.sh`: 184 cases, every rule shown its planted fault (`FAKE_D=...`, 41 faults; `writes-etc` = "a marker written to /etc/nmb", `crash-file` = "a file per start", `FAKE_LIMITS=data` and `init-nodata` = "limit removed") | F (PC) |
| notes | B-R43 | this table | — |
| brief RT-1043 row b, a3 4.3 | B-R44 | row b now the daemon scope, the probe its own row (id for the orchestrator, B-1); 4.3 was corrected in b1; `router:docs` checks both texts (seen failing on the old row) | PC |

## 6. Deviations from the brief, and why

1. **`system:tmp-full`.** On OpenWrt `/tmp` is a tmpfs of half the RAM (27,344 kB of 54,692 kB here). Filled
   to its limit it takes RAM the system needs: in run 1 the guest kernel panicked with "System is deadlocked on
   memory" (the daemon was stopped at that moment). The step therefore fills a tmpfs of its own on the run root
   and fills `/tmp` only as far as MemAvailable less 8 MiB. **For the device** (32 MiB, about 9 MB available,
   `/tmp` about 12 MB): a full `/tmp` is a RAM exhaustion of the whole router whatever nmbd does; this is a
   question for RT-1043f / the owner, not a daemon fault.
2. **`system:log`, the planted secret.** No outside input reaches a daemon log line (the socket notices carry
   uid, verb and code, never a client's text), so the shipped binary cannot be made to log a planted secret
   without a test hook, and this round adds none. Masking stays proven by the unit tests of b1 only.
3. **`system:crashloop`, the limit.** "A data limit of a few pages" stops ujail, not the Go runtime (section 2);
   2 MiB is used.
4. **The crash loop's log lines** come from the Go runtime (stderr) and procd's ujail, about 37 per start;
   the rule allows 40 per start. With respawn every 30 s that is about 74 lines a minute into logd's RAM ring,
   which pushes the daemon's own lines out of it within minutes (run 3: 543 nmbd lines, 56 of them JSON).

## 7. Never ran

- Anything on the router; `tools/gate.sh`; `router:test` (the build was run with `--no-test`, twice, exit 0).
- The planted-secret part of `system:log` (6.2).
- Everything in brief section 9 "Cannot be tested off the router".
- `system:fw` passing (no include shipped).

## 8. Open, and text proposed for the orchestrator

- Q for the owner / RT-1043f: the full-`/tmp` RAM exhaustion (6.1).
- Q: is 40 log lines per crash-loop start the bound wanted (6.4)? The runtime's stack length decides it.
- Proposed `CHANGELOG.md` line: "RT-1043b3: guest proof of the router daemon in the malta guest (brief RT-1043b
  section 9); `data=9437184` in the init script from the measured VmData; four runner rules corrected by the
  first run against the real daemon."
- Proposed `WORK_STATUS.md` line: "RT-1043b3 implemented on `pkg/RT-1043b3`; guest runs 2-4 in the malta guest;
  pre-flash table in `docs/briefs/RT-1043b3-notes.md`; independent verify next."
