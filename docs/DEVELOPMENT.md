# Development

How the native build is developed and checked. The plans it follows live in the Python repository
(`docs/NATIVE_WORK_PLAN.md`, `docs/DEPYTHONIZATION_ROADMAP.md`, `docs/ROUTER_PORTING_AND_DEPYTHONIZATION_PLAN.md`).

## Environment (recorded 2026-11-11, package F-00)

| What | Value |
| :--- | :--- |
| Development PC | Windows with WSL2, Ubuntu 24.04 inside (since 2026-11-10; Garuda Linux before), Linux 6.18 WSL2 kernel |
| Its limits | 4 threads, about 1.8 GB of RAM for WSL2 (3.9 GB in the PC), 1 GB swap; no root for the gate |
| Target box | Raspberry Pi 4 with Debian 13 (arm64); the box is not used by F-00 |
| Go launcher | the system `golang-go` 1.22.2 (Ubuntu package); it only starts the fixed toolchain |
| Go toolchain | `go1.27.4`, fixed by the `toolchain` line of `go.mod` (see below) |
| Gate tools | staticcheck v0.8.2, govulncheck v1.9.0, gocyclo v0.6.0, gosec v2.30.0 rules through `tools/gosecvet` |
| System programs | qemu-user-static 8.2.2, util-linux 2.39.3 (`unshare`), iproute2 6.1.0 (`ip`), git 2.43.0, gcc 13.3.0 (race detector only), shellcheck 0.9.0, tzdata 2026e |
| Namespace tier (F-06, recorded 2026-11-12) | uidmap 4.13 (the set-uid `newuidmap` and `newgidmap`); `/etc/subuid` and `/etc/subgid` give the developer's user one range of 65,536 subordinate ids; `unshare -rn` works for the plain user |

Every dependency, with its licence and how it is used, is in [`DEPENDENCIES.md`](DEPENDENCIES.md); the gate fails
when that list and the code disagree.

## The toolchain

`go.mod` says `go 1.27.0` and `toolchain go1.27.4` (the newest patched release on go.dev's release list on
2026-11-11; go1.27.4 includes security fixes). The gate scripts read the `toolchain` line and set `GOTOOLCHAIN`
to exactly that value (not `auto`), then refuse to run when `go env GOVERSION` differs. The launcher downloads the
toolchain once through the Go proxy, checked against the checksum database; with `GOTOOLCHAIN=local` the
system Go 1.22 refuses the module ("go.mod requires go >= 1.27.0"), so the old Go cannot build it by mistake.

The module path is `nmb` (no account or host name, Quality Bar point 8). Such a path cannot be fetched with
`go get` from the network; nothing outside imports this module (everything is `cmd/` or `internal/`).

The analysers are built with the fixed toolchain into
`${NMB_TOOLS_DIR:-~/.cache/nmb/gate-tools}/<toolchain>/<tool>@<version>/<tool>`, outside every repository and never
committed; their versions are read from `DEPENDENCIES.md` and nowhere else. Binaries in `~/go/bin` are not used:
they were built with Go 1.22 and cannot read code for a newer Go.

## Running the gate

```sh
tools/gate.sh            # the whole gate; exit 0 passed, 1 a step failed, 2 usage or environment error
```

It first measures clock jumps for 30 s (`tools/clockjump`, see "Clock jumps" below), then runs, always all of them
and in this order:

