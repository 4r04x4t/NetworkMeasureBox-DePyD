# General build and TP-Link router: what each has (RTPARITY, 2026-12-06)

The general build (x86-64 PC, Raspberry Pi 4) is the feature list. The router is the TP-Link
TL-WR1043ND v1 with the NMB image (OpenWrt 22.03.7, one MIPS 24Kc core at 400 MHz, about 25 MB of RAM
with 2–6 MB free while `nmbd` runs, 8 MB flash). Owner's manual for the router:
[manual/router-tplink.md](manual/router-tplink.md).

Columns: **on router** = in the router's `nmbd` now; **can fit** = planned, fits the budgets below;
**cannot fit** = with the reason and the numbers.

Budgets (measured 2026-12-06, pkg/RTPARITY): `nmbd` for MIPS 5,963,967 B stripped (budget 6,029,312),
1,508,604 B xz -9e (budget 1,572,864, raised from 1,507,328 for LibreSpeed); sysupgrade image of the
last build 6,423,357 B of 8,192,000 (0x7d0000); overlay 1.4 MB free; RAM 2–6 MB free.
RTUI2 with RTUI3 (2026-12-08): the stripped file grows in 64 KiB steps (the read-only segment is
aligned to 0x10000). With both pages it is 6,029,503 B (int/5 without RTUI2: 5,963,967 B); memory.sh:
load-sum 6,037,412 B of 6,291,456 (int/5: 5,988,324), load-largest 3,245,084, writable 222,476;
xz -9e 1,549,956 B of 1,572,864. The stripped budget is raised one step to 6,094,848.

## Measuring

| Function (general) | Router | Why / numbers |
| :--- | :--- | :--- |
| Ping probe, minute summaries, outage detector | on router | same engine |
| iPerf3 speed test (manual + schedule) | on router | plain TCP |
| LibreSpeed | on router (since RTPARITY) | plain HTTP only: 8 bundled HTTP servers + owner's own; person-started tests only; own UDP DNS stub (Go's resolver would cost about 150 KB) |
| Server name and location (SRVLOC) | on router | stored with each row |
| Cloudflare speed test | removed | removed on the router: results not sufficient (owner decision 2026-12-08, RTFIX3): measured on the real router by hand, Cloudflare 8.0–8.8 Mbit/s over TLS (uclient-fetch, 25 MB, 22.7–24.9 s), plain HTTP 4.4–16.3 Mbit/s, CPU-bound on the 400 MHz 24Kc while the line does about 930 Mbit/s on the Pi; the HTTPS broker nmb-fetch went with it. `cloudflare`/`fastcom` in speedtest.mixed_engines are ignored on the router (log line `speed_engines_ignored` at start). The PC/Pi build keeps both engines |
| fast.com | removed | as Cloudflare |
| RTR (netztest.at) | cannot fit | HTTPS and a WebSocket-like protocol over TLS |
| Ookla | cannot fit | Ookla publishes no MIPS program |
| OONI | cannot fit | HTTPS, Tor/large probe lists; RAM |
| Traffic gate (wait for a quiet line), cron schedule | can fit | needs the general runner's gate (about 10–20 KB); not done yet |
| "limited by the box (CPU)" mark | can fit | small; not done yet (see throughput below) |
| Captive portal detection | can fit (passive) | plain HTTP probe; the router's uplink is wired, value low |
| UPnP WAN counters | can fit | plain HTTP/SOAP to the gateway; not done |
| Packet capture, traceroute page | cannot fit | RAM for buffers; traceroute exists as OpenWrt's busybox tool |

## Data, reports, exports

| Function (general) | Router | Why / numbers |
| :--- | :--- | :--- |
| SQLite database | cannot fit | RAM and flash; the router keeps month files (RAM or USB stick) |
| Results and outages pages, `--results`, `--outages` | on router | |
| CSV export of results / outages | can fit | small writer over the month files; not done yet |
| PDF/HTML dossier, charts, figures | cannot fit | RAM; the collector or a PC builds them from the uploaded data |
| LLM diagnostics bundle | can fit (passive, size-capped text) | not done yet |
| Upload to the log collector (nmb-collector) | cannot fit now | HTTPS needs `uclient-fetch` + TLS library in the image (about 250 KB flash); not in the image |

