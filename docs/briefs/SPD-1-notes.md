# SPD-1 notes (implementer)

Notes to brief SPD-1, round 1 (65f7616) and round 2 (the independent check of 65f7616 failed with five
majors F1-F5 and minors F6-F9; the coordinator's decisions are applied as written).

## Size (R20)

go1.27.4, linux/mips GOMIPS=softfloat, `-tags router -trimpath -ldflags='-s -w'`, router:size and
router:mem of `tools/router/build.sh` (budget 4,784,128 B stripped, 1,245,184 B xz -9e).

| Build | Stripped | xz -9e | Stripped headroom |
| :--- | ---: | ---: | ---: |
| int/2 72a92d7 (before SPD-1) | 4,194,495 | 1,051,836 | 589,633 |
| round 1, 65f7616 (whole key table linked) | 4,718,783 | 1,132,248 | 65,345 |
| round 2 (generated key subset, F5) | 4,522,175 | 1,117,592 | 261,953 |

Round 2 against int/2: +327,680 B stripped (the stripped size moves in 64 KiB steps), +65,756 B xz (the xz figure moves by some hundred bytes with the stamped revision).
LOAD segments: writable 204,440 B (budget 262,144), sum 4,524,504 B (budget 5,046,272).

## Round 2

| Finding | Change | Tests |
| :--- | :--- | :--- |
| F1 ids after a failed rotation | the store keeps the next id (only grows); a ring switches to the next slot only after the row is written there | `TestVerifyIDReuseAfterFailedRotation` (adopted), `TestStickArrives` |
| F2 run tmpfs starved | without the stick rows (24 KiB of lines) and usage live in process memory only; nothing of the store is written to the run folder; the record says `results_lost_at_restart`, `usage_reset_at_boot` | `TestMemoryRingBoundedByBytes`, `TestSpeedLeavesTheRunFolderAlone` (the run folder's names with and without the store are the same; this replaces the adopted tmpfs test, whose case no longer exists: the store has no run-folder handle at all) |
| F3 clock step back | usage windows only move forward | `TestUsageClockSteps` (40-minute step back over a period start, a step of days, the day period), `TestUsageWindows` (unsynced to synced) |
| F4 listening | residual risk stated in the brief (R3), the allow list and the tests; CAP_NET_RAW removed (capabilities file: five empty sets; nothing in the code needs it: grep of the code and briefs, M-01's echo socket is datagram ICMP); `listening_sockets` in the record (nmbd's own LISTEN TCP and unconnected UDP sockets from `/proc/self/net`, at start and every minute) | `TestListeningSockets`, `TestCapabilitiesFile` (ipktool), qemu-selftest's jail rows (expectation 0) |
| F5 size | `internal/config/speedconf/keys_gen.go` (generator `internal/config/speedconf/gen`, renderer `internal/subsetgen`): only the speed keys' rows and the names of the three sections | `TestKeysGenIsCurrent`, `TestKeyRowsAreTheSchemas` |
| F6 stick | `/mnt`, `nmb-data`, `nmb` opened one through the other with O_NOFOLLOW; vfat by `fstatfs` (MSDOS_SUPER_MAGIC; `fstatfs64` allowed in the filter); rechecked before each write | `TestMountChecks`, `TestStickArrives` (a stick gone before a write) |
| F7 config cost | the file is opened by descriptor with the reading rules and parsed as a stream: a 1 MiB file allocates about 128 KiB in all | `TestReadCostAtTheLimit` |
| F8 trace | `daemonprobe --status --speed DIR`: settings read, Mount.Open, 30 appends with a ring rotation, usage on the stick, the results client; `jailprobe --net` dials over IPv6 too | `TestStatusRunWithSpeed`, router:seccomp-trace and -drift |
| F9 | (a) link names checked in `AddUsage` and `Usage.valid`; (b) skipped and failed rows need `reason_code`; (c) a failed name-server dial names the server dialled; (d) a page reads only the slots after `after_id` and stops at the limit, and the arrival of the stick reads the stick's rows once | `TestUsageMovesToStick`, `TestUsageWindows`, `TestPrepare`, `TestResolverNamesItsServer`, `TestRowsLimitClamp` |

## Not verified

- The empty capabilities sets under the real ujail of 22.03.7 (no guest was run): the guest expectation of
  `qemu-system.sh` is now `0000000000000000` in all five sets.
- vfat: the modes 0700 of the mount root and of files, and fchown to 372, on a real stick.
- Briefs RT-1043, RT-1043a3 (A3-R03) and RT-1043b still say "CAP_NET_RAW only"; they are other packages'.
