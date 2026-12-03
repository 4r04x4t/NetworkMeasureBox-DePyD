# Dependencies and licences

Every dependency of the native build, with its licence, origin, version and how it is used (work plan section 7
point 9, roadmap 6B.3A). The licence of the whole is MIT (owner, 2026-11-11; see `LICENSE` and
`docs/licensing/PROPOSAL.md`): nothing built into `nmbd` may be under GPL, LGPL or AGPL, and
MPL-2.0 (file-level copyleft) only after review; programs that are only run keep their own licence.

The table below is read by `tools/depcheck` (run by `tools/deps.sh` in every gate) and must stay one table with
exactly these columns. The gate fails when:

- a `go.mod` of the repository requires a module that has no `module` row with the same path and version, or a
  `module` row is in no `go.mod` (stale);
- a licence is not one of the SPDX ids `depcheck` knows, or a part `built in` to `nmbd` has a licence other than
  MIT, MIT-0 (owner, 2026-12-03), BSD-2-Clause, BSD-3-Clause, Apache-2.0, ISC, 0BSD or MPL-2.0 (anything else waits for the owner, question Q4
  of brief F-00);
- the licence file (`LICENSE`, `LICENSE.txt`, `LICENSE.md`, `LICENCE` or `COPYING`) of a module, gate tool or the
  toolchain is missing or its SHA-256 differs from the row (a changed licence text is noticed);
- the `toolchain` row differs from the `toolchain` line of any `go.mod`, or from the go command that runs;
- an installed gate tool is not the listed version or was not built with the listed toolchain;
- a built `nmbd` links a module that its row lists `test only` (`tools/build-matrix.sh`, through `depcheck nmbd`):
  such a row becomes `built in` in the same commit as the first product import (brief F-06, section 5).

`tools/prepare.sh` installs the gate tools from their rows; there is no second copy of their versions.

Columns: **Kind** is `toolchain`, `toolchain-part` (shipped inside the toolchain), `module` (in the require list
of a `go.mod`), `gate-tool` (installed by `tools/prepare.sh`) or `system` (a program of the development PC that the
gate runs). **Use** is `built in` (compiled into `nmbd`), `test only` (only in test binaries) or `build only` (runs
on the development PC; nothing of it reaches `nmbd`). **Licence file SHA-256** is `-` only for `system` and
`toolchain-part` rows, whose licence files are not checked by the gate (the gate prints a note for each). The
licence column carries SPDX ids only; no author names are copied from licence texts. Versions of `system` rows are
as found on the development PC on the date in **Checked**; the gate does not check them.