## Web UI (router pages are the general pages with only what the router serves, RTUI)

| General page | Router | Why |
| :--- | :--- | :--- |
| dashboard, speed, outages, settings | on router | |
| account (password) | on router (`--web-password`, forced change) | |
| engines, iperf, automation | partly (settings page) | iPerf3 + LibreSpeed settings (Cloudflare and fast.com switches dropped from RTUI2: owner 2026-12-08 removes both engines from the router build) |
| update (firmware), maint (factory reset) | on router (page System, RTUI2) | through the one root helper `nmb-rcfg` (its part `nmb-rcfg-fw`), signed images only (below) |
| telegram | cannot fit | HTTPS (see bot) |
| network, lanwan, devices, guestwifi (basic) | on router as one page `/router` (RTUI3, 2026-12-08) | Wi-Fi AP, guest Wi-Fi, WAN DHCP/static + NAT (PPPoE cannot fit: overlay 983,040 B < 1 MiB with ppp), LAN address + DHCP server + leases, host name, time zone, restart, log; through root's helper nmb-rcfg; 90 s roll back. Embedded page + 11 text bundles: about 17 KB of nmbd (budgets: below, RTUI2 with RTUI3). Not run on the real router yet |
| backup, components, system, storage, selftest, devlog, capture, traceroute, remote, mail, appearance, shellsw | cannot fit | each needs TLS, the database, or root actions the router's sandbox does not allow |

## Root actions of the web page: the one root helper nmb-rcfg (RTUI3, RTUI2)

`nmbd` runs as user nmb in ujail and can do no root action. Every root action of the page goes
through one allow-listed channel to one root helper, `/usr/libexec/nmb-rcfg` (procd service, root, no
jail, `/etc/init.d/nmb-rcfg`, START 97), with its parts `nmb-rcfg-areas` (router settings, RTUI3) and
`nmb-rcfg-fw` (firmware update and factory reset, RTUI2), both sourced, mode 0644. One spool, one init
script, one process. For packages that add actions:

- **Spool** `/tmp/nmb-rcfg` (root 0755, made new at each start): `req/` (nmb 0700), `wake` (FIFO
  root:nmb 0620), `out/` (root 0750, group nmb reads), `bak/` and `fw/` (root 0700), `fw.pipe` (nmb
  0600, only while an image is awaited).
- **Request**: `nmbd` (internal/rcfgspool `Client.Ask`; internal/sysop asks through it) writes
  `req/ID.tmp` (0600, O_EXCL, no link), renames it to `req/ID` and writes `ID` to `wake`. Lines `a=ACTION`
  then `name=value` (names `[a-z]`, values printable ASCII of at most 100 bytes). The helper takes only a
  regular file of at most 2 KiB, deletes it, splits each line at the first `=`, puts a value only into
  its fixed variable `f_NAME` (no eval), refuses an unknown action or field (rc 3) and checks each
  value again in the action. Answer: `out/ID` (KEY=VALUE lines) and then `out/ID.st` (`rc=N`: 0 done,
  1 a field refused, 2 busy or wrong state, 3 bad request, 4 failed), root's files `nmbd` only reads.
- **Allow list**: `rcfgspool.Actions` in Go and the `case` of `handle` in `nmb-rcfg`; the system
  actions also `verbFields` in `internal/sysop`. Today: `show wifi guest wan lan system confirm reboot`
  (RTUI3) and `fw_prepare` (size, sig), `fw_flash`, `fw_cancel`, `factory`, `fw_status` (RTUI2).
- **One request at a time**; the loop waits at most 2 s on `wake`, then looks at the update's reader
  and timers (`fw_tick`). The update's state is `out/fw` (rewritten whole: `id`, `state`, `code`,
  `size`, `sha256`, `version`, `mem_kb`, `where`); `nmbd` reads it only as uid 0's regular file of one
  link, at most 1 KiB, every value of its plain form (`sysop.Client.Read`).
- **The web side**: a session, the page's own Origin (CSRF), root's `[web] actions = all`, a rate
  limit, the password again for every change, one audit line per accepted action
  (`web_router_*`, `web_system_<action>`, never a password, key, token or signature). A new action adds
  a lite route, an `Action*` kind, its form fields, a row in `rcfgspool.Actions` and a case in the helper.
