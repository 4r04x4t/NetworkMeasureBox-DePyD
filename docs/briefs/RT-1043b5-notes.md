# Notes RT-1043b5: the nmbd package's own fw4 include

Implementer round of `docs/briefs/RT-1043b5.md` (written first, same branch) on `pkg/RT-1043b5` from int/2
`8c3c565`. Nothing ran on the router. Guest run: malta/be 22.03.7 initramfs (SHA-256 `47a80b28...ac33b7`, equal
to the release's `sha256sums`), `qemu-system.sh --daemon-steps --ram 64`, one guest under
`~/nmb-work/qemu.lock`; output and console log in `~/nmb-work/RT-1043b5/`.

## 1. What was made

| File | What |
| :--- | :--- |
| `tools/router/files/etc/nmbd/fw4-ports.nft` | the one rule (brief 3) |
| `tools/router/files/etc/uci-defaults/95-nmbd-fw4` | makes `firewall.nmbd_ports` exactly, writes only when it differs, reloads fw4 only when loaded |
| `tools/router/control/prerm` | live, not an upgrade: section removed after nmbd is stopped, reload when loaded |
| `tools/router/package-files.txt`, `build.sh` (`router:opkg` paths, new step `router:nmbd-fw`, `--rootfs`) | the two new files reviewed into the package |
| `tools/router/nmbd-fw-selftest.sh`, `nmbd-fw-cases.sh`, `fw-nmbd-stock.want` | B5-R2..R10 (31 cases) |
| `qemu-daemon.sh`, `qemu-system.sh`, `qemu-fakes/qemu-system-fake` | `system:fw` now `fw4 restart && nft list chain inet fw4 input \| grep -q nmbd-ports` |
| cherry-pick of `cdf589b` (RT-1043u3) | the one-line recipe case fix; `router:recipe` fails on int/2 `8c3c565` without it (seen on a clean worktree of the base) |

## 2. Requirement -> test

| Id | Test |
| :--- | :--- |
| B5-R1 | `router:probes`, `router:opkg` |
| B5-R2 | `install-section-{stock,image}`, `others-untouched-{stock,image}` |
| B5-R3 | `idempotent` (same inode and content, no reload) |
| B5-R4 | `repair` x4 (other chain, `enabled 0`, path gone, `table-append`) |
| B5-R5 | `reload-when-loaded`, `no-reload-at-boot-{stock,image}` |
| B5-R6 | `placed-*` x6 (once, chain input, after `lo`, before established and every zone jump), `render-*` (exit 0, no `[!]`), `render-image-one-line`, `fixture-is-the-image` (image fixture print = `fw-render.golden`) |
| B5-R7 | `netns-stock-nmbd` = `fw-nmbd-stock.want`: TCP 8080 open on br-lan from all 8 sources, closed on eth0.2, wlan0, mob0 from all 8; TCP 22 as the stock firewall has it (wlan0 and mob0 are in no zone there: open by policy, not this package's port). Plant `plant-no-include`: the stock print without it opens 8080 on wlan0 and mob0 (the matrix sees the include) |
| B5-R8 | `netns-image-nmbd` = `fw-netns.want`; `render-rules-image` (U-R11 and the other RT-1043u 6.2 rules on the inlined print: none broken) |
| B5-R9 | `netns-{image,stock}-guard-{first,last}`: the same matrices whatever the order of `nmb_lanssh` |
| B5-R10 | `prerm-upgrade`, `prerm-live`, `prerm-again`; `router:user` `prerm_guard` (offline root) |
| B5-R11 | malta guest `system:fw` (section 3); qemu-selftest `system-fw-step`, `system-fw-failure-seen`, `system-fw-include-missing-seen`, `system-fw-not-loaded-at-boot` |

## 3. What ran (2026-11-22, at `684341b`, package files equal to the guest's .ipk)

| Command | Result |
| :--- | :--- |
| `tools/router/nmbd-fw-selftest.sh --rootfs ~/nmb-work/RT-1043a/rootfs` | exit 0, 31 PASS (284 s inside `build.sh`) |
| `tools/router/build.sh --no-test --rootfs ...` | exit 0, all 20 steps (hotplug 3,900 s, nmbd-fw 284 s); stripped 4,194,495 B, xz 1,051,248 B (binary unchanged: no Go change) |
| `tools/router/build.sh --no-test` (before the cherry-pick) | exit 1: `router:docs` (a wording of this brief, fixed) and `router:recipe` `identity: wifi-sta`; the latter fails the same on a clean worktree of `8c3c565`, fixed by `cdf589b` |
| `tools/router/qemu-selftest.sh` | exit 0, 202 cases |
| malta guest `--daemon-steps --ram 64` (load 0.2 at start, 1.6 at the end) | exit 1. **`system:fw` ok**: `fw4 restart && nft list chain inet fw4 input \| grep -q nmbd-ports` gave `NMB-RC-fw-0` on the stock malta firewall after `system:place`. Every other step ok but `system:crashloop`: MemAvailable 10,616 -> 9,568 kB at its end (slack 512 kB); the next step read 10,560 kB a few seconds later (-56 kB), so the low figure was taken before the memory came back (RT-1043b4's rule, b4 notes 2 saw the same kind; not touched here, no rerun: the host was not loaded and the clock did not skew) |
| `tools/analyse.sh` | exit 1: cleancode (`uplink-cases.sh` 524 lines, `wifi-cases.sh` 1,025 lines) and scriptrules (`uplink-selftest.sh`, `wifi-fakes.sh`, `wifi-hook.sh` without the strict-mode line): all RT-1043u2 files of int/2, none touched here, fixed on `pkg/RT-1043u3` (`a21c452`); every other step ok |
| `tools/scan.sh tree` | exit 1: 4 MAC-looking literals in `wifi-cases.sh` (RT-1043u2's, fixed on `pkg/RT-1043u3`); none in a file of this package |

## 4. Open

- The port list is the defaults; a configured port is not followed (RT-1043e). A tunnel interface (N-18) will
  need its own allowance. A LAN bridge not named `br-lan` closes NMB's ports on the cable too (fails closed).
- The netns matrix probes TCP 8080 only (fw-netns.sh's ports); 80, 5201, 8443 and UDP are covered by the same
  rule line, checked by text (`placed-*`), not by a connection.
- Enforcement in the guest itself (a connection to the guest) is not tried: the guest has no network.
- `system:crashloop`'s MemAvailable rule reads too early (above); for RT-1043b4's owner.
