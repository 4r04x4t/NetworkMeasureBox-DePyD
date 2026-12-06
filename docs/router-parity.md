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

## Measuring

| Function (general) | Router | Why / numbers |
| :--- | :--- | :--- |
| Ping probe, minute summaries, outage detector | on router | same engine |
| iPerf3 speed test (manual + schedule) | on router | plain TCP |
| LibreSpeed | on router (since RTPARITY) | plain HTTP only: 8 bundled HTTP servers + owner's own; person-started tests only; own UDP DNS stub (Go's resolver would cost about 150 KB) |
| Server name and location (SRVLOC) | on router | stored with each row |
| Cloudflare speed test | cannot fit inside `nmbd` | HTTPS only; Go's TLS on MIPS needs about 32 MB of RAM (more than the router has). Possible only through OpenWrt's `uclient-fetch` + `libustream-mbedtls` (not in the image; about 250 KB flash), lower precision; not done |
| fast.com | cannot fit inside `nmbd` | HTTPS only, as Cloudflare |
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
| engines, iperf, automation | partly (settings page) | engines: iPerf3 + LibreSpeed only |
| telegram | cannot fit | HTTPS (see bot) |
| network, lanwan, devices, guestwifi, ports, protect, adblock, proxy, vpn, openvpn, tailscale | cannot fit / not wanted | the image's LAN design is a DHCP client; OpenWrt's own tools; RAM |
| backup, update, maint, components, system, storage, selftest, devlog, capture, traceroute, remote, mail, appearance, shellsw | cannot fit | each needs TLS, the database, or root actions the router's sandbox does not allow |

## Other programs of the general build

| Program | Router | Why / numbers |
| :--- | :--- | :--- |
| nmb-bot (Telegram) | cannot fit | HTTPS; Go TLS about 32 MB RAM; a separate small binary with Go TLS would not start on 25 MB. Only via `uclient-fetch` polling: about 250 KB flash + a shell loop; not planned |
| nmb-wg (WireGuard) | can fit with OpenWrt's `kmod-wireguard` + `wireguard-tools` (about 120 KB flash) | not done |
| DynDNS | needs HTTPS (`uclient-fetch` + TLS, about 250 KB) | not done |
| nmb-adblock | cannot fit / conflicts | no dnsmasq in the image (the LAN is a DHCP client) |
| nmb-netd, nmb-proxy, nmb-ovpn, nmb-capture, nmb-ooni, nmb-ookla, nmb-collector | cannot fit | RAM, TLS, or the router's own OpenWrt does the job |
| nmb-cli | partly | `nmbd --status/--results/--outages/--speedtest` |
| add-ons and themes (P-09) | cannot fit | RAM and flash |

## Throughput: the router's ceiling

Not measured yet. On 2026-12-06 one `nmbd --speedtest` (installed image, iPerf3 to the configured
server) with `top -b` beside it made the router stop answering for several minutes and it came back
rebooted (uptime 1 min); the cause (memory or watchdog) is not known yet. Until that is found, no
throughput run is made on the router. Expected ceiling of the AR9132 at 400 MHz without offload: about
100–200 Mbit/s ([manual/router-tplink.md](manual/router-tplink.md), section 6). 1 Gbit/s needs a
multi-core ARM router with 256–512 MB RAM or the Pi 4 / a PC (Python repository
`docs/ROUTER_PORTING_AND_DEPYTHONIZATION_PLAN.md`, section 1.4).