- **Firmware**: the image never passes through `nmbd`'s memory: the upload route
  (`/api/system/firmware/upload`, `application/octet-stream`, at most 8,126,464 bytes) is read from the
  connection in 4 KiB pieces and written into the FIFO `fw.pipe` that the helper's `head -c SIZE` reads
  into the stick (`/mnt/nmb-data/.nmb-fw/fw.bin`, vfat only) or RAM (`/tmp/nmb-rcfg/fw/fw.bin`); `nmbd`'s
  `fsize` limit (16 KiB) does not apply to a FIFO. Checks: exact size, `usign -V` with
  `/etc/nmb/rtimg.pub` (the NMB image key), `sysupgrade -T`, fwtool metadata for the version, sha256.
  Memory: see the manual, section 8.
| ports, protect, adblock, proxy, vpn, openvpn, tailscale | cannot fit / not wanted | OpenWrt's own tools; RAM |
| backup, components, system, storage, selftest, devlog, capture, traceroute, remote, mail, appearance, shellsw | cannot fit | each needs TLS, the database, or root actions the router's sandbox does not allow |

## Other programs of the general build

| Program | Router | Why / numbers |
| :--- | :--- | :--- |
| nmb-bot (Telegram) | cannot fit | HTTPS; Go TLS about 32 MB RAM; a separate small binary with Go TLS would not start on 25 MB. Only via `uclient-fetch` polling: about 250 KB flash + a shell loop; not planned |
| nmb-wg (WireGuard) | can fit with OpenWrt's `kmod-wireguard` + `wireguard-tools` (about 120 KB flash) | not done |
| DynDNS | needs HTTPS (`uclient-fetch` + TLS, about 250 KB) | not done |
| nmb-adblock | cannot fit / conflicts | no dnsmasq in the image (the LAN is a DHCP client) |
| nmb-netd, nmb-proxy, nmb-ovpn, nmb-capture, nmb-ooni, nmb-ookla, nmb-collector | cannot fit | RAM, TLS, or the router's own OpenWrt does the job |
| nmb-cli | partly | `nmbd --status/--results/--outages/--speedtest` (a second Go process: too slow on the flashed router); `nmb-speedtest` (busybox, RTFIX2) |
| add-ons and themes (P-09) | cannot fit | RAM and flash |

## Throughput: the router's ceiling

Not measured yet. On 2026-12-06 one `nmbd --speedtest` (installed image, iPerf3 to the configured
server) with `top -b` beside it made the router stop answering for several minutes and it came back
rebooted (uptime 1 min); the cause (memory or watchdog) is not known yet. Until that is found, no
throughput run is made on the router. Expected ceiling of the AR9132 at 400 MHz without offload: about
100–200 Mbit/s ([manual/router-tplink.md](manual/router-tplink.md), section 6). 1 Gbit/s needs a
multi-core ARM router with 256–512 MB RAM or the Pi 4 / a PC (Python repository
`docs/ROUTER_PORTING_AND_DEPYTHONIZATION_PLAN.md`, section 1.4).

## Starting a person's speed test on the router (RTFIX2, 2026-12-07)

On the flashed image (idle `MemAvailable` about 4.4–5.6 MB, load about 2) a second Go process does not
start in time: `nmbd --status` took 63 s to start and `nmbd --speedtest` ended `speedtest_unreachable`
twice. No way below starts a Go process:

- **Web page** (port 8080, when the settings open it and a login is set): the page's start button is
  handled inside the running nmbd (`internal/routerd/webactions.go`, origin web), no new process.
- **Shell, as root:** `nmb-speedtest` (or `nmb-speedtest stop`). The busybox script writes the request
  file `/tmp/nmb/nmbd/speed.ask` (`id=…`, `verb=run|stop`); nmbd reads it at its next tick (5 s), only
  as a regular root-owned file of one link, at most 64 bytes, removes it, and does what `speed.run` /
  `speed.stop` do (a person's job: the engines of `speedtest.mixed_engines` among iPerf3 and
  LibreSpeed, RTFIX3; the same queue, caps and refusals). The answer `speed.ans` (nmbd's
  own 0640 file, at most 8 KiB) holds the job as `speed.job` shows it and is rewritten until the job is
  done; the script prints it as one JSON line and exits 0 when the job's outcome is ok.

## A person's job runs only the engines of mixed_engines (RTFIX3, 2026-12-08)

