# NetworkMeasureBox-DePyD

The native, Python-free build of **NetworkMeasureBox (NMB)**: a box that measures your internet line all day
(ping, packet loss, outages, speed) and keeps the evidence. It is one static Go program, `nmbd`, that runs
as a sandboxed system service on a PC, a Raspberry Pi or a small router.

DePyD replaces the Python version of NetworkMeasureBox step by step. The Python version is complete; this one
is not yet. See [What works today](#what-works-today) and [What is not there yet](#what-is-not-there-yet).

## Contents

- [What works today](#what-works-today)
- [What is not there yet](#what-is-not-there-yet)
- [Supported systems](#supported-systems)
- [Install on a PC or Raspberry Pi](#install-on-a-pc-or-raspberry-pi)
- [Settings](#settings)
- [Using it](#using-it)
- [Files and folders](#files-and-folders)
- [Security](#security)
- [Update and uninstall](#update-and-uninstall)
- [Building from source](#building-from-source)
- [How the project is developed](#how-the-project-is-developed)
- [Licence](#licence)

## What works today

Code and tests of each row are on `main`. **PC/Pi** = general build (x86-64, arm64); **router** =
the TP-Link TL-WR1043ND v1 image (OpenWrt, MIPS, 25 MB RAM), which carries a slim measuring subset.

| Area | What it does | Builds |
| :--- | :--- | :--- |
| Ping probe | 4 public resolvers every 500 ms; one summary per minute (loss, min/avg/max/p95, jitter) | PC/Pi, router |
| Outages | Start, end and length when every target is lost for 15 s; an unsendable ping counts as loss | PC/Pi, router |
| iPerf3 | Speed test against a server you choose, on a schedule and on demand, daily data limit; own iPerf3 server | PC/Pi, router (client) |
| Other speed engines | Cloudflare, LibreSpeed, fast.com, RTR-Netztest, Ookla (after you accept its terms), mixed schedules | PC/Pi |
| History | SQLite database with retention, import of a Python NMB database | PC/Pi |
| Exports and reports | CSV (ping, speed, outages), SLA dossier with charts, signed report, AI summary, e-mail, offline/live `nmb-cli report` exports (`--window`, `--html`, `--csv-dir`, `--json-summary`, `--send-email`) | PC/Pi |
| Web page | Port 8080, password login (forced change), 11 languages, settings pages, `/api/data-cap`, `/api/network/live-qos`, log/history purge & exports (`/api/dev/diagnostics.tar.gz`, `/api/system/syslog/download`) | PC/Pi; router: dashboard, results, outages, settings |
| Command line | `nmbd --status/--results/--outages/--speedtest`; `nmb-cli` for the rest | PC/Pi; router: `nmbd` only |
| Telegram bot | `nmb-bot`: loss/latency/jitter, flood, failover, CPU temperature, low disk, data cap, service health alerts & commands, pairing confirmed by the owner | PC/Pi |
| Network | `nmb-netd`: modes, DHCP, PPPoE, firewall, Wi-Fi client and access point, failover | PC/Pi |
| Remote access | WireGuard (`nmb-wg`), OpenVPN (`nmb-ovpn`), Tailscale, DynDNS, proxy (`nmb-proxy`) | PC/Pi |
| Diagnostics | DNS blocker (`nmb-adblock`), traceroute, port check, packet capture, OONI | PC/Pi |
| System | Signed updates with rollback, backup and restore, self-healing, self-test, log collector | PC/Pi |
| Sandbox | Own user per program, no root at run time, seccomp filter always on, hardened units | PC/Pi; router: ujail |

Measured on real machines (December 2026): on a PC, a Raspberry Pi 4 and a server, Cloudflare,
fast.com, Ookla, iPerf3, LibreSpeed and RTR-Netztest all give results (iPerf3 up to 888 Mbit/s on a
gigabit cable); about 10 MB of Go heap for `nmbd` (~100–140 MB RSS with its embedded SQLite history
store, plus the live database in `/run/nmbd-db`). The router image (flashed 2026-12-07) measures
ping, outages and iPerf3.

## What is not there yet

Missing or partial (state in [`WORK_STATUS.md`](WORK_STATUS.md) and
[`docs/GAPS_2026-12-05.md`](docs/GAPS_2026-12-05.md)):

- M-Lab NDT7: not started.
- Router: Cloudflare and fast.com are removed on the router (2026-12-08): measured there by hand at
  8.0–8.8 Mbit/s over TLS (its 400 MHz CPU decrypts no faster), not sufficient on a line the Pi
  measures at about 930 Mbit/s. RTR, Ookla, database, reports, bot, VPN and the network daemon do
  not fit its 25 MB of RAM.
- Telegram: some mutating commands (`/vpn`, `/dyndns`, `/adblock`, `/wifi`, `/reboot`, `/backup send`)
  only show status or remain missing.
- Network: link aggregation, LAN IPv6 (DHCPv6-PD), backup WAN as PPPoE or static.

[`docs/PYTHON_VS_DEPYD.md`](docs/PYTHON_VS_DEPYD.md) lists the differences to the Python version.

## Supported systems

| System | Status |
| :--- | :--- |
| Linux x86-64 (PC, laptop) with systemd | Runs; tested on Bazzite (Fedora atomic) |
| Linux arm64 (Raspberry Pi 4) with systemd | Runs; tested on Ubuntu 26.04 |
| Linux arm v7 | Built and tested under QEMU |
| TP-Link TL-WR1043ND v1 (MIPS, OpenWrt) | Router build with its own init script; install and development guide [`docs/manual/router-firmware.md`](docs/manual/router-firmware.md), way back [`docs/manual/router-way-back.md`](docs/manual/router-way-back.md) |

Needs on a PC or Pi: a kernel with seccomp (every common distribution has it), systemd, about 10 MB of disk
for the program and up to 200 MB for data.

## Install on a PC or Raspberry Pi

1. **Build** the program (see [Building from source](#building-from-source)) for your architecture
   (`amd64` or `arm64`).
2. **Copy** the binary and the [`packaging/`](packaging/) folder to the machine.
3. **Install** as root:

   ```sh
   sudo install -m 0755 nmbd /usr/bin/nmbd            # read-only /usr (Bazzite, Silverblue): /usr/local/bin/nmbd
   sudo install -m 0644 packaging/sysusers.d/nmbd.conf /etc/sysusers.d/nmbd.conf
   sudo systemd-sysusers /etc/sysusers.d/nmbd.conf    # makes user and group nmbd (id 372)
   sudo install -m 0644 packaging/systemd/nmbd.service /etc/systemd/system/nmbd.service
   # with /usr/local/bin: change ExecStart= in the unit to /usr/local/bin/nmbd
   sudo sh packaging/nmbd-ping-range.sh               # lets group nmbd ping without root (only if needed)
   sudo systemctl daemon-reload
   sudo systemctl enable --now nmbd
   ```

4. **Check** that it measures:

   ```sh
   systemctl status nmbd
   sudo nmbd --status
   ```

   `probe: ok` and growing `probe_*_total` counters mean it is measuring.

5. **Open the web page:** set a password (10 to 128 characters; read from standard input, never from the
   command line), enable the page, restart:

   ```sh
   read -rs P && printf '%s\n' "$P" | sudo nmbd --web-password
   printf '[web]\nenabled = true\n' | sudo tee -a /etc/nmb/nmb.conf
   sudo systemctl restart nmbd
   ```

   Then browse to `http://<address of the machine>:8080`. The page answers only addresses of private
   networks (home LAN, link-local, loopback).

## Settings

Settings live in `/etc/nmb/nmb.conf` (INI style, the same format as the Python version). After a change:
`sudo systemctl restart nmbd`. The speed-test settings can also be changed on the web page.

```ini
[web]
enabled = true                 # open the web page on port 8080 (needs a password, see above)

[iperf]
automated_enabled = true       # run speed tests on the schedule below
target_host = 192.0.2.10       # your iPerf3 server: pick one close to you (low ping)
target_port = 5201
duration = 10                  # seconds per direction
parallel = 4                   # TCP streams
auto_direction = download      # download, upload or both

[speedtest]
schedule_mode = scheduled
iperf3_interval_min = 60       # minutes between scheduled tests
daily_data_limit_mb = 5000     # no more scheduled tests once this much was used in a day
```

Choose an iPerf3 server near you: a far server (high ping) or a busy public one gives low and uneven
results. Public servers often answer "busy"; the test is then stored as an error with the reason
`server_busy`, and the next scheduled test tries again.

## Using it

| Task | Command |
| :--- | :--- |
| State of the daemon and the last minute of pings | `sudo nmbd --status` (`--json` for JSON) |
| Speed test now | `sudo nmbd --speedtest` |
| Stop a running test | `sudo nmbd --speedtest-cancel` |
| All stored speed results | `sudo nmbd --results` |
| All recorded outages | `sudo nmbd --outages` |
| Log | `journalctl -u nmbd` (one JSON line per event) |
| Full help | `nmbd --help`; reference in [`docs/cli/nmbd.md`](docs/cli/nmbd.md) |

## Files and folders

| Path | Holds | Owner |
| :--- | :--- | :--- |
| `/usr/bin/nmbd` (or `/usr/local/bin/nmbd`) | the program | root |
| `/etc/nmb/nmb.conf` | settings | root |
| `/etc/nmb/web-login` | hash of the web password (PBKDF2), never the password | root, group nmbd, 0640 |
| `/var/lib/nmbd/` | minute files, outages, speed results, the web page's speed settings | nmbd, 0700 |
| `/run/nmbd/` | control socket, status, crash file of the last run | nmbd, 0750 |

## Security

- No root at run time: user `nmbd`, no capabilities, `NoNewPrivileges`, read-only system, private `/tmp`
  (`systemd-analyze security nmbd` scores 2.9, "OK").
- A seccomp filter allows only the system calls the program needs (about 70); it is in place before any
  input is read, and the program does not run without it.
- Web page: password login with a slow hash, limited login attempts per source, sessions that expire,
  CSRF and origin checks on every change, private-network peers only, plain HTTP (use it on your LAN only).
- Secrets never appear in logs or on command lines.
- Report a security problem privately to the repository owner, not in a public issue.

## Update and uninstall

Update: replace the binary and restart. Settings and data stay.

```sh
sudo systemctl stop nmbd && sudo install -m 0755 nmbd /usr/bin/nmbd && sudo systemctl start nmbd
```

Uninstall:

```sh
sudo systemctl disable --now nmbd
sudo rm /etc/systemd/system/nmbd.service /usr/bin/nmbd /etc/sysusers.d/nmbd.conf
sudo systemctl daemon-reload
sudo rm -r /var/lib/nmbd /etc/nmb       # also deletes the measurements and settings
sudo userdel nmbd
```

## Building from source

Needs Go 1.27 or later; no C compiler (cgo is off).

```sh
git clone https://github.com/4r04x4t/NetworkMeasureBox-DePyD.git
cd NetworkMeasureBox-DePyD
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o dist/linux-amd64/nmbd ./cmd/nmbd
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/linux-arm64/nmbd ./cmd/nmbd
```

The build is reproducible: the same commit and Go version give the same bytes. `tools/general/build.sh`
runs the checks of the PC/Pi build; `tools/gate.sh` is the full gate every change must pass (builds for
amd64, arm64, arm v7, mips, mipsle; tests, also under QEMU; race detector; static analysers; fuzzing; scans
for secrets and personal data). Router build: [`tools/router/`](tools/router/).

| Folder | Holds |
| :--- | :--- |
| `cmd/nmbd` | the program's entry, one file per build profile (full, router) |
| `internal/` | the components: probe, speed engines, storage, web server and UI, sandbox, status, logs |
| `spec/` | the behaviour as data (settings, formats, codes, texts) with test vectors |
| `packaging/` | systemd unit, sysusers file, ping-range helper |
| `docs/` | briefs per work package, command reference, manual, image records |
| `tools/` | build, gate, analysers, scans |

## How the project is developed

The work follows a plan of 82 work packages, kept in the Python version's repository
(`docs/NATIVE_WORK_PLAN.md`, `docs/DEPYTHONIZATION_ROADMAP.md`). Each package goes through a written brief, an
implementation, an independent verification that tries to break it, and the gate. Behaviour is fixed in
`spec/` first; every fault of the Python version found on the way is recorded in
[`KNOWN_PYTHON_FAULTS.md`](KNOWN_PYTHON_FAULTS.md) and gets a test. Progress: [`WORK_STATUS.md`](WORK_STATUS.md);
changes: [`CHANGELOG.md`](CHANGELOG.md).

## Licence

**MIT**, the same as the Python version: see [`LICENSE`](LICENSE). Nothing built into `nmbd` is under a copyleft
licence ([`docs/licensing/`](docs/licensing/PROPOSAL.md)). Programs the box only runs (for example `iperf3`,
`nft`, `pppd`) keep their own licences.
