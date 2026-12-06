# Python version and DePyD: what differs (state 2026-11-30)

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
| Storage | SQLite database | text/JSON-lines files on the stick or disk (database C-02 planned for the general build) |
| Rules of behaviour | in the code | written first in `spec/` with test vectors, shared by every code base |
| Known Python faults | — | 510 recorded in `KNOWN_PYTHON_FAULTS.md`; each one fixed in DePyD gets a test |

## 2. What DePyD does today

Running on the TP-Link router since 2026-11-28:

- **Ping probe** to 4 targets every 500 ms, minute summaries.
- **Outages**: start, end, length; a ping that cannot be sent (EPERM) counts as loss, not as "not measured" (Python counted every send error as loss).
- **iPerf3 speed test**, on a schedule, with daily data cap and a check that the receive window did not limit the result.
- **Command line**: `nmbd --status`, `--results`, `--outages`, `--speedtest`.
- **Web page** (read-only dashboard, speed, outages; 11 languages, live updates) behind a password login.

Built and tested on the PC, not yet on a device: Telegram bot step 1 (`nmb-bot`, notifications only),
clock-sync fix for busybox ntpd. Being built now: web actions (start a test, change settings), CSV
export and report page, LibreSpeed engine, memory guard for speed tests.

## 3. What the Python version has and DePyD does not have yet

Of the 82 work packages of the plan, 6 are accepted, 18 partly built, 45 have only a design brief and 13
have nothing yet (map of 2026-11-30). Not in DePyD yet:

- **Speed engines**: Ookla, Cloudflare, fast.com, RTR-Netztest, M-Lab NDT7 (LibreSpeed in progress).
- **Database** with history, retention and import of the Python database.
- **Network daemon**: modes (router, bridge, passthrough), DHCP, PPPoE, firewall per mode, automatic mode.
- **Wi-Fi**: client, access point, guest Wi-Fi, radio telemetry.
- **VPN and remote access**: WireGuard, OpenVPN, Tailscale, DynDNS.
- **DNS blocker**, traceroute, port check, packet capture, DNS audit, STUN/NAT, OONI.
- **Reports**: SLA dossier and charts, LLM diagnostic bundle, e-mail.
- **Full Web UI and API** (all pages and settings), `nmb-cli`, Telegram commands, collector.
- **System**: self-healing watchdog, signed updates with rollback, backup and restore, self-test, licences page.

Until each of these passes its tests in DePyD, the Python version keeps doing it on the Pi.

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