Fault 6 (image-rtfix2, 2026-12-07 23:27Z): with `speedtest.mixed_engines = cloudflare` a person's
job ran iPerf3 (error, timeout, 44 s), LibreSpeed (skipped_busy, cycle_deadline, 109 s, 3.9 MB moved)
and then Cloudflare (1 MiB probe, then timeout, 144 s); nmbd 67 % CPU, 100 % sys, kswapd busy,
`MemAvailable` down to 3.8 MB, load 4.5: page-cache thrash with nmbd as the load. Causes in the code:

- The router runner ran the iPerf3 servers and LibreSpeed for every person's job and only checked
  `mixed_engines` for the brokered engines. The key means "the engines of a person-started run"
  (spec/config/keys.json, owner decision 26): now a person's job on the router runs exactly the
  engines it names, in the order iPerf3, LibreSpeed, one at a time; a list with neither is
  refused as not configured. Cloudflare and fast.com are no longer on the router (below). The schedule stays iPerf3 only.
- The memory guard cut only a plan's explicit stream count; LibreSpeed's plan has 0 (its default,
  6 download streams, 6 × 64 KiB read buffers and 6 sockets' kernel buffers), so it ran with 6.
  The guard now scales a plan of 0 too: at the idle 5.8 MB one stream.
- LibreSpeed's per-stream buffer and upload block are 16 KiB on the router (64 KiB general).
- Before each engine after iPerf3 nmbd settles: `debug.FreeOSMemory`, then up to 20 s (1 s steps)
  until `MemAvailable` is at the guard's start level (5 MiB); the engine's guard then decides.

Cloudflare by hand on the router (2026-12-08, nmbd running): `uclient-fetch` of 25 MB three times
took 22.7–24.9 s, 8.0–8.8 Mbit/s (TLS 1.2, colo BUD), `MemAvailable` steady at 5.3–5.4 MB; plain
HTTP 4.4–16.3 Mbit/s. TLS is CPU-bound at about 8 Mbit/s on the 24Kc, so the result says nothing of
a line that does about 930 Mbit/s on the Pi. **Owner decision 2026-12-08: Cloudflare and fast.com
are removed from the router build** (internal/speed/brokered, the broker nmb-fetch with its init
script, jail, spool and selftest, internal/fetchspool, internal/collector/brokerpost). `uclient-fetch`
and `libustream-mbedtls` stay for nmb-geo (ipinfo.io); `/etc/nmb/ca.pem` now holds only ISRG Root X1
(1,939 B) and nmb-geo passes it with `--ca-certificate` (before, nmb-geo had no CA store at all:
`ca-bundle` is not in the image). The general build keeps both engines unchanged.

The person's iPerf3 run and the scheduled one use the same plan (`planOf(conf.Iperf)`: the [iperf]
section's duration, parallel, direction); there is no separate person plan. Its timeout on
2026-12-07 is not explained by the code; to be seen again with iPerf3 alone in mixed_engines.

## Memory under a speed test, HTTPS and WireGuard (RTHTTPS, 2026-12-06)

Measured on the installed router (image of 2026-12-06, read only):

- **The `nmbd --speedtest` client is not a second 6 MB process.** Its `VmRSS` counts the pages of
  the program file, and those are the same page-cache pages the running daemon already uses. Its own
  memory (`RssAnon`) was 348–360 kB; the daemon's own memory was 2,404 kB (`RssAnon`, idle, with
  4,744 kB `RssFile`). The client stays; a speed test is started from the web page or with
  `nmbd --speedtest` as before. A busybox client is not needed: busybox `nc` has no Unix sockets.
- **Kernel TCP buffers** are capped in `/etc/sysctl.d/90-nmb-rmem.conf`: `tcp_rmem` max 262,144
  (was 524,288), `tcp_wmem` max 131,072 (stock 182,016), `tcp_mem` 128 192 256 pages: all TCP
  sockets together at most 1 MiB (stock 528 pages = 2.06 MiB). Not measured under qemu-system; the
  download rate under the new ceiling is to be measured with the next image.
- **GOMEMLIMIT stays 5 MiB.** The daemon's own memory peaked at about 2.6 MB during the RTMEM test
  (`VmRSS` 7,348 kB peak, file pages about 4.7 MB). A 3 MiB soft limit would sit just above that
  peak and make the collector run more often while the CPU is already at 100 %; it frees nothing the
  heap does not already give back.

