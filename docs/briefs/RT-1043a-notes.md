# RT-1043a notes: TL-WR1043ND v1 build and package (implementer)

Brief: `docs/briefs/RT-1043.md` (RT-1043a row of section 7, sections 3, 5-8). Image record:
`docs/images/tplink-tl-wr1043nd-v1.md`. Owner decisions: C11/musl ships later; the Go build for
`linux/mips` softfloat is the measuring probe; base OpenWrt 22.03.7.

## Files

| File | Does |
| :--- | :--- |
| `tools/router/build.sh` | the router build: deps check of the `router` tag, mips softfloat build, size budget, unit tests under `qemu-mips-static`, `--version` under `-L` the 22.03.7 rootfs, `.ipk`, offline `opkg install` with the image's own opkg, optional signing |
| `tools/router/ipktool/` | Go, standard library only: builds the `.ipk` without the OpenWrt SDK (ipkg-build layout: outer tar.gz with `debian-binary`, `control.tar.gz`, `data.tar.gz`; root-owned, fixed mtime, reproducible), the feed `Packages` stanza and the NMB manifest; signs and verifies in the usign format. It cannot make keys. |
| `tools/router/files/etc/init.d/nmbd` | procd init script: respawn, user/group `nmb`, `no_new_privs`, capabilities file, seccomp file, `procd_add_jail nmbd log requirejail` with read-only `/etc/passwd /etc/group /etc/TZ` and rw `/tmp/nmb`; `GOMAXPROCS=1 GOMEMLIMIT=5MiB GOGC=50` (brief 5.2) |
| `tools/router/files/etc/capabilities/nmbd.json` | only `CAP_NET_RAW` (brief 4.2; `CAP_NET_ADMIN` comes with the firewall/route parts, RT-1043e) |
| `tools/router/files/etc/seccomp/nmbd.json` | allow list, default `SCMP_ACT_KILL_PROCESS` |
| `tools/router/control/postinst`, `prerm` | OpenWrt `default_postinst`/`default_prerm`; the user comes from the control field `Require-User: nmb=372:nmb=372` (read by `add_group_and_user` in the image's `/lib/functions.sh`) |
| `tools/router/imagebuilder.sh` | ImageBuilder recipe: profile `tplink_tl-wr1043nd-v1`, LuCI/uhttpd/Lua removed, `kmod-wireguard wireguard-tools procd-ujail procd-seccomp nmbd` added. **Not run** (no ImageBuilder in the firmware set). |

The package files live under `tools/router/` because `packaging/` belongs to P-10/P-11; moving them is the
orchestrator's call.

## Signing (brief 4.2, work plan 7 point 6)

Two signatures, both ed25519 in the usign file format, so the router checks them with its own `usign`:

1. **NMB signature**: over `<ipk>.manifest` (`nmb-ipk-manifest 1`, file name, size, SHA-256 of the `.ipk`), file
   `<ipk>.manifest.sig`. Check on the router: `usign -V -m <manifest> -x <manifest>.sig -p <NMB public key>`, then the
   SHA-256 of the `.ipk` against the manifest.
2. **usign feed signature**: over `Packages`, file `Packages.sig` (what opkg checks with `option check_signature`).

`build.sh` signs only when the owner passes `--key SECRETKEY --pub PUBLICKEY` (and verifies right after); without
them the package is built unsigned and the run says so. Only passphrase-less usign keys are read (a protected key is
refused). No key was made or touched by this package: the tests derive throw-away keys from fixed seeds in memory
and in `t.TempDir()`. **Owner step:** make the NMB key on the owner's PC (`usign -G`), keep the secret key there, sign.

## Size budget

Set in `build.sh` from brief 3.2/5.2: **stripped <= 2,097,152 B, `xz -9e` <= 524,288 B** (the headless probe must stay
near the skeleton; the overlay is about 2.0 MB in all). Over either, `router:size` fails.

## Results (PC, 2026-11-18)

`NMB_GATE_JOBS=1 nice -n 10 tools/router/build.sh --rootfs ~/nmb-work/RT-1043a/rootfs`, `GOMAXPROCS=2`, exit **0**:

| Step | Where | Result |
| :--- | :--- | :--- |
| router:deps | PC | ok: no `net/http`, `crypto/tls`, `crypto/x509` in the router build |
| router:build | PC, cross | ok: `-tags=router`, `CGO_ENABLED=0`, `GOMIPS=softfloat`, `-trimpath`, no symbol table |
| router:size | PC | ok: **1,835,199 B stripped** (budget 2,097,152), **493,132 B xz -9e** (budget 524,288) |
| router:test | PC, `qemu-mips-static` user mode | ok, 1,065 s with `-p 1`: all 26 packages, including `tools/router/ipktool` (its usign interop test skips there: no rootfs variable inside the mips run) |
| router:rootfs | PC, `qemu-mips-static -L` 22.03.7 rootfs | ok: `arch: mips`, `gomips: softfloat` |
| router:ipk | PC | ok: `nmbd_0.0.0~git6c21c6fc4bc7_mips_24kc.ipk`, **671,126 B**, reproducible (fixed mtime from the commit); after the fix commit 671,193 B, xz of nmbd 493,668 B (the version string in the binary changed) |
| router:opkg | PC, the image's `opkg` under qemu, offline root | ok: installed, files and modes right, `Require-User` kept, status `installed` |
| router:sign | — | not run (no key passed); signing covered by the Go tests |

Go tests on the PC (amd64): `go test ./tools/router/...` ok, with `NMB_ROUTER_ROOTFS` set: `TestUsignInterop` **passes**: the
OpenWrt 22.03.7 `usign` (mips, under qemu) accepts a signature made by `ipktool` and refuses it for a changed file.

Gate: see the end of this file.

## Planted faults (each test failed once, then the code was restored)

| Check | Planted fault | Result |
| :--- | :--- | :--- |
| `TestBuildRefuses` | `checkDataPath` without the `path.Clean` test | FAIL (`dotdot path: accepted`) |
| `TestBuildRefuses` | `checkControlName` accepts any name | FAIL |
| `TestBuildReproducible` | tar mtime = `time.Now()` | FAIL |
| `TestSignVerify`, `TestCLI` | ed25519 check skipped | FAIL |
| `TestSignVerify` | key number check skipped | FAIL |
| `TestParseRefuses` | secret key checksum check skipped | FAIL |
| `TestCLI` | executable source files packed as 0644 | FAIL |
| `TestUsignInterop` | message changed after signing; real OpenWrt 22.03.7 `usign` under qemu | refused, as wanted (in the test itself) |
| qemu-mips test run | throw-away test assuming little-endian (`binary.NativeEndian`), scratchpad module | passes on amd64, **FAILS under `qemu-mips-static`** |
| `router:size` | xz budget lowered to 400,000 B | FAIL (`over the xz budget`) |
| `router:deps` | `net/http` imported by a `router`-tagged file in `cmd/nmbd` | FAIL (and `router:size` over the stripped budget) |
| `router:build` | `-ldflags='-s -w'` removed | FAIL (`binary has a symbol table`), `router:size` FAIL too |
| `router:opkg` | init script packed without the executable bit | FAIL |
| `router:build` | first run: `-ldflags` check on a `-trimpath` build (Go does not record ldflags then) | the step failed; replaced by a check that the binary has no symbol table (`go tool nm` says "no symbols") |

## What ran where

- PC (x86-64, WSL2), cross build `linux/mips` softfloat, `CGO_ENABLED=0`.
- PC, `qemu-mips-static` user mode (big-endian, soft float): every package's unit tests; `nmbd --version` with `-L`
  the OpenWrt 22.03.7 rootfs; the image's own `opkg` (offline root) and `usign`.
- The rootfs was extracted read-only from the 22.03.7 sysupgrade image (squashfs at 0x22BE18) into
  `~/nmb-work/RT-1043a/rootfs`, outside the repository; nothing of it is committed.
- **Never ran:** the real router (RT-1043f, owner step); the malta system-mode guest (RT-1043c); procd, ujail and the
  seccomp filter themselves (qemu-user does not run procd and does not apply seccomp; the allow list is from
  `qemu-mips-static -strace` of `nmbd --version` plus the Go runtime and socket calls the probe will need, **to be
  checked in RT-1043c**); the ImageBuilder recipe; the LuCI-free image size.

## Figures

- LuCI estimate (not an image build): the 25 LuCI/uhttpd/Lua packages of the 22.03.7 image hold 199 files,
  1,490,253 B unpacked, 363,784 B as one `xz -9e` stream: roughly what a LuCI-free squashfs saves. The real figure
  comes from the ImageBuilder run.
- The init script starts `nmbd --daemon`; the skeleton has no daemon mode yet (RT-1043b brings it with M-01), so the
  installed package would exit 2 and procd stops respawning after 5 tries. Not to be installed on a router before
  RT-1043b.

## Requests to the orchestrator (shared files)

1. `tools/gate.sh`: after `script build-matrix.sh`, add
   ```
   if [ -n "${NMB_ROUTER_ROOTFS:-}" ]; then
   	script router/build.sh --rootfs "$NMB_ROUTER_ROOTFS"
   else
   	script router/build.sh
   fi
   ```
   and change the closing note "mips and mipsle tests are compiled, not run" to "mips tests run under qemu-mips-static
   (tools/router/build.sh); mipsle tests are compiled, not run". The `script` helper calls `$NMB_ROOT/tools/$1`, so
   `router/build.sh` works as is. Cost: the qemu test run took about 14 min with `-p 1` on this PC beside other builds.
   `NMB_ROUTER_ROOTFS` is a new knob for `docs/DEVELOPMENT.md` (absolute path of the extracted 22.03.7 rootfs).
2. `tools/analyse.sh`: nothing to change; its `tools/*.sh` pathspec already takes in `tools/router/*.sh`
   (checked with `git ls-files`), and `go vet`/gosec/cleancode run on `./...`, so `tools/router/ipktool` is covered.
3. `go.mod`: no change (standard library only).
4. `packaging/`: move `tools/router/files` and `control` there when P-10/P-11 agree.

## Gate

`NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh`, once, on commit `8b39bed` (tree clean), result folder
`build/gate/20261118T181759Z-gate-265661`: **exit 1, 8 failed entries**:

| Entry | Cause | Fixed in the next commit |
| :--- | :--- | :--- |
| analyse:gosec | `ipktool`: G306 (WriteFile 0644), G304/G122 (WalkDir read), G703 (sign -out); tests: G304, G204/G702 (qemu exec), G301 | outputs 0600; the tree read through `os.Root`; `#nosec` with rule and reason for the tool's own arguments and the test-only exec; test dirs 0750 |
| analyse:gocyclo | `TestBuildLayout` 16 | split into `checkData`/`checkControl` |
| scan:dist | the gzip bytes of the `.ipk` in `dist/` matched the IPv6 pattern by chance | package outputs moved to `build/router-mips_24kc/` (git-ignored, not scanned); `nmbd` stays in `dist/` |
| scan:tree | `WORK_STATUS.md:110` (IPv4/IPv6 hits) | **not this package**: the line comes from main `6c21c6f`; for the orchestrator |
| selftest:clean | the clean copy fails on the same gosec findings | follows from gosec |
| script:analyse.sh, script:scan.sh, script:gate-selftest.sh | roll-ups of the above | |

Everything else passed: prepare, deps, the build matrix (5 targets; linux-mips 1,835,199 B), gofmt, vet, staticcheck,
govulncheck, cleancode, shellcheck, scriptrules, nosec, tests A-G (PC amd64, QEMU arm64, QEMU armv7, compile only),
all fuzz targets including the new `tools/router/ipktool.FuzzParse` (30 s), register, and every other self-test.
The gate itself does not call `tools/router/build.sh` yet (request 1).

After the fixes (not a second full gate): `tools/analyse.sh gosec gocyclo nosec cleancode shellcheck scriptrules` all
ok; `tools/scan.sh dist` ok; `go test ./tools/router/...` ok (with the rootfs: usign interop passes);
`tools/router/build.sh --rootfs ... --no-test` exit 0 (the 1,065 s qemu test run of the previous commit was not
repeated: the fix touched only `tools/router/` and its tests ran on amd64).

## Fix round 1 (review round 1: FAIL)

Main merged into the branch first (`a26167d`).

| Finding | Fix | Proof |
| :--- | :--- | :--- |
| B1: the router tag selected nothing | `cmd/nmbd/profile_router.go` (`//go:build router`): `GOMAXPROCS=1` and a 5 MiB `GOMEMLIMIT` unless the environment sets them (brief 5.2); `profile_full.go` (`!router`): no change. `main` calls `applyProfile(os.Getenv, runtime.GOMAXPROCS, debug.SetMemoryLimit)`. `router:deps` now fails when the tag selects the same files of `cmd/nmbd`, when `profile_router.go` is missing, when the router build links any package the full build does not, or any forbidden package | `TestRouterProfile` (router tag) and `TestFullProfile`; planted: setProcs skipped, so TestRouterProfile FAILS; both profiles made tag-less, so router:deps FAILS ("selects no file"); a router file importing net/http, so router:deps FAILS |
| B1, still open | the dependency **sets** are equal today: the skeleton `nmbd` links no HTTP or TLS, so there is nothing to leave out yet. The check therefore needs router ⊆ full and a different file set, not a smaller package set. Once a full-only module (Web UI, engines) is wired with `//go:build !router`, the step prints what the tag leaves out | — |
| B2: router tests not in the gate | `tools/gate.sh` calls `router/build.sh` after build-matrix (with `--rootfs "$NMB_ROUTER_ROOTFS"` when set); closing note updated; `docs/DEVELOPMENT.md`: script row and `NMB_ROUTER_ROOTFS` knob | gate run below |
| B3: usign interop always skipped | `build.sh` exports `NMB_ROUTER_ROOTFS` (absolute) with `--rootfs` and unsets it otherwise; without it prints "TestUsignInterop not run: no --rootfs". The test now fails (no longer skips) when the rootfs is set but qemu-mips-static is missing | `TestUsignInterop` PASS inside the mips test binary under qemu-mips-static (nested qemu runs the image's usign) |
| passphrase/rounds and kdf checks | `TestSecretKeyRefusesKdf` | planted each, FAIL |
| Description and Depends newline | `TestBuildRefuses` rows | planted each, FAIL |
| 16 MiB file limit | `TestBuildRefuses` row "file over 16 MiB" | planted, FAIL |
| 4096-byte key file limit | `TestKeyFileLimit` (a 3.9 KB key parses, a 4.1 KB one is refused) | planted, FAIL |
| folder mode exactly 0755 | `checkData` checks the mode | planted 0775, FAIL |
| parentDirs on a relative path | loop also stops at "."; `TestParentDirsRelative` | planted the old loop: test timed out (30 s), FAIL |
| duplicate data paths | `Build` refuses a path given twice | planted, FAIL |

The `router:test` step runs outside the gate's network namespace (plain `go test -exec qemu-mips-static`); its tests
are hermetic, but the step label does not say "offline".

### Gate, fix round 1

`NMB_ROUTER_ROOTFS=~/nmb-work/RT-1043a/rootfs NMB_GATE_JOBS=1 nice -n 10 tools/gate.sh` on `fc26fab` (tree clean),
result folder `build/gate/20261118T225023Z-gate-655494`: **exit 0, 0 failed entries**. The router rows ran inside the gate: router:deps,
router:build, router:size, router:test (1,104 s under qemu-mips-static, the usign interop test included),
router:rootfs, router:ipk, router:opkg; router:sign not run (no key, owner step). scan:tree and scan:dist ok after
the merge of main and the move of the package outputs out of `dist/`.
