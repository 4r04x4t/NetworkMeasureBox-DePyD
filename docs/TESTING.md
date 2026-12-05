# Testing

## Known limits

### S-02d speed settings API (general build)

- Nested groups `speedtest`/`iperf` in a `config.set` body are not served (400 `unknown_field`): S-01g's reader takes no object members (orchestrator decision 2026-12-03, M3).
- `iperf.auto_direction`, `speedtest.iperf3_interval_min`, `speedtest.daily_data_limit_mb` have no `api_name` in keys.json and are served under their F-04a names; `TestS02d_NamesFromKeysJSON` pins the list.
- Only the eight WebTable keys are settable; every other F-04a key (by API name, alias or F-04a name) is 403 `forbidden`.
- Tests: `go test ./internal/web/api/config/` (`TestS02d_*`, `FuzzS02d_ChangeSet`); server seams `TestP3_*`, `TestKindStrList`, `TestKindText`.

### S-02a status API (general build)

- Ping figures cover only the minutes measured since nmbd started (up to 24 h, kept in memory); C-02's minute table replaces this (S-02x).
- More than 64 outages in 24 h (routerd keeps the newest 64 closed rows): `uptime_pct`, `outages_count` and `total_outage_sec` are null, never an undercount.
- `line.since_ts` after a restart of nmbd is when the restarted box first saw the state, not the real change; a state lasting under 1 s may be missed (polled once a second).
- `system_time_ms` is the wall time of the last build (at least once a minute), up to 60 s old; making it the request's time would mean work per request.
- Ping targets are fixed at nmbd's start; the minute ring is keyed by target index (id = index + 1). All targets count as line targets (no gateway role yet); `label` absent.
- Absent on this build: Wi-Fi, clients, live traffic, port checks, chart, ISP, public address, `latest_script` (no M-10), `system_info.setup` (until C-11).
- Tests: `go test ./internal/web/api/status/` (`TestS02a_*`, `TestS02_*`); routerd hand-off `TestStatusFeedHandOff`.

### GAPS-6 item 6: captive portal on the guest Wi-Fi link (NOT OFFERED yet)

State: detection and the "behind a captive portal" marking run on every box; the relay
(portal page in the sandboxed frame, the box's own form), the saved login and the automatic
re-login are **not offered**: netd answers `not_offered` and the Web UI says so. They are
switched on for a test only by the owner, as root on the box: `sudo touch /var/lib/nmb-netd/portal-trial`
(remove the file to switch them off again).

Tested so far (2026-12-05): unit tests with a stand-in portal (redirect, 204, page, RFC 8908
API, payment and CAPTCHA pages, the terms fingerprint, the sealed store, the whole flow of
check, page, send, saved login, expiry and automatic login), and on the Pi and the VPS that the
check reports "open" on a link with no portal. **Not yet tested on a real portal.**

To do before it is offered (roadmap 6B.6), each with the result written here:

| Portal | Expected | Result |
| :--- | :--- | :--- |
| accept-only (tick a box, press Connect) | detected; page shown without scripts; sent by the user; passed; the time it took logged | not tested |
| voucher / room number | as above; saved login sealed; automatic re-login after the session ends only with auto on and unchanged terms | not tested |
| paid | detected; payment page marked; nothing saved; no automatic login | not tested |
| a portal that needs scripts | the box shows the portal address and its own MAC; the user logs in from another device | not tested |