| Name | Kind | Module or package | Version | Licence (SPDX) | Origin | Use | Licence file SHA-256 | Added by | Checked |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Go toolchain and standard library | toolchain | `go` | `go1.27.4` | BSD-3-Clause | https://go.dev/dl/ | built in | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | F-00 | 2026-11-11 |
| Race detector runtime (ThreadSanitizer) | toolchain-part | `runtime/race` | `go1.27.4` | Apache-2.0 WITH LLVM-exception | https://github.com/llvm/llvm-project | test only | - | F-00 | 2026-11-11 |
| gosec rules | module | `github.com/securego/gosec/v2` | `v2.30.0` | Apache-2.0 | https://github.com/securego/gosec | build only | `2be0a81f30d2b73cb3b5182b969175245042158735fcc8af133929212c772e78` | F-00 | 2026-11-11 |
| Go analysis framework | module | `golang.org/x/tools` | `v0.52.0` | BSD-3-Clause | https://go.googlesource.com/tools | build only | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | F-00 | 2026-11-11 |
| Go module support | module | `golang.org/x/mod` | `v0.42.0` | BSD-3-Clause | https://go.googlesource.com/mod | build only | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | F-00 | 2026-11-11 |
| Go sync extras | module | `golang.org/x/sync` | `v0.24.0` | BSD-3-Clause | https://go.googlesource.com/sync | build only | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | F-00 | 2026-11-11 |
| Password strength estimator (used by a gosec rule) | module | `github.com/ccojocar/zxcvbn-go` | `v1.0.4` | MIT | https://github.com/ccojocar/zxcvbn-go | build only | `cf0492a938bfb94aeff5261fe47da430ae8742ae0363e11894f99f0bb6ddbdf5` | F-00 | 2026-11-11 |
| Go system calls (test bed namespaces and netlink; store folder lock) | module | `golang.org/x/sys` | `v0.50.0` | BSD-3-Clause | https://go.googlesource.com/sys | built in | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | F-06 | 2026-11-12 |
| SQLite driver (cgo-free, Wasm build translated to Go; brief C-02 4.1) | module | `github.com/ncruces/go-sqlite3` | `v0.38.2` | MIT | https://github.com/ncruces/go-sqlite3 | built in | `8929c89a593807bf0c042272adc7301376a661050876bd702ebdd36cd7c55d2b` | C-02 | 2026-12-03 |
| SQLite 3.54.1 translated to Go (needed by the driver) | module | `github.com/ncruces/go-sqlite3-wasm/v6` | `v6.7.35401` | MIT-0 | https://github.com/ncruces/go-sqlite3-wasm | built in | `13219037ddf63dbbcf174bf59525d602df7a2e30083f63be566715c858fcb19e` | C-02 | 2026-12-03 |
| DNS message codec (nmb-adblock only; brief N-12 3.5) | module | `github.com/miekg/dns` | `v1.1.73` | BSD-3-Clause | https://github.com/miekg/dns | built in | `f200ff9bad73385db2ed81e23ee2c1fe069eb5776e17fae4ee85ad0a9e1361a5` | N-12 | 2026-12-03 |
| Go network extras (needed by the DNS codec) | module | `golang.org/x/net` | `v0.57.0` | BSD-3-Clause | https://go.googlesource.com/net | built in | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | N-12 | 2026-12-03 |
| QR code encoder (nmb-wg only; brief N-13 3.4) | module | `github.com/skip2/go-qrcode` | `v0.0.0-20200617195104-da1b6568686e` | MIT | https://github.com/skip2/go-qrcode | built in | `4cdab772de606bdf53e174b2f5d6a2c398156380ca1f763122198cece531d02c` | N-13 | 2026-12-03 |
| Julian day conversion (needed by the driver) | module | `github.com/ncruces/julianday` | `v1.0.0` | MIT | https://github.com/ncruces/julianday | built in | `38ae43959daf953a393a585b2988672cb65a5a541aca0d0be5e72595a0a16883` | C-02 | 2026-12-03 |
| staticcheck | gate-tool | `honnef.co/go/tools/cmd/staticcheck` | `v0.8.2` | MIT | https://staticcheck.dev | build only | `f221780eca6d16dc9dce29ce46cd089ce1ca1178998b31ebbcc89ff822c6072b` | F-00 | 2026-11-11 |
| govulncheck | gate-tool | `golang.org/x/vuln/cmd/govulncheck` | `v1.9.0` | BSD-3-Clause | https://go.googlesource.com/vuln | build only | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` | F-00 | 2026-11-11 |
| gocyclo | gate-tool | `github.com/fzipp/gocyclo/cmd/gocyclo` | `v0.6.0` | BSD-3-Clause | https://github.com/fzipp/gocyclo | build only | `3fee689d85fe208d5e9a809fd8a2790e2012e054ff8961661792311b01924c91` | F-00 | 2026-11-11 |
| QEMU user-mode emulators (qemu-aarch64-static, qemu-arm-static) | system | qemu-user-static | 8.2.2 | GPL-2.0-only | https://www.qemu.org | test only | - | F-00 | 2026-11-11 |
| unshare (offline test runs) | system | util-linux | 2.39.3 | GPL-2.0-or-later | https://github.com/util-linux/util-linux | test only | - | F-00 | 2026-11-11 |
| ip (loopback inside the test namespace) | system | iproute2 | 6.1.0 | GPL-2.0-only | https://wiki.linuxfoundation.org/networking/iproute2 | test only | - | F-00 | 2026-11-11 |
| newuidmap, newgidmap (several uids in one namespace bed of run N) | system | uidmap | 4.13 | BSD-3-Clause | https://github.com/shadow-maint/shadow | test only | - | F-06 | 2026-11-12 |
| sh (a program that detaches inside a namespace bed) | system | dash | 0.5.12 | BSD-3-Clause | https://git.kernel.org/pub/scm/utils/dash/dash.git | test only | - | F-06 | 2026-11-13 |
| sleep (the detached program in a namespace bed) | system | coreutils | 9.4 | GPL-3.0-or-later | https://www.gnu.org/software/coreutils/ | test only | - | F-06 | 2026-11-13 |
| git (file lists, history scan) | system | git | 2.43.0 | GPL-2.0-only | https://git-scm.com | build only | - | F-00 | 2026-11-11 |
| C compiler (only for the race detector run) | system | gcc | 13.3.0 | GPL-3.0-or-later WITH GCC-exception-3.1 | https://gcc.gnu.org | test only | - | F-00 | 2026-11-11 |
| shellcheck (gate scripts) | system | shellcheck | 0.9.0 | GPL-3.0-only | https://www.shellcheck.net | build only | - | F-00 | 2026-11-11 |
| Time zone data (test run in another time zone) | system | tzdata | 2026e | LicenseRef-Public-Domain | https://www.iana.org/time-zones | test only | - | F-00 | 2026-11-11 |

Notes:

- The Go standard library and runtime are compiled into `nmbd`, so the toolchain row is `built in`.
- The gosec rules run through the 10-line driver `tools/gosecvet` (its own module, so its dependencies stay out of
  the product `go.mod`): the `gosec` command of v2.23.0 and later imports AI vendor SDKs whose build does not fit
  the development PC (brief F-00, section 3.3). The five `module` rows are that driver's `go.mod`; its `go.sum`
  pins them by hash. The module graph of gosec names further modules that provide no package to the driver;
  they are not built and not listed (`go mod tidy -diff` in `tools/deps.sh` keeps the require lists exact).
- staticcheck, govulncheck and gocyclo are installed with `go install <package>@<version>`, each with its own
  released dependency set; their dependencies are part of the tool and not listed separately.
- The product module `nmb` requires one module, `golang.org/x/sys` `v0.50.0` (the newest release on the Go proxy on
  2026-11-12, fetched with `go get` through the checksum database; its `LICENSE` is the Go project's BSD-3-Clause
  text, the same SHA-256 as the toolchain row). It is `test only`: the namespace tier of the test bed
  (`internal/testbed/nl`, `internal/testbed/netns`, part F-06b) needs `unix.Setns`, `unix.Unshare` and the
  netlink and tc constants, which the `syscall` package lacks (brief F-06, section 5). `nmbd` is still the standard
  library only, and `depcheck nmbd` checks that on every build. The row becomes `built in` in the commit of the
  first product import; a version change is one commit for product and test bed together, with `go mod tidy -diff`
  clean.
