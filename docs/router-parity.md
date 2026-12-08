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
RTUI2 (2026-12-08): the stripped file grows in 64 KiB steps (the read-only segment is page aligned
to 0x10000); with the System page it is again 5,963,967 B, but its read-only segment ends 16 B
before the next step (0x26fff0 of 0x270000). The next addition to nmbd crosses it (+65,536 B,
over the budget) unless something leaves first (RTFIX3 removes the HTTPS engines).

## Measuring

| Function (general) | Router | Why / numbers |
| :--- | :--- | :--- |
| Ping probe, minute summaries, outage detector | on router | same engine |
| iPerf3 speed test (manual + schedule) | on router | plain TCP |
| LibreSpeed | on router (since RTPARITY) | plain HTTP only: 8 bundled HTTP servers + owner's own; person-started tests only; own UDP DNS stub (Go's resolver would cost about 150 KB) |
| Server name and location (SRVLOC) | on router | stored with each row |
| Cloudflare speed test | through the broker, download only (RTHTTPS-2) | internal/speed/brokered: nmb-fetch count mode (bytes counted and dropped in the broker, never in RAM or nmbd), a 1 MiB probe then a fetch sized to about 8 s (at most 50 MiB, within the data budget); time from /proc/uptime in centiseconds incl. the TLS handshake, so raw_json says `"precision":"lower precision (router)"`, engine_version `router-broker-1`; server_name Cloudflare, server_location the colo of /cdn-cgi/trace. Runs for a person's job when `cloudflare` is in speedtest.mixed_engines (default yes), under the memory guard. No upload (its body would sit in tmpfs) |
| fast.com | through the broker, download only (RTHTTPS-2) | as Cloudflare; page flow fast.com → app script → public token → api.fast.com (urlCount=1) → one target `/speedtest/range/0-N`; server_location city, country of the target; the API's client address is not kept. Runs when `fastcom` is in speedtest.mixed_engines (default no). The app script (about 130 KB) passes through nmbd's memory once per run |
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
| update (firmware), maint (factory reset) | on router (page System, RTUI2) | through the root helper `nmb-sysop`, signed images only (below) |
| telegram | cannot fit | HTTPS (see bot) |
| network, lanwan, devices, guestwifi, ports, protect, adblock, proxy, vpn, openvpn, tailscale | cannot fit / not wanted | the image's LAN design is a DHCP client; OpenWrt's own tools; RAM |
| backup, components, system, storage, selftest, devlog, capture, traceroute, remote, mail, appearance, shellsw | cannot fit | each needs TLS, the database, or root actions the router's sandbox does not allow |

## Root actions of the web page: the nmb-sysop channel (RTUI2)

`nmbd` runs as user nmb in ujail and can do no root action. The page's root actions go through one
allow-listed channel to the root helper `/usr/libexec/nmb-sysop` (procd service, root, no jail, started
by `/etc/init.d/nmb-sysop`, START 97). The protocol, for packages that add actions (RTUI3: Wi-Fi and the
other basic settings):

- **Folder** `/tmp/nmb-sysop` (root 0755, made new at each start): `in/` (nmb 0700), `wake` (FIFO
  root:nmb 0620), `ans` (root 0644), the helper's own files.
- **Request**: `nmbd` (internal/sysop `Client.Ask`) writes `in/ask.tmp` (0600, O_EXCL, no link), renames
  it to `in/ask` and writes a line to `wake`. Lines: `id=` (16 hex), `verb=`, then the verb's fields as
  `name=value`, in the list's order. The helper moves `in/ask` into its own folder before reading it (nmb
  can no longer swap it), takes only a regular file of at most 512 bytes, splits each line at the first
  `=`, and refuses (`code=refused`) a verb or field set not in its list `VERBS` / `FIELDS`. A value is
  never evaluated; each verb's function checks its own values again.
- **Allow list**: in two places that must agree: `verbs` in `internal/sysop/sysop.go` (field names and
  a check of each value; nothing is written for a request outside it) and `VERBS`/`FIELDS` in
  `nmb-sysop`. Today: `prepare:size,sig`, `flash`, `cancel`, `factory`, `status`.
- **One request at a time**; each answers by rewriting `ans` whole (rename): `id`, `state`, `code`,
  `size`, `sha256`, `version`, `mem_kb`, `where`. `nmbd` reads it only as uid 0's regular file of one
  link, at most 1 KiB, every value of its plain form (`sysop.Client.Read`).
- **The web side** (`internal/routerd/websystem.go`): needs a session, the page's own Origin (CSRF),
  root's `[web] actions = all`, a rate limit (5 s gap, 20 an hour), the password again for every action
  that changes something, and writes one audit line per accepted action (`web_system_<verb>`, never the
  password, token or signature). A new action adds a lite route (`internal/web/lite/routes.go`), an
  `Action*` kind after `ActionStop`, its form fields, a `verbs` row and a helper case.
