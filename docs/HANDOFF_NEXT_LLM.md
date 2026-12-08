# Handoff to the next programming LLM (router release)

Written 2026-12-08 by the previous assistant (Claude). Read this first, then
[`docs/manual/router-firmware.md`](manual/router-firmware.md) and [`docs/manual/router-way-back.md`](manual/router-way-back.md).

## My failure, plainly

**I did not finish the release build.** Run 2 of `tools/router/build.sh` on `pkg/RTRELEASE` was in progress.
When the owner told me to throw away the work area, I stopped it, then deleted the build caches,
the rootfs, the ImageBuilder files and the signing area, without first saying: "the image is not built yet;
stop anyway?". So:

- **No release image exists.** Nothing on `pkg/RTRELEASE` was ever built into an image or run on a router.
- The full build was never green on that branch. Run 1 was 21/23; its 2 failures were fixed
  (`782ae0c0`, `5bc01510`, `8b6102a8`, then `5fca0372`, `4d28f310`). Run 2 never completed.

Other failures of the router work are in the git history and the guide: 4 flashes, a router hang
by my own test, an out-of-memory kill caused by my own commands, testing on the real router too late.

## State you start from

| Item | Where | State |
| :--- | :--- | :--- |
| Code | branch `pkg/RTRELEASE` (`4d28f310`) | int/5 + RTUI2 + RTUI3 + RTDONE merged, `imagebuilder.sh --public-login` |
| Last image that ran on a router | int/5 `fc393e18` | ping, outages, iPerf3 ok; LibreSpeed partly |
| Owner's router (TL-WR1043ND v1) | owner's desk | **official OpenWrt 22.03.7**, no NMB, at 192.168.1.1 |
| Signed nmbd package of fc393e18 | GitHub release `router-fc393e18` | `.ipk`, manifest, signature, `nmb.pub` |
| Signing key, router flash backups (`art`!) | owner's offline copy (`wsl-rescue-20261208`) | not in the repo; ask the owner |

## What you need to do, in order

1. **Get the inputs back** (all were deleted from the build PC):
   - OpenWrt 22.03.7 ath79 ImageBuilder archive + its SHA-256 from downloads.openwrt.org; the `dl/` cache
     fills on the first online run.
   - A 22.03.7 rootfs for `--rootfs` (unpack the official sysupgrade, SHA-256 `4f095632…`).
   - The NMB signing key `nmb.sec`/`nmb.pub` from the owner. Without it, make a new pair and say so:
     packages of the old release then do not verify against the new key.
2. **Full build:** `git switch pkg/RTRELEASE`, then
   `setsid tools/router/build.sh --rootfs ROOTFS --key nmb.sec --pub nmb.pub`.
   Use `setsid`, **not `nohup`**: the HUP test cases fail under `nohup`. It takes 2-7 h. Do not edit files while it runs.
   Do not run two builds at once (they disturb each other's network tests).
   Rerun a step alone only if its failure is from the harness or load, and write down why.
3. **Image:** `tools/router/imagebuilder.sh IB_DIR IPK_DIR --pub nmb.pub --ib-archive A --ib-sha256 H --out DIR --public-login`
   (`--out` outside the repo, mode 0700).
4. **Private-element check of the image** (unpack the squashfs): no `authorized_keys`, empty host-key
   placeholders only, no owner email or SSH key, no home addresses (192.168.8.x). Then `tools/scan.sh tree`.
5. **Real-router test before any release**, only with the owner next to the router (no recovery below
   OpenWrt: no TFTP, no serial adapter). Back up everything first (`sysupgrade -b`, every mtd, especially `art`). Check:
   ping, iPerf3, LibreSpeed both ways, web on 8080, Wi-Fi/WAN/LAN pages, firmware update, factory reset.
6. **Publish only then:** a GitHub release with the image, `SHA256SUMS`, the measured results, and what does not work.
   Merge to `main` only through `tools/cleancode` (no new findings).

## Rules the owner gave (keep them)

- Ask before anything you cannot undo; **say clearly when something is not finished** before you stop or delete it.
- Report what the router **measures** in every status; no repeated "still running" messages.
- At most 2 agents. No Python fallback. No security risk left open; never publish keys, email or home addresses.
- Router limits: ~25 MB RAM (one Go process at a time, never extra `nmbd --status` calls), TLS ~8 Mbit/s,
  LibreSpeed max 2 streams, overlay ~1 MiB. Cloudflare and fast.com stay off the router (owner decision).
