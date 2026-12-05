# tools/

The gate of the native build and its checkers. How to run them: [`docs/DEVELOPMENT.md`](../docs/DEVELOPMENT.md).

| File | Does |
| :--- | :--- |
| `gate.sh` | runs every step below and prints what ran where |
| `lib.sh` | common part of the scripts (sourced): refusals, toolchain, knobs, steps, offline and hermetic runs |
| `prepare.sh`, `deps.sh`, `build-matrix.sh`, `analyse.sh`, `test.sh`, `fuzz.sh`, `register.sh`, `scan.sh` | the single steps (`register.sh` runs the requirements register's `check.sh` and `check_test.sh`) |
| `gate-selftest.sh` | proves each check can fail, on throw-away copies |
| `cleancode/` | function, file and nesting limits (Go, standard library only) |
| `privscan/` | personal data and secrets scanner (Go, standard library only), with `allow.txt` |
| `depcheck/` | dependency and licence list checker (Go, standard library only); `depcheck nmbd` checks that a built `nmbd` links no module listed `test only` |
| `hermeticcheck/` | refuses tests and product code that depend on the machine (brief F-06 5.8); `-list-tier netns` gives run N its list |
| `clockjump/` | the 30 s clock-jump check `gate.sh` runs first (brief F-06 5.1.5) |
| `tierreport/` | run N's backstop and `testbed.tsv` (`check`), and the gate's table of tests that did not run (`notrun`); stands in for `testbed-report` of `tools/guestrun` (F-06c) |
| `gosecvet/` | its own module: runs the gosec rules through gosec's go/analysis entry point |
| `general/fullprobe/` | test helper of P-10a, never packaged: runs the full profile's daemon (as `internal/fulld` wires it) on folders below one root for some seconds, and the web password's client (`--web-password`, `--web-password-clear`); only a build with the tag `nmbprobe` has the daemon body. It installs the seccomp filter as `nmbd` does (on a real kernel the daemon runs under it; under QEMU user mode without it) and is the traced workload of the allow lists (P-10a-1) |
| `general/seccomp.sh` | `general:seccomp-trace`, `general:seccomp-drift` and `general:seccomp-enforce` for amd64, arm64 or arm (P-10a-1): the traced runs under QEMU user mode, `seccompgen -arch` check, runtime and justify, and the same workload on a real kernel with the filter on |
| `general/seccomp-workload.sh` | the workload those steps run: password set, daemon start, probe across a minute, an outage, the web page with a login, the clients, an iPerf3 test, a second start, password cleared; and (mode `direct`) the shipped `nmbd`: its foreground LibreSpeed run `--speedtest-direct` against `general/lsfake`, and root's clients `--status`, `--outages`, `--results` and `--web-password` that look the user `nmbd` up in a made-up `/etc/passwd` |
| `general/seccomp-gen.sh` | writes `internal/sandbox/zallow_linux_*.go` again from the committed text files (mips, amd64, arm64, arm) |
| `general/lsfake/` | test helper of P-10a-1, never packaged: a made-up LibreSpeed backend and server list over HTTPS and a name server for its two names, for the traced LibreSpeed run in a private namespace |
| `general/ping-range-cases.sh` | the cases of `packaging/nmbd-ping-range.sh` with made-up range files in a throw-away folder (P-10a) |
| `general/build.sh`, `general/deps.sh`, `general/full-deps.txt` | the guards of the general build (amd64, arm64, arm v7), as `router/build.sh` has them for the router: the reviewed package list of the full build, binaries without a build tag and statically linked, no unfiltered entry or helper text in `nmbd`, the tests that need the tag `nmbprobe` (PC and QEMU user mode), the ping range cases (P-10a). Not called by `gate.sh` yet |