| Script | Does | Network |
| :--- | :--- | :--- |
| `tools/prepare.sh` | toolchain, module downloads and `go mod verify`, gate tools, the gosec driver | proxy and checksum database |
| `tools/deps.sh` | `go mod tidy -diff` of every `go.mod`; `tools/depcheck` against `DEPENDENCIES.md` | none (`GOPROXY=off`) |
| `tools/build-matrix.sh` | `CGO_ENABLED=0` builds for linux/amd64, arm64, arm v7, mips and mipsle (softfloat) into `dist/`; checks the build settings in each binary and that it links no module listed `test only` (`depcheck nmbd`); records the sizes | none |
| `tools/router/build.sh` | the TL-WR1043ND v1 router build (RT-1043a): `-tags router` dependency check, `linux/mips` softfloat build, size budget, every unit test under `qemu-mips-static`, the `.ipk`, the document check that no text tells to install the package on a running router (RT-1043a3); with `NMB_ROUTER_ROOTFS` also `nmbd --version` under `-L` that rootfs, the version order with its `opkg`, an offline install as the ImageBuilder does it, user creation and the uid/gid 372 refusals against a copy of its `passwd`/`group`/`shadow`, the `prerm` guard, `user:init` in its busybox, and the `usign` interop test | none |
| `tools/analyse.sh` | gofmt, go vet (amd64, arm64, arm, mips), staticcheck (amd64 and 32-bit arm), gosec, govulncheck (source and the built binaries), gocyclo over 15, `tools/cleancode`, `tools/hermeticcheck` (exit 0 required; its allowed places are printed in the log), shellcheck, the script rules, the list of `#nosec` annotations, the same checks for `tools/gosecvet` | govulncheck only (vuln.go.dev) |
| `tools/test.sh` | runs N-box, N and N-arm first, from the plain process (the namespace tier, below); then runs A to G in the offline namespace: amd64 with the race detector; amd64 without cgo, shuffled, in `Pacific/Chatham` (it also checks that every test that declares the netns tier at run time is in run N's list); arm64 and arm v7 test binaries under `qemu-aarch64-static` and `qemu-arm-static`, in UTC and shuffled in `Pacific/Chatham`; mips and mipsle test binaries compiled only | none (runs N-box, N, N-arm: each test's own namespaces; A-G: the offline namespace) |
| `tools/fuzz.sh` | every `Fuzz*` target for `NMB_FUZZTIME` | none (namespace) |
| `tools/register.sh` | the requirements register (F-02): `register:check` runs `docs/requirements/check.sh` against the Python repository in `NMB_SRC`, `register:test` runs `docs/requirements/check_test.sh` (the check passes the real register and fails each of its planted faults) | none (reads `NMB_SRC` with git) |
| `tools/scan.sh tree dist` | `tools/privscan` over every tracked and untracked (not ignored) file and over `dist/` | none |
| `tools/gate-selftest.sh` | plants one fault per check in a throw-away copy and requires the check to fail, and the clean copy to pass | none |

Each script can run alone and takes step names, for example `tools/analyse.sh gofmt cleancode`,
`tools/test.sh B`, `tools/build-matrix.sh linux-arm64`, `tools/register.sh check`, `tools/gate-selftest.sh root`. Results go to
`build/gate/<UTC time>-.../` (git-ignored): one log per step, `summary.tsv` (step, where it ran, exit code,
seconds), `sizes.tsv`, `tools.txt` (`go version -m` of every analyser), `environment.tsv` (with the clock-jump
line), and from run N `netns-tests.tsv` (the list it ran), `run-N.json` (the `go test -json` stream) and
`testbed.tsv` (one row per test: package, test, tier, result, reason, detail, feature, profile, image, accel,
kernel, simulated), from runs N-box and N-arm `run-N-box.json`, `testbed-box.tsv`, `run-N-arm.json`,
`testbed-arm.tsv` and the two ARM probes, and from run B `run-B.json` and `netns-declared.tsv`. At the end
`tools/gate.sh` prints the tests that did not run in any of runs N-box, N and N-arm, with their tier,
reason and profile and the requirement and fault ids the briefs name with each of them: those ids are left without
proof by this gate (work plan 2.4), and a test that did not run is never counted as passed.

Knobs (each one checked; a bad value stops the gate with exit 2):

| Variable | Default | Meaning |
| :--- | :--- | :--- |
| `NMB_GATE_JOBS` | 2 | parallel Go builds and fuzz workers, 1 to 4 (memory: about 1.8 GB in WSL2) |
| `NMB_FUZZTIME` | 30s | time per fuzz target, for example `30s` or `2m` |
| `NMB_TOOLS_DIR` | `~/.cache/nmb/gate-tools` | where the gate tools are installed; absolute, outside the repository |
| `NMB_SRC` | `~/src/NetworkMeasureBox` | the Python repository the register is checked against (`tools/register.sh`); absolute, outside this repository; read only, at the register's source commit `ad3758c` |
| `NMB_PRIVATE_VALUES` | not set | a file of the owner's own values (names, addresses, keys) that must appear nowhere; outside the repository, never committed; its values are never printed |
| `NMB_ROUTER_ROOTFS` | not set | the root file system of the OpenWrt 22.03.7 sysupgrade image of the TL-WR1043ND v1, extracted read only outside the repository (squashfs at offset 0x22BE18, `unsquashfs`); must hold `lib/ld-musl-mips-sf.so.1`. When set, `tools/router/build.sh` runs `nmbd`, the image's `opkg` and its `usign` from it under `qemu-mips-static`; when not set those steps are reported as not run. Nothing of it is ever committed |

The test bed's variables are set by the gate itself, per run; a value from the caller's shell is dropped with a
note (`tools/lib.sh`, `nmb_testbed_knobs`), so a profile line cannot change what a run tests:

