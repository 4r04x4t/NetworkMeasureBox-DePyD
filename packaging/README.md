# packaging/

Debian and OpenWrt packages and the images built from them. Filled by P-10 and P-11.

| File | Is |
| :--- | :--- |
| `systemd/nmbd.service` | the unit of the native measuring daemon of the full profile (P-10a); the tests of `internal/fulld` hold its rules |
| `sysusers.d/nmbd.conf` | the system user `nmbd` the unit runs as; id 372 is asked for |
| `nmbd-ping-range.sh` | install step, as root: gives the group of user `nmbd` the ping socket only when the kernel's default range gives it to nobody; never widens the range to everyone, never changes a range that was set; its cases are `tools/general/ping-range-cases.sh` |

Nothing here is installed by a script yet (P-11). The install order is: the binary to `/usr/bin/nmbd`,
`systemd-sysusers`, `nmbd-ping-range.sh`, then the unit. No file here names another unit of the box, a
packet filter or a file of its network set-up (`TestPackagingNeverTouchesSSH` holds that): installing the
package must never touch the remote access to the box. `nmbd --daemon` of the full build refuses to start
until `internal/sandbox` has seccomp allow lists for amd64, arm64 and arm (P-10a-1), so the unit is
not to be enabled before that.

## Ookla (full profile only, package M-10)

nmbd has no fork or exec under its seccomp filter, so Ookla's program is started only by
`nmb-ookla.service` (`/usr/bin/nmb-ookla --serve`, user `nmb-ookla`, socket
`/run/nmb-ookla/ookla.sock`, peer uid of `nmbd` only). Install steps, as root, after nmbd:

1. `install -m 0755 nmb-ookla /usr/bin/nmb-ookla`
2. `install -m 0644 sysusers.d/nmb-ookla.conf /usr/lib/sysusers.d/ && systemd-sysusers`
3. `install -d -o root -g root -m 0755 /var/lib/nmb-ookla /var/lib/nmb-ookla/1.2.0`
   (nmbd's filter refuses mkdir; `--ookla-install` uses these folders as they are and
   writes the program and `install.json` there, outside nmbd's own `/var/lib/nmbd`)
4. `install -m 0644 systemd/nmb-ookla.service /etc/systemd/system/ && systemctl daemon-reload`
5. `nmbd --ookla-accept` (the owner reads and accepts the terms), then `nmbd --ookla-install`
   (pinned download, SHA-256 checked, program and `install.json` root-owned read-only)
6. `systemctl enable --now nmb-ookla.service` (it refuses to start without the install record;
   systemd makes `/var/lib/nmb-ookla/home` owned by `nmb-ookla`, 0700)
7. add `ookla` to `speedtest.mixed_engines` if it should run in the mixed run (not by default).

From the web page instead of steps 5 and 6 (package TERMS): the owner page `/speed/engines`
shows the state (not accepted, accepted, installed, running). "I accept" (every point ticked,
the password again) writes the same record as `--ookla-accept`; "Install" asks the system
actions helper (below), which starts `nmb-ookla-install.service` (`nmbd --ookla-install` as
root: network, `ProtectSystem=strict`, writable only `/var/lib/nmb-ookla` and `/var/lib/nmbd`,
`CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER`; it makes the program folder when missing) and then
`systemctl enable --now nmb-ookla.service`; "Withdraw" removes the records at once and asks
the helper to `systemctl disable --now nmb-ookla.service` and start
`nmb-ookla-withdraw.service` (`nmbd --ookla-withdraw` as root, no network). Install steps:

1. `install -m 0644 systemd/nmb-ookla-install.service systemd/nmb-ookla-withdraw.service /etc/systemd/system/ && systemctl daemon-reload`
   (never enabled: only the helper starts them)
2. the system actions helper of package G1 (below) installed and its path unit enabled.

`tools/terms-harness.sh` runs the accept, install and withdraw code under both units' sandboxes.

## Network daemon (nmb-netd, general build)

nmbd holds no capability. The network work that needs `CAP_NET_ADMIN` (the `net.*` sysctls of
the Required and Basic profiles, the removal of NMB's own dead default routes) runs in
`nmb-netd.service` (`/usr/bin/nmb-netd --serve`, user `nmb-netd`, only `CAP_NET_ADMIN` and `CAP_NET_BIND_SERVICE` (the LAN DHCP server of router mode), socket
`/run/nmb-netd/netd.sock`, answers `status` to `nmbd` and root only). `nmbd --status` shows its
state as `netd_*` members. The LAN devices page (package G2) asks it with `lan.devices`,
`lan.scan` and `lan.scan_stop`: a neighbour-table read over netlink and, on request, one UDP
datagram to the discard port of each LAN address (private IPv4 subnets of /22 or narrower,
50 a second); no unit change, no new capability or address family. Install steps, as root:

1. `install -m 0755 nmb-netd /usr/bin/nmb-netd`
2. `install -m 0644 sysusers.d/nmb-netd.conf /usr/lib/sysusers.d/ && systemd-sysusers`
3. `install -m 0644 systemd/nmb-netd.service /etc/systemd/system/ && systemctl daemon-reload`
4. `systemctl enable --now nmb-netd.service`

With `wan_proto = pppoe` in router mode nmb-netd runs the PPPoE session itself (no pppd): discovery
on a packet socket of the WAN link, the session in the kernel through `/dev/ppp` (the unit's
`DeviceAllow` and `BindPaths`) and an `AF_PPPOX` socket; its link is `nmbppp0`. The kernel loads
`pppoe` and `ppp_generic` on first use; where module loading is off, load them at boot
(`/etc/modules-load.d/`). `/dev/ppp` is root's alone by default: install the rule that lets the `nmb-netd` group open it
(`install -m 0644 udev/60-nmb-netd-ppp.rules /etc/udev/rules.d/ && udevadm control --reload`, then reboot or
`chgrp nmb-netd /dev/ppp && chmod 0660 /dev/ppp`). The account is `[network] pppoe_user` and `pppoe_password` in root's
`nmb.conf`; the password is never logged.

## DNS blocker (nmb-adblock, general build)

`nmb-adblock.service` (`/usr/bin/nmb-adblock --serve`, user `nmb-adblock`, only `CAP_NET_BIND_SERVICE`)
answers DNS on port 53 of the LAN address while router mode runs, and nowhere else; in router mode the LAN
DHCP server hands out the box as DNS server, so install it together with nmb-netd. nmbd reaches it over
`/run/nmb-adblock/ctl.sock` (nmbd and root only). No list is enabled at first: `nmb-adblock lists` shows the
lists with their licence and terms, `nmb-adblock list-enable ID` enables one. Install steps, as root:

1. `install -m 0755 nmb-adblock /usr/bin/nmb-adblock`
2. `install -m 0644 sysusers.d/nmb-adblock.conf /usr/lib/sysusers.d/ && systemd-sysusers`
3. `install -m 0644 systemd/nmb-adblock.service /etc/systemd/system/ && systemctl daemon-reload`
4. `systemctl enable --now nmb-adblock.service`

## WireGuard server (nmb-wg, general build)

`nmb-wg.service` (`/usr/bin/nmb-wg --serve`, user `nmb-wg`, only `CAP_NET_ADMIN`) keeps the kernel WireGuard
link `nmbwg0` once the owner starts the server on the network page (or `nmb-wg start` as root). The kernel
module `wireguard` is loaded by the kernel on first use. nmbd reaches the service over `/run/nmb-wg/ctl.sock`
(nmbd and root only). It tells nmb-netd its port and ranges; nmb-netd then lets the VPN clients out to the
uplinks with masquerade and opens the WireGuard port when its packet filter is on, so install it together
with nmb-netd. Install steps, as root:

1. `install -m 0755 nmb-wg /usr/bin/nmb-wg`
2. `install -m 0644 sysusers.d/nmb-wg.conf /usr/lib/sysusers.d/ && systemd-sysusers`
3. `install -m 0644 systemd/nmb-wg.service /etc/systemd/system/ && systemctl daemon-reload`
4. `systemctl enable --now nmb-wg.service`

## OpenVPN server (nmb-ovpn, general build, packages N-14a, N-14b)

`nmb-ovpn.service` (`/usr/bin/nmb-ovpn --serve`, user `nmb-ovpn`, only `CAP_NET_ADMIN`, the device
`/dev/net/tun` only) is the controller of the OpenVPN server. It keeps the settings, the PKI (EC P-256 CA
of 10 years, server and client certificates of 825 days, tls-crypt key, CRL) and the client register in
`/var/lib/nmb-ovpn` (0700) and runs the distribution's `openvpn` program as its child while the server is
on, from a config it writes itself (no script hook, no plugin). The program is not part of the image:
install it with the package manager (`apt install openvpn`, `dnf install openvpn`); until then the status
says `not_installed`. A client's private key is printed into its profile once and never kept. nmbd and root
reach the controller over `/run/nmb-ovpn/ctl.sock`. nmb-netd opens the OpenVPN port and forwards and
masquerades the clients' range only while the server runs (table `nmb_ovpn`, package N-14b); the private
networks stay closed to the clients unless `lan_access` is on. netd must run for the server to be reachable.
Install steps, as root:

1. `install -m 0755 nmb-ovpn /usr/bin/nmb-ovpn`
2. `install -m 0644 sysusers.d/nmb-ovpn.conf /usr/lib/sysusers.d/ && systemd-sysusers`
3. `install -m 0644 systemd/nmb-ovpn.service /etc/systemd/system/ && systemctl daemon-reload`
4. `systemctl enable --now nmb-ovpn.service`
5. Python box only, before the first start: `systemctl stop nmb-ovpn`, then
   `nmb-ovpn import /var/lib/nmb/openvpn` takes the old CA, server certificate and tls-crypt key, so
   issued profiles keep working (their keys are not read), then `systemctl start nmb-ovpn`.
6. The web page `/vpn/openvpn` (owner only) starts and stops the server, changes its settings and adds and revokes clients; a new client's profile is downloaded once from the page. On the command line:
   `nmb-ovpn start`, `nmb-ovpn add NAME [HOST[:PORT]] > NAME.ovpn`, `nmb-ovpn delete NAME`, `nmb-ovpn status`.

## Telegram bot (nmb-bot, general build, package S-11g)

`nmb-bot.service` runs `/usr/bin/nmb-bot --daemon` as user `nmb-bot` (no capability, no
root) with nmbd's group, so it can reach nmbd's control socket; nmbd's peer table gives this user
the component `bot` (status.get, speed.results, probe.outages, speed.run_engine, speed.job). The token
lives in `/etc/nmb/bot-secret` (root:root, 0600); systemd hands the service a copy through
`LoadCredential=`. The bot is off until the file holds a token and a chat id. Its only writable place is
`/var/lib/nmb-bot` (StateDirectory, 0700): the chats' own languages. `[telegram] summary_hour` of
nmb.conf (default 8) is the hour of the daily summary; restart nmb-bot after changing it.

1. Install the binary: `install -m 0755 nmb-bot /usr/bin/nmb-bot`.
2. `install -m 0644 sysusers.d/nmb-bot.conf /usr/lib/sysusers.d/ && systemd-sysusers`.
3. `systemctl restart nmbd` (nmbd reads the bot's user at start).
4. `install -d -m 0755 /etc/nmb`, then `nmb-bot --set-secret` as root (stdin, no echo; end with Ctrl-D).
5. `install -m 0644 systemd/nmb-bot.service /etc/systemd/system/ && systemctl daemon-reload &&
   systemctl enable --now nmb-bot`.

## OONI runner (nmb-ooni, general build, package M-13)

`nmb-ooni.service` runs `/usr/bin/nmb-ooni --serve` as user `nmb-ooni` (no capability, no root,
`MemoryMax=512M`, `TasksMax=128`). It is the one place that holds and starts OONI's pinned
miniooni (v3.31.1, SHA-256 per machine in `internal/ooni/pins.go`); nmbd asks it over
`/run/nmb-ooni/ooni.sock` (nmbd's uid only). It does nothing until the owner accepts OONI's risks
on `/speed/engines`; then it downloads the program into `/var/lib/nmb-ooni/home` (StateDirectory,
0700). Uploading results to OONI is a separate tick of the consent, off by default. Withdrawing
deletes the consent and the program and stops a run in progress. Usually installed from
**System → Components** (part `ooni`).

Runs (slice 2): nmbd asks `run` (the page's **Run now**, `POST /api/ooni/run`, or the weekly slot
`ooni.schedule_cron`, default `30 3 * * 0`, Sunday 03:30 local time, only with the consent). The
service starts miniooni through the open file it hashed (`/proc/self/fd/N`) with `--yes`, and
`-n` unless the owner ticked uploading; one run at a time, at most 2 h (web_connectivity over
OONI's own list at most 30 min). Groups: websites (web_connectivity), im (whatsapp, telegram,
signal, facebook_messenger), middlebox (http_invalid_request_line,
http_header_field_manipulation), circumvention (tor, psiphon; never scheduled). Reports go to
`/var/lib/nmb-ooni/reports` (StateDirectory, 0750; files 0640, the newest 200 kept): the unit
runs with `Group=nmbd`, so nmbd reads them and nothing else of the service. miniooni uses the
box's own resolver (Python bound its own public resolver file; not copied).

1. `install -m 0755 nmb-ooni /usr/bin/nmb-ooni`.
2. `install -m 0644 sysusers.d/nmb-ooni.conf /usr/lib/sysusers.d/ && systemd-sysusers`.
3. `install -m 0644 systemd/nmb-ooni.service /etc/systemd/system/ && systemctl daemon-reload &&
   systemctl enable --now nmb-ooni`.

## Tailscale (general build, package TS-INSTALL)

For a box with no display, Tailscale is the way in. `tailscale/install-tailscale.sh` (root)
installs it from Tailscale's own package repository: apt on Debian, Ubuntu and Raspberry Pi OS
(by `VERSION_CODENAME`), dnf on Fedora, rpm-ostree on Fedora Atomic/Bazzite (layered: exit 3,
reboot, run it again), apk on Alpine and opkg on OpenWrt (their own signed feeds). The
repository key is fetched over https only and must have the pinned fingerprint
`2596A99EAAB33821893C0A79458CA832957F5868` (gpg; without gpg, the pinned sha256 of the key file);
anything else aborts before a package source is written. No script is piped to a shell. An
installed tailscaled is left as it is (a second run changes nothing but the operator). It
enables tailscaled and sets `nmbd` as its operator (the web page's changes need it); the
Tailscale host name stays the machine's own.

The first login without a display, least exposure first:

1. An auth key (one-off, from the Tailscale admin console): `install-tailscale.sh
   --authkey-file PATH` copies it to `/etc/nmb/tailscale-authkey` (root, 0600), or put it on the
   boot partition as `nmb-tailscale-authkey` (Raspberry Pi: `/boot/firmware`). Install
   `systemd/nmb-tailscale-key.service` (enabled): at boot it runs `nmbd --tailscale-key-login`
   (root, no capability, AF_UNIX only), which sends the key once to tailscaled's LocalAPI and
   overwrites and removes the file, also when the key was refused; only while tailscaled is not
   running is it kept for the next start. The key is never printed, logged or kept.
2. No key: as soon as tailscaled waits for a login, the login link is on the web page (Network,
   Tailscale), in `sudo nmbd --status` (root only: `tailscale: needs_login login=https://...`)
   and in the bot's `/tailscale` (the owner's private chat only).

Manual steps (the NMB installer does them with `--tailscale`, and by default when the machine
has no graphical session; `--no-tailscale` skips them):

1. `install -m 0644 systemd/nmb-tailscale-key.service /etc/systemd/system/ && systemctl
   daemon-reload && systemctl enable nmb-tailscale-key`.
2. `sh tailscale/install-tailscale.sh [--authkey-file PATH]`.

## Software update (general build, package P-02)

nmbd checks and fetches a release only when the owner asks (web page or `nmbd --update-check`,
`--update-apply`), verifies the Ed25519 signature and the SHA-256, and stages it in its own
`/var/lib/nmbd/update`. It never writes `/usr`. `nmb-update.path` sees the staged `ready` and
starts `nmb-update.service`, the root helper `/usr/lib/nmbd/nmb-update-apply`, which checks
everything again, keeps `/usr/bin/nmbd.previous`, installs the new binary, restarts nmbd and puts
the previous one back when nmbd is not healthy within 90 s. Until the owner's release key is in
the build (`go run ./tools/release-sign -howto`), every update is refused with "no release key".
Install steps, as root, after nmbd:

1. `install -d -o nmbd -g nmbd -m 0700 /var/lib/nmbd/update` (nmbd's filter refuses mkdir)
2. `install -d -m 0755 /usr/lib/nmbd && install -m 0755 nmb-update-apply /usr/lib/nmbd/`
3. `install -m 0644 systemd/nmb-update.path systemd/nmb-update.service /etc/systemd/system/`
4. `systemctl daemon-reload && systemctl enable --now nmb-update.path`

## Remote shell switch (general build, package P-16)

The owner turns the base's remote shell server on or off, and "keys only" on or off, on the
web page. nmbd writes a small request to `/var/lib/nmbd/remote/want`; `nmb-remote.path` starts
`nmb-remote.service`, the root helper `/usr/lib/nmbd/nmb-remote-apply`. It refuses "keys only"
while no login account has a key the server reads, writes one fixed drop-in, checks the server's
own test and effective settings (otherwise it removes the drop-in), switches the base's unit and
publishes the state in `/var/lib/nmb-remote/status.json`. A change that removes a way in must be
confirmed on the page within 300 s, or `nmb-remote-revert.timer` puts the previous state back.
Install steps, as root, after nmbd:

1. `install -d -o nmbd -g nmbd -m 0700 /var/lib/nmbd/remote` (nmbd's filter refuses mkdir)
2. `install -m 0755 nmb-remote-apply /usr/lib/nmbd/`
3. `install -m 0644 systemd/nmb-remote.path systemd/nmb-remote.service systemd/nmb-remote-revert.timer /etc/systemd/system/`
4. `systemctl daemon-reload && systemctl enable --now nmb-remote.path nmb-remote-revert.timer`

## System actions (general build, package G1)

The owner reboots the box, restarts NMB's own services and reads the task list, the journal and
the OS package update check on the `/system` page. nmbd writes a small request to
`/var/lib/nmbd/sysact/want`; `nmb-sysact.path` starts `nmb-sysact.service`, the root helper
`/usr/lib/nmbd/nmb-sysact-apply`. It does only what its allow lists name (reboot; restart of
`nmbd`, `nmb-netd`, `nmb-bot`, `nmb-adblock`, `nmb-ookla`, `nmb-wg`; tasks without command lines;
the journal of those units or the boot's warnings; the package check from the cached lists),
refuses a request older than 120 s or seen before, and publishes results in `/var/lib/nmb-sysact`
(0644). Install steps, as root, after nmbd:

1. `install -d -o nmbd -g nmbd -m 0700 /var/lib/nmbd/sysact` (nmbd's filter refuses mkdir)
2. `install -m 0755 nmb-sysact-apply /usr/lib/nmbd/`
3. `install -m 0644 systemd/nmb-sysact.path systemd/nmb-sysact.service /etc/systemd/system/`
4. `systemctl daemon-reload && systemctl enable --now nmb-sysact.path`

## Telegram bot page (general build, package BOT-WEB)

**System → Telegram bot** (`/system/telegram`, owner only) shows the bot's state and saves its
token and settings, pairs a chat, sends a test message and starts or stops the bot. nmbd writes a
small request to `/var/lib/nmbd/botact/want` and, for a new token, the token alone to
`/var/lib/nmbd/botact/token` (0600, nmbd's). `nmb-botact.path` starts `nmb-botact.service`, the
root helper `/usr/lib/nmbd/nmb-botact-apply`. It deletes the token file at once, gives the token
to `nmb-bot --set-secret` on standard input only, runs `nmb-bot --pair` and `--check`, and starts,
stops or restarts `nmb-bot.service`; nothing else. It refuses a request older than 120 s or seen
before and publishes `status.json` and `result.json` (0644, no token, no chat id) in
`/var/lib/nmb-botact`. Its unit has `CAP_DAC_READ_SEARCH CAP_DAC_OVERRIDE` (nmbd's token file),
the network (Telegram) and `/etc/nmb` writable. Install steps, as root, after nmbd and nmb-bot:

1. `install -d -o nmbd -g nmbd -m 0700 /var/lib/nmbd/botact` (nmbd's filter refuses mkdir)
2. `install -m 0755 nmb-botact-apply /usr/lib/nmbd/`
3. `install -m 0644 systemd/nmb-botact.path systemd/nmb-botact.service /etc/systemd/system/`
4. `systemctl daemon-reload && systemctl enable --now nmb-botact.path`
5. `install -m 0644 tmpfiles.d/nmb-helpers.conf /etc/tmpfiles.d/ && systemd-tmpfiles --create /etc/tmpfiles.d/nmb-helpers.conf`
   (the helpers' state folders before their first run; package BOT-LIVE)

## Optional parts (general build, package COMP)

**System → Components** (`/system/components`, owner only) lists the optional parts with their
state (not installed, installed, running, needs a restart) and installs, removes, switches on and
off: the iPerf3 client (distro package `iperf3`), the iPerf3 server, the Telegram bot, the ad
blocker, WireGuard, OpenVPN (with the distro package `openvpn`), the proxy and the Tailscale key
login (its `tailscale` program comes from `tailscale/install-tailscale.sh`). Ookla is installed
only on the terms page (`/speed/engines`, package TERMS). Install and remove ask for the owner's
password again. nmbd writes a small request to `/var/lib/nmbd/components/want`;
`nmb-components.path` starts `nmb-components.service`, the root helper
`/usr/lib/nmbd/nmb-components-apply`. It takes one catalog id (`internal/components`, copied for
the installer in `install/components.tsv`, a test keeps them equal) and one of install, remove,
enable, disable; it copies NMB's files from the kit `/usr/lib/nmbd/kit/{bin,units,sysusers}`
(on ostree `/usr/local/lib/nmbd/kit`, binaries to `/usr/local/bin`), runs `systemd-sysusers`,
`systemctl` on those units and `apt-get`, `dnf` or `rpm-ostree` with the fixed package names, by
exact argument lists, never a shell. A target that is a link, or a folder not root's or writable
by others, refuses the action. Every changed file is first copied to
`/var/backups/nmb-components/<time>-<id>-<action>/` (0700); every request gets a line in
`/var/lib/nmb-components/audit.log` (0600); the states are published in `state.json` (0644).
Removing keeps distro packages and system users. `tools/components-harness.sh` runs the helper's
tests under the unit's sandbox. `install/install.sh` does these steps (see "Install kit" below);
by hand, as root, after nmbd:

1. `install -d -o nmbd -g nmbd -m 0700 /var/lib/nmbd/components` (nmbd's filter refuses mkdir)
2. `install -m 0755 nmb-components-apply /usr/lib/nmbd/` and the kit below `/usr/lib/nmbd/kit/`
3. `install -m 0644 systemd/nmb-components.path systemd/nmb-components.service /etc/systemd/system/`
4. `systemctl daemon-reload && systemctl enable --now nmb-components.path`

The helper also takes `nmb-components-apply ACTION ID` on the command line (root): the two words
become the same request the page writes and go through the same checks, audit line and report
(exit 0 done, 3 refused, 1 failed, 2 not a catalog action). The installer uses this form.

## Install kit (general build, package COMP slice 2)

`install/` installs the general build on x86-64 and arm64 (tested: Ubuntu 26.04, Debian 13, Bazzite,
Fedora, AlmaLinux 10, RHEL 10). `DIR` holds the built binaries (`nmbd`, `nmb-components-apply` and the
parts' binaries: `nmb-bot`, `nmb-iperf3`, `nmb-adblock`, `nmb-wg`, `nmb-ovpn`, `nmb-proxy`).

- `sudo install/install.sh --bin-dir DIR (--components a,b | --recommended | --none) [--no-start]`:
  checks first (architecture and ELF of the binaries, seccomp, os-release, free space, id 372,
  port 8080, the ping range, port 22 listening, the tools) and changes nothing when one fails;
  then a backup and pre-install record in `/var/backups/nmb-install-<time>/`, nmbd and its unit,
  the kit `<lib>/kit/{bin,units,sysusers}` with every part whose files are in the kit
  (`<lib>` is `/usr/lib/nmbd`, on ostree `/usr/local/lib/nmbd` with binaries in `/usr/local/bin`
  and the units' paths rewritten), `nmb-components-apply` in `<lib>`, `nmb-components.path`/
  `.service`, `/var/lib/nmbd/components` (nmbd, 0700) and `/var/lib/nmb-components`; the base
  services exactly as their manual steps above (package INSTFIX2): the root helpers
  `nmb-sysact-apply`, `nmb-botact-apply`, `nmb-maint-apply`, `nmb-update-apply` in `<lib>` with
  their request folders `/var/lib/nmbd/{sysact,botact,maint,update}` (nmbd, 0700), units and
  enabled path/timer units; `nmb-netd` (binary, `sysusers.d/nmb-netd.conf` in `/usr/lib/sysusers.d`,
  `/etc/sysusers.d` on ostree, unit enabled and started); the Ookla runner `nmb-ookla` (binary,
  sysusers, `/var/lib/nmb-ookla{,/1.2.0}` root 0755, `nmb-ookla{,-install,-withdraw}.service`
  placed, never enabled: the owner accepts the terms on `/speed/engines`); and
  `tmpfiles.d/nmb-helpers.conf` with `systemd-tmpfiles --create`. A base binary missing from `DIR`
  is skipped with a warning. A rerun over an older record adds the new paths to that record so
  `uninstall.sh` removes them too. After the
  start it waits for nmbd to measure and checks port 22; a failure runs `uninstall.sh`. Then each
  chosen part goes through `nmb-components-apply install ID` and `enable ID` (as the web page);
  a refused part is listed and the exit is 4, nmbd keeps measuring. The bot is not switched on
  while `/etc/nmb/bot-secret` is missing: the run says it needs its token (System > Telegram bot),
  and the helper refuses that enable with `needs_secret`, not a failure. On a terminal without a
  choice option a checklist from `components.tsv` opens (recommended parts ticked); headless
  runs without one are refused. Ookla is chosen on its terms page only. The Tailscale part runs
  `tailscale/install-tailscale.sh` first when `tailscale` is missing. No password is asked or set:
  the web page's factory login is admin/admin with a forced change at the first login.
- `--dry-run` (any user) prints the checks and every command; `--root TREE` runs in a fake tree
  (tests; system commands are the test's stubs).
- `sudo install/enable.sh [--iperf-host HOST]` adds scheduled iPerf3 tests to nmb.conf once.
- `sudo install/update.sh --bin-dir DIR` replaces nmbd, the helper, the kit binaries and the
  installed parts' binaries (`/usr/local/bin` on ostree), keeps the old ones as `.previous` and
  puts them back when nmbd does not come up.
- `sudo install/uninstall.sh` removes the parts through the helper, then everything the install
  placed, and proves each recorded path is back to its pre-install state (distro packages stay).

The scripts only look at the remote login service (`systemctl is-active`, port 22); they never
change it, the packet filter or a network setting. Tests: `internal/components/installer_test.go`,
`installer_base_test.go` (fake tree, stub commands), `shellcheck -x packaging/install/*.sh`.

## Add-on checker (general build, package P-09s)

nmbd has no fork or exec under its filter, so theme files are checked by a throw-away
`nmbd --addon-check` that systemd starts per connection to `/run/nmb-addon-check/check.sock`
(owner `nmbd`, 0600). The service holds nothing: DynamicUser, no network, no file it may open,
64 MiB, 2 CPU seconds, 5 s, no core. Install steps, as root, after nmbd:

1. `install -m 0644 systemd/nmb-addon-check.socket 'systemd/nmb-addon-check@.service' /etc/systemd/system/ && systemctl daemon-reload`
2. `systemctl enable --now nmb-addon-check.socket`

Without it the appearance page refuses every upload with `check_failed` and shows the built-in look.

### Shipped add-on files (package ADDONS-FIX)

`install/install.sh` and `install/update.sh` copy the repository's `addons/theme/*` and
`addons/cli/*` to `<lib>/addons/{theme,cli}` (root, 0644; only regular files with an add-on
name, `.sig` beside a file is its signature). By hand: `install -d -m 0755 /usr/lib/nmbd/addons/{theme,cli}`
and `install -m 0644 addons/theme/* /usr/lib/nmbd/addons/theme/`, the same for `cli`.

- Themes: the AMOLED look is the only one built into nmbd. The seven colour themes and the two
  theme packages `classic-router` and `gaming-router` (layout, shapes) are files. /appearance lists
  them under "Available extensions"; Install sends the file through the same checker and
  signature rule as an upload (unsigned: "Not signed" and the "I trust this file" tick), then Use
  and Remove.
- CLI colour: plain by default. `NMB_CLI_COLORS=pastel-pink-blue nmbd --status` colours the
  status text with `<lib>/addons/cli/pastel-pink-blue.json` (root-owned, at most 8,192 bytes,
  format `nmb-cli-colors/1`); `NMB_COLOR_BG=dark|light` picks the variant. `NO_COLOR`, output that
  is not a terminal, `TERM` unset or `dumb`, and `--json` always give plain text. A scheme that
  cannot be used prints "colour scheme not used" on stderr and the text stays plain.

## iPerf3 server (general build, package G3c)

`nmb-iperf3.service` (`/usr/bin/nmb-iperf3 --serve`, user `nmb-iperf3`, no capability) is the box's own
iPerf3 server, off until the owner switches it on (`/speed/iperf`, or `nmb-iperf3 on` as root). While on
it serves TCP tests on port 5201 (one at a time, at most 120 s and 16 streams; UDP, bidirectional and
authenticated tests are refused with upstream's error numbers) to devices of the box's own private
networks only, and tells nmb-netd, which keeps the state in `/var/lib/nmb-netd/iperf3.json` and opens the
port on the owner's links (router mode: the LAN already reaches it, the WAN never). Install it together
with nmb-netd; the netd of an older build refuses the verb and the page shows the port state as refused.
nmbd reaches it over `/run/nmb-iperf3/ctl.sock` (nmbd and root only). Install steps, as root:

1. `install -m 0755 nmb-iperf3 /usr/bin/` and `install -m 0644 sysusers.d/nmb-iperf3.conf /usr/lib/sysusers.d/`
2. `systemd-sysusers && install -m 0644 systemd/nmb-iperf3.service /etc/systemd/system/`
3. `systemctl daemon-reload && systemctl enable --now nmb-iperf3` (it starts off), then `systemctl restart nmb-netd`
   so that netd reads the new user

## Packet capture (general build, package G7b/G7c)

The optional component `capture` (`/system/components`, off by default: not installed) is
`nmb-capture.path` and `nmb-capture.service` (`/usr/bin/nmb-capture`, user `nmb-capture`, group
`nmbd`). nmbd writes its request to `/var/lib/nmb-capture/want`; the path unit starts the oneshot
helper, whose only capability is `CAP_NET_RAW` (an `AF_PACKET` socket; nmbd never holds it). The helper
checks the request again: one of the box's own links (never loopback), at most 120 s and 20 MB, an
optional filter of a fixed set (host address, port, tcp/udp/icmp; no BPF text). It writes
`capture.pcap` and a live `status.json` (packets and bytes per protocol, renewed every second) with
mode 0640, group nmbd, in its folder (systemd's StateDirectory, 0770 `nmb-capture:nmbd`). nmbd hands the
file out once (`/network/capture`: POST with CSRF and the password checked again, never a GET) and
deletes it, or deletes it after an hour. `nmbd.service` has `ReadWritePaths=-/var/lib/nmb-capture`:
restart nmbd once after the component is installed so that it sees the folder. By hand, as root:

1. `install -m 0755 nmb-capture /usr/bin/` and `install -m 0644 sysusers.d/nmb-capture.conf /etc/sysusers.d/`
2. `systemd-sysusers && install -m 0644 systemd/nmb-capture.path systemd/nmb-capture.service /etc/systemd/system/`
3. `systemctl daemon-reload && systemctl enable --now nmb-capture.path && systemctl start nmb-capture.service`
   (makes the folder; with no request it does nothing), then `systemctl restart nmbd`

## Forward proxy (general build, package N-11p)

`nmb-proxy` is off until the owner turns it on and sets a user and password on the web page
(`/proxy`). It then listens on port 8443 of the box's owner network addresses (the LAN and AP
segments nmb-netd publishes in router mode), takes HTTP CONNECT to port 443 only (the owner may
add ports), refuses plain HTTP, and never connects to the box itself or a private or reserved
address. No capability. Install steps, as root:

1. `install -m 0755 nmb-proxy /usr/bin/` and `install -m 0644 sysusers.d/nmb-proxy.conf /usr/lib/sysusers.d/`
2. `systemd-sysusers && install -m 0644 systemd/nmb-proxy.service /etc/systemd/system/`
3. `systemctl daemon-reload && systemctl enable --now nmb-proxy`

## Maintenance (general build, package G6)

The owner's Maintenance page (System menu) shows the audit of the NMB services, free disk room,
time sync and DNS, the kernel tuning and a drivers report. nmbd writes a small request to
`/var/lib/nmbd/maint/want`; `nmb-maint.path` starts `nmb-maint.service`, the root helper
`/usr/lib/nmbd/nmb-maint-apply`, and `nmb-maint.timer` runs it every hour for the audit. It reads
the request as untrusted input and does only this: restart one NMB service of a fixed list
(never nmbd, never a unit of the base), write `net.*` kernel values of a fixed allow-list with
ranges (runtime only, nothing under `/etc`; the values before the first change are kept in
`/var/lib/nmb-maint/sysctl-backup.json` and put back on request; a reboot also gives the base's
values back), and read kernel messages and `/sys` for missing firmware and devices without a
driver (nothing is downloaded). It publishes `/var/lib/nmb-maint/status.json`. `nmbd --selftest`
prints the read-only checks of the daemon and of this audit (exit 1 when one fails).
`nmb-crashscan.timer` runs the same helper as `nmb-maint-apply --crashes` every 30 s
(`nmb-crashscan.service`, fewer rights than `nmb-maint.service`: no network, only `/var/lib/nmbd`
writable): it only reads the listed NMB units' journal for new crash traces, so a crash is on the
Crashes page within a minute even where `OnFailure=` of a restarting unit does not fire.
Install steps, as root, after nmbd:

1. `install -d -o nmbd -g nmbd -m 0700 /var/lib/nmbd/maint` (nmbd's filter refuses mkdir)
2. `install -m 0755 nmb-maint-apply /usr/lib/nmbd/`
3. `install -m 0644 systemd/nmb-maint.path systemd/nmb-maint.service systemd/nmb-maint.timer systemd/nmb-crashscan.service systemd/nmb-crashscan.timer /etc/systemd/system/`
4. `systemctl daemon-reload && systemctl enable --now nmb-maint.path nmb-maint.timer nmb-crashscan.timer`

## Traceroute (general build, package G3a)

The owner's Traceroute page (Network menu) runs inside nmbd: no new unit, no root helper, no
outside tool, no capability. UDP probes go out over an ordinary UDP socket and ICMP probes over
the same kind of ping socket the probe uses (the group range `nmbd-ping-range.sh` sets covers both
IPv4 and IPv6); the routers' answers come back through the socket's error queue (`IP_RECVERR`).
nmbd's seccomp filter now also allows the IPv6 ping socket and the options `IP_TTL`,
`IP_RECVERR`, `IPV6_UNICAST_HOPS` and `IPV6_RECVERR`; still no raw or packet socket. One trace
at a time, at most 64 hops, three probes a hop, one second per probe, three minutes in all.
Nothing to install beyond nmbd itself.

## Port check (general build, package G3b)

The owner's Port check page (Network menu) runs inside nmbd over ordinary outbound TCP
connections to a fixed table of public servers (1.1.1.1, 8.8.8.8, portquiz.net); no unit, helper,
capability or seccomp change. Nothing to install beyond nmbd itself.

## Results collector (nmb-collector, package S-13b)

A server of its own for a VPS or a home server, not part of nmbd and never in the router build.
Boxes running the Python version and native boxes upload their speed tests and ping hours to it
over HTTPS with the Python wire protocol (protocol 1, unchanged). `nmb-collector.service` runs
`/usr/bin/nmb-collector --data /var/lib/nmb-collector serve --port 8600` as user
`nmb-collector` (sysusers `nmb-collector.conf`): no capability, writes only its data folder
(StateDirectory, 0700; files 0600), makes no outgoing connection.

1. Install the binary and the unit: `install -m 0755 nmb-collector /usr/bin/nmb-collector`,
   `install -m 0644 packaging/systemd/nmb-collector.service /etc/systemd/system/`,
   `install -m 0644 packaging/sysusers.d/nmb-collector.conf /usr/lib/sysusers.d/`, then
   `systemd-sysusers` and `systemctl daemon-reload`.
2. Start it once so systemd makes the folder (`systemctl enable --now nmb-collector`).
3. Device keys, as root: `nmb-collector --data /var/lib/nmb-collector token-add shop-1` prints the
   key once (the file keeps only its SHA-256). One key holds one box; `--max-boxes N` for a shared
   one. `token-list`, `token-revoke NAME` (in effect within a quarter second, no restart; the
   name stays reserved and its boxes are refused).
4. TLS: `tls-set CERT KEY` uses your certificate (readable by `nmb-collector`; restart after).
   Without one the server makes a self-signed certificate in its folder; `fingerprint` prints its
   SHA-256 for the box owners. Plain HTTP only with `--plain` on a loopback address, for a TLS
   proxy on the same machine (then pass `--trust-proxy 127.0.0.1` so the per-address limits use
   the proxy's `X-Forwarded-For`).
5. Owner's pages: `nmb-collector --data /var/lib/nmb-collector set-password` as root (asks twice
   without echo; from a pipe it reads one line), then open `https://HOST:8600/` and
   log in as `admin`. Read only: box list and search, each box's speed tests with filters, a
   chart and the CSV export; 11 languages. 5 wrong logins in 15 minutes lock that address.

6. Operations: `serve --keep-days N` (retention, default keep all), `--quiet-hours N` (log a box
   silent that long, default 24). `backup FILE` (a checked 0600 copy, also while serving; it
   holds every box's data). `box-rebind UID KEY --yes`, `upload-remove UID (--upload ID | --from-address ADDR | --since TIME [--until TIME]) --yes` (also puts back the rows that waited under the ids it frees), `row-swap UID (speedtest | event) ID --yes` (exchanges a stored row with the row that arrived under its id with other content)
   (`--dry-run` first), `box-delete UID --yes`, `check` (what needs you; exit 1 with findings).
   A box's reports and events go 24 hours after its owner withdrew the consent. Below 1 GiB or a
   tenth free, uploads get 503 until there is room.
7. Self-signed certificate: give each box owner the `fingerprint` line; on the box set the
   collector address and `collector.fingerprint` (Network → Remote), so the box takes exactly
   that certificate.

Also part of the install kit: `install/install.sh --components collector` installs the binary, the
unit and the user (the service waits for a key and `set-password` to be useful).

Limits: 8 MiB a body, 64 MiB of bodies in memory, 4 decodes at once, 512 connections (32 per
address, IPv6 per /64), 20 requests without a valid key from one address lock it out for 10
minutes, 60 requests a minute per one-box key and 40 per box, 500,000 speed tests, 2,000,000 ping
hours and 200,000 events per box (then 507). A Python collector's `collector.json` and
`collector.db` open as they are (stop the Python service first).

## Command line (nmb-cli, general build, package GAPS-LAST)

`nmb-cli` is the optional part `cli` (recommended): one binary from the kit's `bin/`, no unit,
no user of its own. As root it uses nmbd's control socket and settings (`status`, `speed run`,
`speed cancel`, `speed results`, `outages`, `config list|get|set`); any other user reads through
the web API on `127.0.0.1:8080` with the web password on standard input. Reference:
[docs/cli/nmb-cli.md](../docs/cli/nmb-cli.md).
