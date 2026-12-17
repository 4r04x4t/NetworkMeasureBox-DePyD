# Testing

## Known limits

### S-02d speed settings API (general build)

- Nested groups `speedtest`/`iperf` in a `config.set` body are not served (400 `unknown_field`): S-01g's reader takes no object members (orchestrator decision 2026-12-03, M3).
- `iperf.auto_direction`, `speedtest.iperf3_interval_min`, `speedtest.daily_data_limit_mb` have no `api_name` in keys.json and are served under their F-04a names; `TestS02d_NamesFromKeysJSON` pins the list.
- Only the eight WebTable keys are settable; every other F-04a key (by API name, alias or F-04a name) is 403 `forbidden`.
- Tests: `go test ./internal/web/api/config/` (`TestS02d_*`, `FuzzS02d_ChangeSet`); server seams `TestP3_*`, `TestKindStrList`, `TestKindText`.

### S-02a status API (general build)

- Ping and outage figures for the 24 h window are served from the SQLite history store (`S-02y`, serving all 24 h outages without a 64-row cap); the `>64` outages `null` fallback applies only to `routerd`'s in-memory list when no SQLite history database is attached (or if pagination truncates past 65,536 rows).
- `line.since_ts` is seeded on startup from persistent outage and minute history when the SQLite history store is attached (resumed open outages for `down`, continuous recent measurement + latest closed outage end or earliest minute for `up`); without recent history it starts at when `nmbd` first observed the state, and a transition lasting under 1 s may be missed (polled once a second).
- `system_time_ms` is the wall time of the last build (at least once a minute), up to 60 s old; making it the request's time would mean work per request.
- `[probe]` settings (`targets`, `ping_interval_ms`, `outage_loss_seconds`, `socket_buffer_kb`, `batch_flush_sec`) are read from `/etc/nmb/nmb.conf` at `nmbd` startup (`Targets` are fixed until restart; the minute ring is keyed by target index `id = index + 1`; `label` absent).
- Absent on this build: Wi-Fi, clients, live traffic, port checks, chart, ISP, public address, `latest_script` (no M-10), `system_info.setup` (until C-11).
- Tests: `go test ./internal/web/api/status/` (`TestS02a_*`, `TestS02_*`); routerd hand-off `TestStatusFeedHandOff`.
