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

**State 2026-12-04: built (port forwarding package), steps (a)-(d):**

- (a) `platform/linux/nft`: statement `DNAT` (`Rule.To`, `Rule.ToPort`): immediate address into register 1,
  port in network order into register 2, `nat` with type dnat, family ipv4, both ranges on those registers and
  flags map-ips|proto-specified (what the kernel dumps, so the read-back compares equal). Refused without
  `meta nfproto ipv4` and tcp/udp, with port 0 or a non-unicast target. Text `dnat ip to A:P`. netns: the sample
  table with a prerouting chain applies and verifies twice; a DNAT moves 8080 to 80, 8081 stays closed.
- (b) `internal/netd/firewall`: `nmb_nat` gets a `prerouting` nat chain (`PrioDstNAT`) only when the list is not
  empty: one rule per forward on each uplink (WAN and the PPPoE link). `CheckForwards`: at most 32, tcp/udp,
  ports 1-65535, no outside port twice, never a box port (SSH, the web port, DNS, DHCP/DHCPv6 client, iperf3, 80,
  443, NTP/udp, the VPN's port), target a unicast IPv4 host inside the LAN prefix, not the LAN address, the network
  or the broadcast. A VPN set later keeps its port: such a forward is left out of the table. netns: from the WAN,
  the forwarded port reaches the LAN host (it sees the WAN peer's address), another port stays closed, an empty
  list closes it again.
- (c) `internal/netdsvc`: verb `firewall.forward.set` (whole list), from root and nmbd's uid only (nmb-wg's uid is
  refused), strict JSON, the request limit raised from 512 to 4096 bytes for 32 rules. A list needs router mode
  (`not_router`) and the LAN plan (`no_lan`); a refusal names the rule's index; an empty list is always taken.
  netd keeps the list in `/var/lib/nmb-netd/port_forwards.json` (0600) and loads it at start.
- (d) nmbd: `port_forwards` in its state folder (0600), web area `internal/web/api/portfwd` (`GET
  /api/portforward`, `POST /api/portforward/save` with rules as "proto port address port", owner only, audited),
  section on `/remote` in 11 languages; netd's refusal marks the row. nmbd writes no firewall and gains no
  capability.

A factory reset sends an empty `firewall.forward.set` and removes the page's copy only when netd answers applied,
no code and 0 active; otherwise the reset's page part fails and the copy stays.

Verifier round (2 major, 3 minor): every step checks the kept forwards against the live LAN plan and the VPN's port
(`activeForwards`; a forward left out is in the status as `port_forwards_off` with `not_in_lan`, `no_lan` or
`vpn_port`), so a changed LAN, router mode entered again or a restart with the kept file never forwards off the
LAN; the `ct status dnat` accept from an uplink now also needs `oif` the LAN. The page saves and audits only a list
netd applied and kept. The verb and netd's file refuse a JSON member given twice (strictjson). Not done: UPnP (refused, see above); IPv6 pinholes; port ranges.

## 4. SSH toggle and log level

Python had `/api/system/ssh` (keys-only toggle through a root helper `nmb-helper ssh-keys-only`). The native
build has no root helper for sshd, and nmbd may not write `/etc`. Native: not built; listed open (status view needs
reading `/etc/ssh/sshd_config.d`, which is outside this package's scope). The log level (`logging.level`) is a
root-file key of C-03 applied live by the log package; a web control needs C-03's run-time level verb. Listed
open.

## 5. Collector upload client (S-12a, brief `S-13.md` sections 8 and 18)

**State 2026-12-04: S-12a built** (orchestrator: build it after merging S-13a). The wire library S-13a is merged
from `verify/S-13a-security-opus` (`pkg/S-13a-impl` d82357c with the fix round V-01..V-09 and the security
verifier's probe tests; the first verifier found no blocker and no major, the nine minors were fixed; the recheck's
verdict is not recorded in the session log). Its files only: `internal/collector/wire`, `spec/api/collector.json`,
`spec/meta/api-collector.schema.json`, `spec/vectors/collector`.

The client, `internal/collector/client` (general build only), follows 8.1-8.2 for speed rows (the `speedstore`
source, S-12a's scope):

- HTTPS only (an `http` address is refused when saved and when sent), TLS 1.2+, chain and name verified against
  the system roots, no proxy from the environment, no redirect followed (`redirect_refused`; the token never goes
  to another place), `Content-Length` always, `Expect: 100-continue` above 64 KiB with a 2 s wait, connect 10 s,
  headers 60 s, request 120 s, answer at most 1 MiB, keep-alive off.
- Body: the Python client's members in its order, compact JSON; 32 speed members by the wire's table; a value not
  measured is `null`; a code outside the wire's list, a number outside the wire's range or not finite is `null`
  (sending it would refuse the whole body); `client_ip`/`client_ipv6` are `""` (Q-O23); free text passes
  `internal/redact` (support profile, the collector token as a needle) and is cut to the wire's limit;
  `ping_hours`, `corrections` empty; `share_diagnostics` and `allow_remote_control` always `false`.
- Rounds: the first 30 s after the web page starts, then every `max(5, interval_min)` minutes, at once after a save;
  "send now" runs a round in the worker that ignores a hold. Up to 20 requests of up to 200 rows; a body over
  2 MiB or a 413 halves the batch; the cursor moves only on 200 with `ok: true`. 401/403 stop automatic rounds for
  24 h or until the address or token changes; 429/503 `Retry-After` (seconds, at most 24 h) holds.
- Status codes as data: `ok`, `off`, `not_configured`, `no_box_id`, `unreachable`, `token_refused`,
  `bound_to_other_token`, `refused`, `too_large`, `rate_limited`, `storage_refused`, `bad_answer`,
  `redirect_refused`, `store_unavailable` (the last two besides 8.2's list: no box id yet, rows or cursor not
  readable).
- Settings: root's `[collector]` with the page's `collector.conf` (nmbd's state folder, 0600) over it; the cursor
  `collector-cursor` holds the SHA-256 of address and token and the last row id, never the token; a new address or
  token starts from row 1 (the collector ignores known rows). `share_diagnostics`/`allow_remote_control` are
  refused from the page (`not_available`) and ignored from root's file (the page says so).
- Box id: `box_uid` in nmbd's state folder through `identity.Resolve` with a native box's facts (made once if
  missing, C-01 K2); Python's `/var/lib/nmb/box_uid` is not read here (its folder is the Python user's; P-13
  hands it over). Decision recorded: on the general build no other component resolves the id.
- Page: section on `/remote`; web area `internal/web/api/upload` (`GET /api/collector`, `POST
  /api/collector/save`, `POST /api/collector/send`). A factory reset removes `collector.conf` and the cursor, never
  the box id.
- Interop: the real Python collector (`nmb/collector/server.py serve --cert`) on loopback took 450 rows in three
  requests, a repeat as a heartbeat, and refused a wrong token as `token_refused` (manual run, made-up data).

Still open: S-12b (poll, commands; needs B-11), S-12c (events, corrections, ping hours from the SQL store; B-6),
the diagnostics report, the slim router client.

## 6. OpenVPN server, proxy, OONI

Not built. Open items:

- OpenVPN server (Python `openvpn.*`): a second VPN beside WireGuard, a root service with its own PKI; needs a
  brief of its own (keys, PKI in a service folder nmbd cannot read, firewall rules through netd).
- Proxy (Python `proxy.*`, an HTTP/SOCKS proxy for LAN clients): an open relay risk; needs a brief (bind LAN only,
  auth, logging policy).
- OONI (Python ran `ooniprobe` tests): a third-party engine with its own data upload and consent; needs a brief
  of the engine package kind (pinned version, licence, sandbox).