- **Firmware**: the image never passes through `nmbd`'s memory: the upload route
  (`/api/system/firmware/upload`, `application/octet-stream`, at most 8,126,464 bytes) is read from the
  connection in 4 KiB pieces and written into the FIFO `fw.pipe` (nmb 0600) that the helper's `head -c
  SIZE` reads into the stick (`/mnt/nmb-data/.nmb-fw/fw.bin`) or RAM (`/tmp/nmb-sysop/fw.bin`); `nmbd`'s
  `fsize` limit (16 KiB) does not apply to a FIFO. Checks: exact size, `usign -V` with
  `/etc/nmb/rtimg.pub` (the NMB image key), `sysupgrade -T`, fwtool metadata for the version, sha256.
  Memory: see the manual, section 8.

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
  `speed.stop` do (a person's job: iPerf3, LibreSpeed, and Cloudflare / fast.com as
  `speedtest.mixed_engines` says, the same queue, caps and refusals). The answer `speed.ans` (nmbd's
  own 0640 file, at most 8 KiB) holds the job as `speed.job` shows it and is rewritten until the job is
  done; the script prints it as one JSON line and exits 0 when the job's outcome is ok.

The HTTPS broker's spool is `/tmp/nmb-fetch` (root makes it, nmb owns it), not below `/tmp/nmb`: nmbd's
init script mounts its own 64 KiB, 32-inode tmpfs on `/tmp/nmb` after the broker's script, which hid
the spool (RTFIX2, fault 4), and a broker answer of up to 1 MiB would not fit that mount.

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

**The fetch broker (built, owner decision 2026-12-06).** nmbd keeps its execve block and its proof.
`/usr/libexec/nmb-fetch` (busybox ash, started by `/etc/init.d/nmb-fetch` through ujail as user
`nmb`, no capability, no_new_privs) is the only program that runs `uclient-fetch`. nmbd
(`internal/fetchspool`) writes a request into `/tmp/nmb-fetch/req` (method, host, path, answer limit),
a POST body as a 0600 file next to it, and wakes the broker through the FIFO `/tmp/nmb-fetch/wake`.
The broker checks the host against `/etc/nmb/fetch-hosts` (exact name, or `*.SUFFIX` for one label),
the path against a fixed character set, runs `uclient-fetch -q -T 20 -Y off
--ca-certificate=/etc/nmb/ca.pem -O - [--post-file=BODY] https://HOST/PATH` (no shell, no other
argument), cuts the answer at the limit (at most 1 MiB, in RAM), stops the fetch after 60 s, deletes
the request and the body, and writes the status last. Tests: `tools/router/fetch-selftest.sh`
(build.sh step router:fetch; 22 cases in the rootfs's busybox under qemu-mips) and
`go test ./internal/fetchspool` (also as a MIPS binary under qemu-mips).

**Secrets never on a command line.** Every argument of `uclient-fetch` is readable in
`/proc/<pid>/cmdline`. A token or password goes only into the POST body file. So:

| Service | Router | Why |
| :--- | :--- | :--- |
| Cloudflare speed test | can (no secret) | `speed.cloudflare.com` allowed |
| fast.com | can (its public app token in the URL is not a person's secret) | `api.fast.com`, `*.oca.nflxvideo.net` allowed |
| Upload to nmb-collector | sender ready (RTHTTPS-2), worker not wired | nmb-collector also takes the token as the body's first line `token=VALUE` when the request has no `Authorization` header (internal/collector/wire.ReadBodyToken: capped at 207 bytes before the token check, constant-time digest compare, the line never logged; a wrong line counts toward the lock-out). The router sends through the broker with internal/collector/brokerpost (token only in the 0600 body file). The collector host must be in /etc/nmb/fetch-hosts and chain to ca.pem: no fingerprint pin on the router. General clients keep the header |
| Telegram bot | cannot on router | the bot token is part of the URL path |
| DynDNS (DuckDNS, dynv6, deSEC, Cloudflare DNS, No-IP) | cannot on router | token in the URL, Basic auth, or an `Authorization` header |

**CA file.** `/etc/nmb/ca.pem` holds only the roots of the allowed hosts (5 roots, 5,497 bytes;
`ca-bundle`, 122,880 B squashfs, is removed). Checked 2026-12-06:

| Host | Chain | Leaf expires |
| :--- | :--- | :--- |
| speed.cloudflare.com | WE1 → GTS Root R4 (cross-signed by GlobalSign Root CA) | 2027-01-20 |
| api.fast.com | DigiCert Global G3 TLS ECC SHA384 2020 CA1 → DigiCert Global Root G3 | 2027-02-18 |
| `*.1.oca.nflxvideo.net` | checked 2026-12-06 with a real fast.com answer from this PC (page → script → token → API): ipv4-c001-bud001-digihu-isp.1.oca.nflxvideo.net, cert `*.1.oca.nflxvideo.net`, DigiCert Global G3 TLS ECC SHA384 2020 CA1 → DigiCert Global Root G3; ca-check.sh with that sample host: ok. Targets have two labels before oca.nflxvideo.net, so fetch-hosts has `*.1.` and `*.2.oca.nflxvideo.net` | 2026-12-30 (the target's own cert) |
| fast.com | DigiCert Global G2 TLS RSA SHA256 2020 CA1 → DigiCert Global Root G2 | 2027-04-16 |

Update: add the root's exact subject CN to `tools/router/ca-roots.txt`, run
`tools/router/ca-trim.sh <ca-bundle .ipk of the pinned release>`, then `tools/router/ca-check.sh
[sample hosts]`, which needs the network and fails when a host does not verify against the file alone
or a root expires within a year; commit `image-files/etc/nmb/ca.pem` with the list.

**WireGuard.** `kmod-wireguard` (37,652 B ipk) with `kmod-udptunnel4/6` and the `kmod-crypto-lib-*`
modules, and `wireguard-tools` (27,312 B) are in the recipe; the uci/fw4 config from NMB settings
and the router page are not built yet.