| Variable | Set by | Meaning |
| :--- | :--- | :--- |
| `NMB_TESTBED_TIERS` | the gate: `unit` for runs A-G and fuzzing, `netns` for runs N-box, N and N-arm; the root harness scripts (`tools/*-harness.sh`) `harness` | the tiers a test may run in (`tier.Need`); a comma list of `unit`, `netns`, `guest`, `harness`; unset means `unit`, a bad value fails the test. A `tier.Harness` test reads the script's values with `tier.Require(t, "NMB_...")`, which fails the test outside a harness run or when the value is unset; a test run by hand (`NMB_WIFI_LIVE`, `NMB_NL80211_LIVE`, `NMB_WRITE_TSV`) sets `NMB_TESTBED_TIERS=harness` too |
| `NMB_TESTBED_ON_BOX` | P-02's sandboxed test run on the box; the PC gate's run N-box | `1` or unset: box mode, only tests marked `tier.Feature("box")` run, and no link kind is made whose kernel module is not loaded; together with `NMB_TESTBED_ALLOW_MODULE_LOAD=1` the bed refuses to start |
| `NMB_TESTBED_ALLOW_MODULE_LOAD` | the PC gate's runs N and N-arm only | `1` or unset: the namespace tier may make link kinds whose modules the kernel then loads (see the side effect below) |
| `NMB_TESTBED_ARM_PROBES` | the PC gate's run N-arm only | a comma list of absolute paths of the ARM builds of `internal/testbed/netns/armprobe` (arm64, arm v7) that `TestArmBinaryInHostMadeNamespace` starts inside a node; unset, that test is not run (`knob-unset`) |
| `NMB_GATE_HOST_RUN` | the developer, for `tools/test.sh` on a host that must stay unchanged | `1` or unset: run N and N-box also accept `host-tool-missing` (no `/usr/bin/iperf3`, no `/dev/ppp` node, `NMB_OPENVPN_BIN` unset); every accepted not-run is printed as `ACCEPTED NOT-RUN` and counted. Unset (the full gate), `host-tool-missing` is a finding |
| `NMB_TESTBED_NETNS`, `NMB_TESTBED_NETNS_ROLE`, `NMB_TESTBED_ROLE`, `NMB_TESTBED_POINTS` | the test bed itself, for the processes it starts | markers between a test and its re-executed children; never set by hand (the bed's own checks refuse a marker without the namespaces it claims) |

The gate refuses to run as root (fault KF-0001), and refuses `GOSUMDB=off`, `GONOSUMDB`, `GONOSUMCHECK`,
`GOINSECURE`, `GOPRIVATE` and `GOFLAGS` with `-insecure`.

### What the step labels mean

- `PC amd64, own namespace per test (netns.Run), box mode: no module loading`: run N-box, the same tests as run N
  in box mode (`NMB_TESTBED_ON_BOX=1`, no module loading), before run N. Only `tier.Feature("box")` tests run;
  the step fails when no test passed (box mode that makes no bed proves nothing) and when the PC changed at all.
- `PC amd64 bed, arm64 and arm v7 probes under QEMU user mode (N-arm)`: run N-arm, below.
- `PC amd64, own namespace per test (netns.Run)`: run N. It is started by the plain `tools/test.sh` process,
  before that process re-executes itself into the offline namespace, because the set-uid `newuidmap` that a
  test with several users needs is refused inside it. Each test of run N makes its own user, network and mount
  namespaces with only loopback and its own cables (`netns.Run`), so its isolation is the bed's own and is proved
  by the namespace tier's tests, not by the label. With no netns test declared the label ends in `skipped: no
  netns tests declared` and nothing runs.
- `offline`: the step ran in a new network namespace with only loopback, as the real user without capabilities
  (`unshare -rn`, then a second user namespace mapped back to the real user). `NOT OFFLINE` means the namespace
  could not be made and the step ran with the network; the gate says so and never hides it.
- `QEMU user mode`: the test binary ran under `qemu-aarch64-static` or `qemu-arm-static` on the PC, not on ARM
  hardware.
- `compile only`: the test binaries were built, not run (mips and mipsle).

Every test run has a fresh empty `HOME` and `TMPDIR`, no test cache (`-count=1`), and fails when the repository
changed during it, or when anything is left in its `HOME`, `TMPDIR` or `GOTMPDIR` afterwards (fault KF-0290; the
list is in the step's log). Inside a test binary `host.Main` (the whole `TestMain` of every test package under
`internal/` and `cmd/`, which `tools/hermeticcheck` requires) gives the binary private folders of its own and
fails it on leftovers too.

### The namespace tier (run N)

- Run N is `NMB_TESTBED_TIERS=netns NMB_TESTBED_ALLOW_MODULE_LOAD=1 GOPROXY=off GOFLAGS=-mod=readonly`
  `go test -json -count=1 -p $NMB_GATE_JOBS -run '<list>' <package>`, once per package, on amd64 only (brief F-06
  5.10 point 1); the list of each package is what `tools/hermeticcheck -list-tier netns` finds in the source. The
  stream goes through `tools/tierreport check`, which fails the run when a test ran without its `NMB-TIER netns`
  line, a listed test has no result, or a test did not run for a reason the run does not accept (`-allow-notrun`:
  run N accepts only `knob-unset`, run N-box only `not-a-box-test` and `module-not-loaded`, run N-arm none, and
  runs N and N-box also `host-tool-missing` with `NMB_GATE_HOST_RUN=1`; accepted ones are listed and counted; on
  this PC the tier has what it needs, so any other not-run is a fault of the code), and writes `testbed.tsv`. A
  test passes only when its bed printed that it ran the test's function, and a subtest that ended not run makes
  its test not run. `tools/tierreport` stands in for
  `tools/testbed-report` of `tools/guestrun` (part F-06c), which does not exist yet.
- A test with several users (`netns.Users`) needs the `uidmap` package (`newuidmap`, `newgidmap`) and one line
  for the user in `/etc/subuid` and in `/etc/subgid`; without them that test is reported as not run with the
  reason, never run with one user.
- The namespace tier also needs `/dev/shm` (each bed mounts a tmpfs of its own over it, inside its own mount
  namespace) and time namespaces with `/proc/<tid>/timens_offsets` (Linux 5.6 or later).
- **Side effect on the PC:** making links in a namespace loads their kernel modules on the host, and `dummy` then
  creates its default interface `dummy0` in the PC's own network namespace. It is down and carries nothing; the
  PC user cannot remove it, and it stays until WSL is restarted (once per boot of the WSL kernel). This is the
  only side effect the gate accepts (`nmb_host_check` in `tools/lib.sh`): runs N and N-arm compare the PC's
  interfaces and loaded modules before and after, accept only modules of the link kinds the tier makes (veth,
  bridge, netem, tun, nf_tables with reject, dummy, macvlan, 802.1Q, and what they need by `modules.dep`) and
  `dummy0`, and fail on any other change, an interface or module that went away included, and when the comparison
  itself cannot be made; run N-box accepts no change at all. The check sees the whole PC, so another agent's
  change during the run is blamed on the run too. On the measuring box the tier runs in box mode and loads
  nothing.
- Every process a bed starts ends with its test: the bed is the init of a PID namespace of its own, so a program
  that detaches inside it stays its child; whatever still runs when the bed ends normally is killed, and the test
  fails with the list; when the bed ends any other way (a crash, a test timeout, the test process killed) the
  kernel kills everything left in its PID namespace. The bed itself ends with the test process through its
  parent-death signal (SIGKILL); a Users bed sets that signal again after its second `execve`, which cleared it
  (the capabilities grew), and refuses to run when the process that released it no longer holds its release
  pipe (gate self-test `usersbedkilled`: a Users bed's test killed or timed out leaves nothing). After each of runs N-box, N and N-arm the gate looks for
  processes that still carry the run's token `NMB_GATE_BED_RUN` (set for the run's `go test`, inherited by every
  bed) and fails the run with their list after killing them by pid (`nmb_bed_leftovers`).
- Run N-arm (brief F-06 5.4.4, decision Q4): `tools/test.sh` builds `internal/testbed/netns/armprobe` for arm64 and
  arm v7 into the gate's folder and runs `TestArmBinaryInHostMadeNamespace` with `NMB_TESTBED_ARM_PROBES` set;
  the amd64 bed starts the probes inside a node and the kernel runs them under `qemu-aarch64-static` and
  `qemu-arm-static` through binfmt_misc. The handlers `qemu-aarch64` and `qemu-arm` must be enabled with the `F`
  flag (the interpreter is opened when it is registered, so it works inside the bed's mount namespace; this PC
  has `POF`); without them the step says "not run" with the reason (marked `not-run` in the summary, rc 0), and
  the test stays in the not-run table. The step fails unless the test passed.
- `tools/hermeticcheck` holds a netns test to its shape: `tier.Need` only as the first statement of a test
  function, with the test's `t`, `tier.Netns` or `tier.Unit` and `tier.Feature` or `tier.Guest` of string
  literals; then one `netns.Run` whose arguments are `t`, a function literal and the options `netns.Users(<integer
  literal>)`, `netns.Role(<string literal>, <function literal>)` and `netns.NoUnprivICMP()`. Go evaluates those
  arguments in the test process, which in run N is in the PC's own namespaces. Only the bed itself imports
  `internal/testbed/nl`, so no test makes a link past the builders' module check.

### Clock jumps

`tools/gate.sh` runs `tools/clockjump` once before everything else: it samples the wall and the monotonic clock
every 10 ms for 30 s of monotonic time from a fixed start and counts the samples where the two moved apart by more
than 0.5 s (fault KF-0415: the check documented for the Python version never ends). Its line `clock jumps in 30 s:
N` goes to `environment.tsv`; N > 0 (or a check that could not run) is a warning on the first line of the gate's
output, never a failure: the tests use the fake clock, and the number explains a flaky test that waits in real
time. `go run ./tools/clockjump` runs the same check alone.

### What the gate does not do

- It cannot shift the clock: Go binaries are static, so `LD_PRELOAD` tools do not apply; tests use the fake clock
  of `internal/testbed/clock` instead.
- Unprivileged ICMP is off inside the offline namespace of runs A-G; tests that need ping get fakes from F-06 or
  run in the namespace tier.
- The namespace tier (runs N-box, N, N-arm) runs without the race detector: brief F-06 5.10 point 1 fixes run N's
  command, and run A's race run skips the netns tests (they are not in the unit tier). F-06b's verifiers ran
  them once with `-race` by hand (no race reported).
- It does not run QEMU system guests (no package of F-00 needs one); later packages take the lock
  `~/nmb-work/qemu.lock` with `flock` and give a guest at most 512 MB.
- The history scan (`tools/scan.sh history`: every blob, commit message and author or committer name and address
  of all refs) runs before a push, not in every package gate. Commit addresses must be GitHub noreply addresses or
  be accepted in the private list with a line `identity-ok <address>`; a commit name must be the account name that
  its own noreply address already shows (`<id>+<name>@users.noreply.github.com`) or be accepted the same way
  (`identity-ok <name>`). A no-reply address of anyone else (a co-author line) is a hit unless
  `tools/privscan/allow.txt` names it exactly.

## Clean-code limits

`tools/cleancode` fails a function with more than 50 lines in its body, a file with more than 500 lines (Go and
shell) and nesting deeper than 3 levels (the function body is level 0; `if`, `for`, `switch`, `select`, a bare
block and a function literal open a level; `else if` and `case` do not). A longer function or file needs a
stated reason in a directive (`//nmb:allow-long <reason>`, `//nmb:allow-long-file <reason>`, or
`# nmb:allow-long-file <reason>` in a script's first five lines), and the gate lists every such exception. Nesting
has no exception. `gocyclo` fails a cyclomatic complexity above 15.

## Personal data

`tools/privscan` finds e-mail addresses outside the reserved domains, public IPv4 and IPv6 addresses outside the
documentation and private ranges (the shared range 100.64.0.0/10 counts as a hit), MAC addresses that are
universally administered, key- and token-like strings, developer home folders, and the values of the private
list. Tests and examples use reserved values only: 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24, 2001:db8::/32,
example.com, and MAC addresses starting with `02:00:00`. A value that must stay (for example a public resolver)
goes into `tools/privscan/allow.txt` with its reason, reviewed by the package's verifier.

What the scanner does not report, and its known limits:

- A systemd unit instance name such as `getty@tty1.service` is no address, for the unit types `service`, `socket`,
  `device`, `mount`, `automount`, `swap`, `path`, `timer`, `slice` and `scope`. `target` is not among them,
  because `.target` is a real top-level domain: a unit name like `<name>@<label>.target` in a document needs an
  exact allow entry. The residual: a person's address at a domain of one label plus one of the ten types is not
  found (none of them is a delegated top-level domain today; a test checks this against the public suffix list).
- A public IPv4 address glued to a following `.<digit>` (a sentence ending without a space before a number) looks
  like a version number and is not found. Inside a host name between letter labels (`app.<address>.nip.io`) it is
  found, and leading zeros are read as decimal padding, so a zero-padded public address is found too. Not found:
  an address after a host label that ends in a digit (`web2.<address>.nip.io`, `x-1.<address>.sslip.io`) or
  followed by `-<letters>` inside a label, because the digits join one longer dotted number.
- False hits that need an exact allow entry: a four-part version that looks like a public address, in a dotted
  file or package name (`<name>.<a.b.c.d>.<suffix>`, for example a release archive name) or after a letter or a
  dash (`v<a.b.c.d>-rc`, `kernel-<a.b.c.d>`). The allow entry names the exact value and why it is no address.
- Allow entries apply to every scan mode (tree, dist and history), also those whose reason says "history only".