**HTTPS through `uclient-fetch`.** TLS library: mbedTLS (`libmbedtls12` ipk 227,194 B) against
wolfSSL (`libwolfssl5.7.2` ipk 528,062 B). The recipe adds `uclient-fetch`, `libustream-mbedtls`,
`ca-bundle` (124,259 B) and removes `libustream-wolfssl`. `uclient-fetch` of 22.03.7 has no option for
own request headers (only `--user`/`--password`, `--post-data`/`--post-file`, `-T`,
`--ca-certificate`): a collector token or an API key in a header cannot be sent; a password given on
its command line is readable in `/proc/<pid>/cmdline` by every local user.

Flash, measured as xz squashfs (256 KiB blocks, as the image) of the packages' files, because the
ImageBuilder run of 2026-12-06 failed twice on downloads.openwrt.org (wget exit 8; no image4 yet):

| Set | squashfs | Note |
| :--- | ---: | :--- |
| `uclient-fetch` + `libuclient` + `libmbedtls12` | 188,416 B | + `libustream-mbedtls` about 5 KB (download failed) |
| wolfSSL instead (`libwolfssl` + `libustream-wolfssl`) | 405,504 B | not taken |
| `ca-bundle` | 122,880 B | not taken: `/etc/nmb/ca.pem`, 5,497 B |
| WireGuard (`kmod-wireguard`, `udptunnel4/6`, 4 `crypto-lib`, `crypto-kpp`, `wg`) | 69,632 B | |
| All | about 386 KB | |

Overlay: the installed router has 1,728 kB of overlay, 1,456 kB free. 386 KB less leaves about
1,070 kB free: above the 1 MB floor by about 50 kB, before any growth of `nmbd`. A trimmed CA file
instead of `ca-bundle` would give back about 110 KB. RAM: TLS costs nothing while no fetch runs;
the WireGuard modules (about 120 kB of `.ko`) are loaded at boot, so idle MemAvailable would go from
about 5,990 kB to about 5,870 kB, above the 5 MiB (5,120 kB) floor. Not measured on the device.

**The fetch broker** (RTHTTPS, owner decision 2026-12-06) was removed in RTFIX3 with Cloudflare and
fast.com; no program of the image needs it.

**Secrets never on a command line.** Every argument of `uclient-fetch` is readable in
`/proc/<pid>/cmdline`. A token or password goes only into the POST body file. So:

| Service | Router | Why |
| :--- | :--- | :--- |
| Cloudflare speed test | removed (RTFIX3) | results not sufficient on the 24Kc |
| fast.com | removed (RTFIX3) | as Cloudflare |
| Upload to nmb-collector | no path (RTFIX3) | the broker and its sender (internal/collector/brokerpost) were removed with Cloudflare/fast.com; the worker was never wired. A router upload needs a new path |
| Telegram bot | cannot on router | the bot token is part of the URL path |
| DynDNS (DuckDNS, dynv6, deSEC, Cloudflare DNS, No-IP) | cannot on router | token in the URL, Basic auth, or an `Authorization` header |

**CA file.** `/etc/nmb/ca.pem` holds only the roots of the image's HTTPS hosts (since RTFIX3 one
root, 1,939 bytes; `ca-bundle`, 122,880 B squashfs, is not in the image). Checked 2026-12-08:

| Host | Chain | Leaf expires |
| :--- | :--- | :--- |
| ipinfo.io (nmb-geo) | Let's Encrypt YR1 → Root YR → ISRG Root X1 | 2027-01-28 |

Update: add the root's exact subject CN to `tools/router/ca-roots.txt`, run
`tools/router/ca-trim.sh <ca-bundle .ipk of the pinned release>`, then `tools/router/ca-check.sh
[sample hosts]`, which needs the network and fails when a host does not verify against the file alone
or a root expires within a year; commit `image-files/etc/nmb/ca.pem` with the list.

**WireGuard.** `kmod-wireguard` (37,652 B ipk) with `kmod-udptunnel4/6` and the `kmod-crypto-lib-*`
modules, and `wireguard-tools` (27,312 B) are in the recipe; the uci/fw4 config from NMB settings
and the router page are not built yet.
