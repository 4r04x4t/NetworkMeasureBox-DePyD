# Python version and DePyD: what differs (state 2026-12-07)

The Python version (`NetworkMeasureBox`) is the finished product that runs on the owner's Raspberry Pi.
DePyD (`NetworkMeasureBox-DePyD`) is its rewrite in Go without Python, so that NMB also runs on routers and
as its own small firmware. DePyD is **not finished**: this page says what it already does and what it does not.

## 1. How they are built

| | Python version | DePyD |
| :--- | :--- | :--- |
| Language | Python 3 with many packages | Go, one static program, no cgo, no interpreter |
| Size | hundreds of MB with Python and its libraries | about 5.5 MB (`nmbd` for the router, 1.4 MB compressed) |
| Memory | about 100–200 MB on the Pi | about 2 MB own memory on the TP-Link router |
| Runs on | Raspberry Pi / Debian with Python | PC (amd64), Pi (arm64), arm v7, MIPS routers (TL-WR1043ND v1 today) |
| Processes | several services (probe, speed, netd, web, bot …) | one `nmbd` (multi-call), helpers only where a separate user or TLS is needed (`nmb-bot`) |
| Sandboxing | systemd units | own user per program, seccomp filter, jail (ujail on OpenWrt), no root at run time |
| Storage | SQLite database | SQLite database on the general build; text/JSON-lines month files on the router |
| Rules of behaviour | in the code | written first in `spec/` with test vectors, shared by every code base |
| Known Python faults | — | 510 recorded in `KNOWN_PYTHON_FAULTS.md`; each one fixed in DePyD gets a test |

## 2. What DePyD does today

General build (PC x86-64, Raspberry Pi arm64), code and tests on `main`, installed on a PC, a Pi 4 and
a server:

- **Measuring**: ping probe and outages; speed engines iPerf3 (client and server), Cloudflare,
  LibreSpeed, fast.com, RTR-Netztest and Ookla, each measured on the real machines; mixed schedules.
- **Data**: SQLite database with retention; import of the Python database; CSV exports.
- **Reports**: SLA dossier with charts, signed report, AI (LLM) summary, e-mail.
- **Surfaces**: web interface with settings pages in 11 languages, `nmb-cli`, Telegram bot with alerts
  and commands, log collector (`nmb-collector`).
- **Network**: `nmb-netd` with modes, DHCP, PPPoE, firewall, Wi-Fi client and access point, failover.
- **Remote access and tools**: WireGuard, OpenVPN, Tailscale, DynDNS, proxy, DNS blocker, traceroute,
  port check, packet capture, OONI.
- **System**: signed updates with rollback, backup and restore, self-healing, self-test.

TP-Link router (NMB image flashed 2026-12-07): ping probe, outages, iPerf3 client, web page and
`nmbd` command line, LibreSpeed. Cloudflare and fast.com are removed on the router (2026-12-08):
about 8 Mbit/s over TLS on its 400 MHz CPU, results not sufficient. Details: [`router-parity.md`](router-parity.md).

## 3. What the Python version has and DePyD does not have yet

The field-by-field list is [`GAPS_2026-12-05.md`](GAPS_2026-12-05.md). In short:

- **Speed engine** M-Lab NDT7.
- **Telegram**: full `/vpn`, `/dyndns`, `/adblock`, `/wifi` and `/backup send`, `/reboot`; CPU
  temperature, low disk and data cap alerts.
- **Web**: live WAN rate, purge of old data and logs, diagnostic `.tar.gz`, data-cap usage view.
- **Network**: link aggregation, LAN IPv6 from the delegated prefix, backup WAN as PPPoE or static.
- **Reports**: offline report command line (`--html`, `--csv-dir`, `--send-email`).
- **Router**: RTR, Ookla, OONI, database, reports, bot and VPN; they do not fit 25 MB of RAM.

## 4. What is different on purpose

- **API answers** use real HTTP status codes and one error body (`code`, translation key, detail);
  Python answered 200 with an error inside.
- **Router web page**: off until a password is set; the password is set only as root over SSH, never on
  the command line; password hashed with PBKDF2-SHA256.
- **Speed tests on routers** may refuse or use fewer streams when memory is short (the TL-WR1043ND has 32 MB).
- **HTTPS on small routers**: not inside `nmbd` (Go's TLS needs about 32 MB on MIPS); engines there use plain
  HTTP or a separate helper program. On the PC and Pi the general build uses normal HTTPS.
- **Speed on the TL-WR1043ND v1**: its single 400 MHz MIPS core caps tests run on the router at about
  100–200 Mbit/s; a 1 Gbit/s line needs the Pi, a PC or a stronger router (`docs/manual/router-tplink.md`).
- **Availability figure** in reports: outage time divided by the time actually measured, with the coverage
  shown; Python counted unmeasured hours as "up".
- **Telegram**: a stranger gets no answer at all; an outage-start message that cannot be sent while the
  line is down is queued and sent later (Python lost it).

## 5. Where to read more

`WORK_STATUS.md` (state of every package), `CHANGELOG.md`, `docs/briefs/` (one design per package),
`KNOWN_PYTHON_FAULTS.md`, and the plans in the Python repository's `docs/`.
