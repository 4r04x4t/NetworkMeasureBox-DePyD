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
