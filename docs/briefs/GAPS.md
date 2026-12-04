# Brief GAPS: features of the Python web page the native general build still lacks

Short brief (orchestrator 2026-12-04, package `pkg/GAPS` from `int/5`). No brief existed on any remote branch for
items 1-4 and 6 (searched `origin/*:docs/briefs` for `duckdns`, `factory`, `port_forward`); item 5 has the
accepted brief `S-13.md` section 8 (the S-12 client), and this file only states what of it is built here.
Python reference: `nmb/web/server.py`, `nmb/common/backup.py`, `nmb/netd/duckdns.py`,
`nmb/netd/port_forward.py`, `nmb/collector/client.py` (working tree of 2026-12-04).

Rules for every item: owner only (`server.RoleOwner`), CSRF by the server, secrets never in an answer, every
visible text in the 11 languages, nmbd never writes root's `nmb.conf`, no new capability, router build unchanged
(every new file `//go:build !router` or in a package the router build does not link).

## 1. Stored backups and factory reset

Python: `create_backup`/`list_backups`/`delete_backup` keep archives in a folder; `factory_reset` (confirm text
`RESET`, `keep_measurements`) writes the factory config and clears credentials.

Native design:

- **Stored backups.** Up to `MaxStored` = 5 archives in nmbd's state folder (`/var/lib/nmbd`, daemon user, files
  0600, statefile's checked atomic write), fixed slot names `backup-1.json` … `backup-5.json` (no directory
  listing, no name from the browser: the page names a slot number 1-5). An archive is made as the download is,
  **always without secrets** (root's secret values cut, `Redacted` filled): a copy that stays on the device must
  not widen where the secrets lie. A full set replaces the oldest. Routes: `GET /api/backup/stored` (slot,
  made_ts, bytes, parts), `POST /api/backup/stored/save`, `POST /api/backup/stored/get {slot}` (the archive, which
  the page downloads or feeds into the existing check/restore), `POST /api/backup/stored/delete {slot}`.
- **Factory reset.** `POST /api/backup/reset {current_password, confirm, history, stored}`: the password is asked
  again (`Confirm`, the same lock-out as the login), `confirm` must be the word `RESET` exactly (the same in
  every language, shown on the page). Always: the web override file is removed. `history` (default on in the
  page): the measurement history is erased **at the next start of nmbd** (a marker file `history-erase` in the
  state folder; at start, before anything is opened, nmbd removes the database files of `nmbd-db` in both its
  folders and the minute, outage and speed-result files of its state folder, then the marker). A live erase under
  the running writer, rollup and open outages is not done: it could leave half a state. `stored` (default off):
  the stored backups are removed too. Never touched: root's `nmb.conf`, the web login, the services' keys (bot,
  WireGuard, adblock) and their settings. Audit event `web_factory_reset`.

## 2. Dynamic DNS (Python `duckdns.*`)

Keys exist in `spec/config/keys.json` (owner N-16): `enabled`, `provider` (duckdns, dynv6), `domain`, `token`
(secret, `dyndns_token`), `update_interval_min` (1-1440), `custom_ip`, `custom_ipv6`, `ipv6_mode`.

Native design: the values are read from root's `nmb.conf` `[duckdns]`, and the page's values are kept in nmbd's
state file `dyndns.conf` (0600; the bot-settings pattern) which wins key by key; root's file is never written.
Every value passes the key's schema check (`value.Check`). The token is never answered: the page sees
`token_set: true|false` and an empty field keeps it. An updater goroutine in nmbd sends one HTTPS GET
(`https://www.duckdns.org/update?domains=…&token=…&ip=…` or `https://dynv6.com/api/update?zone=…&token=…&ipv4=…`)
each interval and on "update now"; TLS verified, no redirect followed, no proxy from the environment, 15 s
timeout, answer read up to 4 KiB, the URL (holding the token) never logged or returned. The public address sent is
`custom_ip` when set; otherwise none (the provider takes the request's source address; Python's three
"what is my IP" services are not asked, so no third party learns the box). IPv6 is sent only with
`ipv6_mode = custom`. State is data: `last_ts`, `result` (`ok`, `nochange`, `refused`, `unreachable`,
`bad_answer`, `not_configured`, `off`), `fails`. Owner-only section on a new page `/remote` ("Remote access";
the network page is being changed by another package, so the section lives on a page of its own). Interval
measured on the monotonic clock. Code: `internal/dyndns` (updater), `internal/web/api/ddns` (routes
`GET /api/dyndns`, `POST /api/dyndns/save`, `POST /api/dyndns/update`), `internal/fulld/dyndns.go` (store,
wiring). The updater runs while the web page is served. A factory reset removes `dyndns.conf` with the
override file.

## 3. Port forwarding and UPnP (router mode only)

Keys exist (owner N-11). Rules go to nmb-netd's firewall as a new owner-checked verb `firewall.forward.set` that
replaces the forward rule set, only in router mode; the rule check is R-PF / R-PF-LAN (LAN target, proto tcp/udp,
ports 1-65535, not the box's own ports). **UPnP IGD is not built**: no brief allows it and it lets any LAN device
open the owner's ports without asking (a known security risk). `port_forward.upnp` stays refused and is listed
open.

## 4. SSH toggle and log level

Python had `/api/system/ssh` (keys-only toggle through a root helper `nmb-helper ssh-keys-only`). The native
build has no root helper for sshd, and nmbd may not write `/etc`. Native: not built; listed open (status view needs
reading `/etc/ssh/sshd_config.d`, which is outside this package's scope). The log level (`logging.level`) is a
root-file key of C-03 applied live by the log package; a web control needs C-03's run-time level verb. Listed
open.

## 5. Collector upload client (S-12, brief `S-13.md` section 8)

Built here only if time allows; the binding rules are `S-13.md` 8.1-8.2. `share_diagnostics` and
`allow_remote_control` are **refused** in this form (no events, no report, no poll), as 8.3 asks before the
collector speed origin exists.

## 6. OpenVPN server, proxy, OONI

Not built. Open items:

- OpenVPN server (Python `openvpn.*`): a second VPN beside WireGuard, a root service with its own PKI; needs a
  brief of its own (keys, PKI in a service folder nmbd cannot read, firewall rules through netd).
- Proxy (Python `proxy.*`, an HTTP/SOCKS proxy for LAN clients): an open relay risk; needs a brief (bind LAN only,
  auth, logging policy).
- OONI (Python ran `ooniprobe` tests): a third-party engine with its own data upload and consent; needs a brief
  of the engine package kind (pinned version, licence, sandbox).
