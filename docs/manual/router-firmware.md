# Router firmware: install first, then continue development

TP-Link TL-WR1043ND v1, OpenWrt 22.03.7 ath79. State of 2026-12-08: **development stopped and closed by the owner.**

**Final state (2026-12-08):** the owner's router was flashed back to official OpenWrt 22.03.7
(sysupgrade -n, SHA-256 `4f095632…`): no NMB on it any more. The router work lives on GitHub only:
branch `pkg/RTRELEASE` (all router work merged, plus a `--public-login` image mode: no SSH key,
root without password as stock OpenWrt). Its full `build.sh` was stopped before it finished:
**no release image was built or tested; the merged code never ran on a router.**

Next LLM: read [`docs/HANDOFF_NEXT_LLM.md`](../HANDOFF_NEXT_LLM.md) first.

## 1. What the last image (fc393e18) does

| Works | Partly | Removed / not in it |
| :--- | :--- | :--- |
| Ping probe, outages | LibreSpeed (download can stall: fix on `pkg/RTDONE`, not flashed) | Cloudflare, fast.com (CPU-bound ~8 Mbit/s) |
| iPerf3 client on schedule (32-45 Mbit/s) | | Router settings pages (Wi-Fi, WAN, LAN): `pkg/RTUI3`, not flashed |
| Web on 8080: dashboard, results, outages, settings | | Firmware update page, factory reset: `pkg/RTUI2`, not flashed |

The release `router-fc393e18` holds the signed `nmbd` package (`.ipk`, manifest, signature) and
`nmb.pub`. **No flashable image is published**: an image carries the SSH public key of whoever
built it, and it is the only way to log in (root has no password, failsafe takes only that key).

## 2. Install first

Needs: Linux PC (x86-64), Go (version in `go.mod`), `qemu-user-static`, the OpenWrt 22.03.7 ath79
ImageBuilder archive and its SHA-256, your own `~/.ssh/id_ed25519.pub`.

1. Read [`router-way-back.md`](router-way-back.md) fully. Back up every mtd partition (especially `art`).
2. Package: `tools/router/build.sh --rootfs DIR` (or use the release `.ipk` with `nmb.pub`).
3. Image:
   ```
   tools/router/imagebuilder.sh IB_DIR IPK_DIR --pub nmb.pub \
     --ib-archive ARCHIVE --ib-sha256 HEX --out ~/router-image --ssh-key ~/.ssh/id_ed25519.pub
   ```
   `--out` must be outside the repo. Check `LOGIN-TEST: passed`.
4. Flash, **standing next to the router**:
   - from OpenWrt: copy the `sysupgrade.bin`, `sysupgrade -T file` then `sysupgrade -n -v file`;
   - from TP-Link stock firmware: upload the `factory.bin` in the stock web page.
5. After ~3 min: `ssh root@ROUTER`, web `http://ROUTER:8080` (admin/admin, change forced).
   Set the iPerf3 server in settings. Lost web password: `nmbd --web-password` over ssh.

## 3. Continue development

| Branch | Content | State |
| :--- | :--- | :--- |
| `pkg/RTRELEASE` | int/5 + RTUI2 + RTUI3 + RTDONE merged, RTDONE fixes, `imagebuilder.sh --public-login` | pushed; build run 2 stopped, not tested on a router |
| `int/5` | integration, last flashed code (fc393e18) | pushed, gate green |
| `pkg/RTDONE` | LibreSpeed download stall fix, history page, busybox `nmb` CLI | pushed, build not finished |
| `pkg/RTUI2` | firmware update page, factory reset, one root helper `nmb-rcfg` | pushed, built, not flashed |
| `pkg/RTUI3` | Wi-Fi, guest, WAN, LAN, system pages | pushed, built (image 7e08f357), not flashed |

Next steps, in this order:
1. Start from `pkg/RTRELEASE` (merge already done); run `tools/router/build.sh` (2-7 h, run with `setsid`, not `nohup`).
2. **Test on the real router before each full build** (memory is ~25 MB: one Go process at a time;
   never start extra `nmbd --status` calls; use `nmb-speedtest` / the request file).
3. Build one final image, back up, flash, check: ping, iPerf3, LibreSpeed both ways.
4. Merge `int/5` to `main` through `tools/cleancode` (no new findings).

Known router limits: TLS ~8 Mbit/s (CPU), LibreSpeed max 2 streams, overlay ~1 MiB (PPPoE dropped).
Way back to stock OpenWrt: [`router-way-back.md`](router-way-back.md).
