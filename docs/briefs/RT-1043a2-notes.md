# RT-1043a2 notes (router follow-up of RT-1043a and RT-1043c)

| Item | Fix | Test (fails when planted) |
| :--- | :--- | :--- |
| init script chowned the target of a symlink planted at `/tmp/nmb` | `rundir_ready`: refuses a symlink (`[ -L ]`), a non-directory, or a folder not owned by `nmb`; a missing folder is made with `mkdir -m 0700` (no `-p`) and `chown -h`; `RUNDIR` used for the jail mount too | `user:init` plants `work/rundir-link -> work/victim`: start_service must fail with no `chown` and no instance; self-test `user-init-symlink-refused`, `user-init-symlink-followed-fails` (old three lines planted back: FAIL). Also run on the 22.03.7 rootfs busybox under qemu-mips-static |
| `TestParentDirsRelative` hung on a loop fault | goroutine + 5 s deadline, `t.Fatalf` names the cause | planted `d != "."` removed: FAIL after 5 s with the message |
| `applyProfile` dropped the router limit on an invalid `GOMAXPROCS`/`GOMEMLIMIT` | only a valid value (GOMAXPROCS > 0; GOMEMLIMIT `off` or N[B/KiB/MiB/GiB/TiB]) wins; otherwise the router value is set and a warning goes to stderr | `TestRouterProfile` (6 invalid cases); planted old `v == ""` test: FAIL |
| `qemu-init.fixture` could drift | removed; the self-test and the docs use `tools/router/files/etc/init.d/nmbd` | `user-init-matches` reads the package file |
| `user:init` passed a command line nmbd refuses | the recorded `command` arguments run against `--bin` (5 s timeout); exit 2 fails unless every argument is in `tools/router/qemu-user.xfail`, then `not run/expected: --daemon waits for RT-1043b`; a listed argument that nmbd accepts fails as stale | `user-init-xfail-daemon`, `user-init-refused-flag-fails` (empty list), `user-init-stale-xfail-fails`; entry removed: FAIL (also on the real rootfs with the mips nmbd) |
| gate had no QEMU runner self-test | `tools/gate.sh` runs `router/qemu-selftest.sh`; `analyse.sh shellcheck` already covered `tools/router/qemu*.sh`, now fails if they drop out of its list | gate summary row `script:router/qemu-selftest.sh` |

Note: the Go runtime itself refuses a malformed `GOMEMLIMIT` at start, before `main`; the GOMEMLIMIT branch protects
the code path and the tests, the GOMAXPROCS branch is the one a real router can hit.
