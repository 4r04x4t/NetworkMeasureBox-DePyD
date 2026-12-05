-- NetworkMeasureBox native database, schema version 4 (contract F-04b 3.5; version 3 adds
-- wifi_sample, brief N-07a, version 4 ooni_measurement, package GAPS-LAST, each through the
-- store's migration from the version before).
-- Times are INTEGER milliseconds since 1970-01-01T00:00:00Z. Unknown is NULL, never 0.
-- Every column of the Python file (ad3758c) keeps its name, type and place; the columns new in
-- version 2 come last in their table, in the order a migration adds them, all nullable without
-- a DEFAULT. Additive only: a Python ad3758c connect() still opens and writes this file.
-- The page size, auto_vacuum, journal mode, application_id and user_version are set by the
-- store before this text runs (spec/db/pragmas in the brief, F-04b 3.2).

CREATE TABLE IF NOT EXISTS kv (
    k   TEXT PRIMARY KEY,
    v   TEXT NOT NULL,
    ts  INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS target (
    id      INTEGER PRIMARY KEY,
    addr    TEXT NOT NULL UNIQUE,
    label   TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    role    TEXT NOT NULL DEFAULT 'Public DNS',
    created_ts INTEGER,
    retired_ts INTEGER
);

CREATE TABLE IF NOT EXISTS ping_sample (
    ts        INTEGER NOT NULL,
    target_id INTEGER NOT NULL REFERENCES target(id),
    rtt_us    INTEGER,
    PRIMARY KEY (target_id, ts)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS ix_ping_ts ON ping_sample(ts);

CREATE TABLE IF NOT EXISTS ping_minute (
    ts        INTEGER NOT NULL,
    target_id INTEGER NOT NULL REFERENCES target(id),
    sent      INTEGER NOT NULL,
    lost      INTEGER NOT NULL,
    rtt_min   INTEGER, rtt_avg INTEGER, rtt_max INTEGER,
    rtt_p95   INTEGER,
    jitter_us INTEGER,
    PRIMARY KEY (target_id, ts)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS ix_ping_minute_ts ON ping_minute(ts);

CREATE TABLE IF NOT EXISTS speedtest (
    id          INTEGER PRIMARY KEY,
    ts          INTEGER NOT NULL,
    trigger     TEXT NOT NULL CHECK (trigger IN ('schedule','manual','telegram','web')),
    status      TEXT NOT NULL CHECK (status IN ('ok','skipped_busy','error')),
    server_id   INTEGER, server_name TEXT,
    down_bps    INTEGER, up_bps INTEGER,
    ping_us     INTEGER, jitter_us INTEGER, loss_pct REAL,
    result_url  TEXT,
    raw_json    TEXT,
    error       TEXT,
    down_loaded_lat_ms REAL,
    up_loaded_lat_ms REAL,
    bufferbloat_grade TEXT,
    bufferbloat_delta_ms REAL,
    connection_type TEXT,
    client_ip TEXT,
    client_ipv6 TEXT,
    server_host TEXT,
    server_location TEXT,
    engine TEXT DEFAULT 'ookla',
    colo TEXT,
    bound_iface TEXT,
    bound_ip TEXT,
    retransmits INTEGER,
    tcp_window TEXT,
    cycle_ts    INTEGER,
    duration_ms INTEGER,
    nmb_version TEXT,
    box_mode    TEXT,
    client_ip_source TEXT,
    server_ip   TEXT,
    uplink_kind TEXT,
    isp_path    TEXT,
    setup_source TEXT,
    reason_code TEXT,
    engine_version TEXT,
    bytes_down INTEGER,
    bytes_up INTEGER,
    streams_down INTEGER,
    streams_up INTEGER,
    ip_version INTEGER CHECK (ip_version IN (4,6)),
    gate_visible INTEGER CHECK (gate_visible IN (0,1)),
    gate_peak_kbps INTEGER,
    cpu_peak_pct REAL,
    box_uid TEXT,
    client_ip_checked_ts INTEGER,
    connection_type_source TEXT CHECK (connection_type_source IN ('declared','measured')),
    isp_name TEXT,
    isp_name_source TEXT CHECK (isp_name_source IN ('declared','engine','lookup')),
    user_agent_custom INTEGER CHECK (user_agent_custom IN (0,1))
);
CREATE INDEX IF NOT EXISTS ix_speedtest_ts ON speedtest(ts);

CREATE TABLE IF NOT EXISTS port_check (
    id          INTEGER PRIMARY KEY,
    ts          INTEGER NOT NULL,
    proto       TEXT NOT NULL CHECK (proto IN ('tcp','udp')),
    port        INTEGER NOT NULL,
    endpoint    TEXT NOT NULL,
    bps         INTEGER,
    baseline_bps INTEGER,
    ratio       REAL,
    verdict     TEXT NOT NULL CHECK (verdict IN ('ok','throttled','blocked','error'))
);
CREATE INDEX IF NOT EXISTS ix_port_check_ts ON port_check(ts);

CREATE TABLE IF NOT EXISTS event (
    id       INTEGER PRIMARY KEY,
    ts       INTEGER NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('debug','info','warn','crit')),
    source   TEXT NOT NULL,
    kind     TEXT NOT NULL,
    detail   TEXT,
    params   TEXT
);
CREATE INDEX IF NOT EXISTS ix_event_ts ON event(ts);
CREATE INDEX IF NOT EXISTS ix_event_kind_ts ON event(kind, ts);

CREATE TABLE IF NOT EXISTS outage (
    id        INTEGER PRIMARY KEY,
    start_ts  INTEGER NOT NULL,
    end_ts    INTEGER,
    cause     TEXT,
    box_mode  TEXT,
    uplink_kind TEXT,
    isp_path  TEXT,
    setup_source TEXT,
    cause_code TEXT,
    duration_ms INTEGER,
    duration_source TEXT
);
CREATE INDEX IF NOT EXISTS ix_outage_start ON outage(start_ts);

CREATE TABLE IF NOT EXISTS iface_stat (
    ts       INTEGER NOT NULL,
    iface    TEXT NOT NULL,
    rx_bps   INTEGER NOT NULL,
    tx_bps   INTEGER NOT NULL,
    PRIMARY KEY (iface, ts)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS alert (
    id      INTEGER PRIMARY KEY,
    ts      INTEGER NOT NULL,
    rule    TEXT NOT NULL,
    state   TEXT NOT NULL CHECK (state IN ('firing','resolved')),
    message TEXT
);
CREATE INDEX IF NOT EXISTS ix_alert_rule_ts ON alert(rule, ts);

INSERT OR IGNORE INTO target(id, addr, label) VALUES
    (1, '1.1.1.1',         'Cloudflare'),
    (2, '8.8.8.8',         'Google'),
    (3, '9.9.9.9',         'Quad9'),
    (4, '185.222.222.222', 'DNS.SB');

CREATE TABLE IF NOT EXISTS own_action (
    id       INTEGER PRIMARY KEY,
    start_ts INTEGER NOT NULL,
    end_ts   INTEGER,
    kind     TEXT NOT NULL,
    source   TEXT NOT NULL,
    detail   TEXT,
    end_reason TEXT
);
CREATE INDEX IF NOT EXISTS ix_own_action_start ON own_action(start_ts);

CREATE TABLE IF NOT EXISTS network_state (
    id          INTEGER PRIMARY KEY,
    ts          INTEGER NOT NULL,
    box_mode    TEXT,
    iface       TEXT,
    uplink_kind TEXT,
    isp_path    TEXT,
    source      TEXT NOT NULL,
    detail      TEXT
);
CREATE INDEX IF NOT EXISTS ix_network_state_ts ON network_state(ts);

CREATE TABLE IF NOT EXISTS speedtest_correction (
    id          INTEGER PRIMARY KEY,
    speedtest_id INTEGER NOT NULL,
    field       TEXT NOT NULL,
    old_value   TEXT,
    new_value   TEXT,
    reason      TEXT NOT NULL,
    ts          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_speedtest_correction_row ON speedtest_correction(speedtest_id);

CREATE TABLE IF NOT EXISTS time_zone_history (
    id     INTEGER PRIMARY KEY,
    ts     INTEGER NOT NULL,
    zone   TEXT NOT NULL,
    source TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_time_zone_history_ts ON time_zone_history(ts);

CREATE TABLE IF NOT EXISTS schema_history (
    id           INTEGER PRIMARY KEY,
    ts           INTEGER NOT NULL,
    from_version INTEGER,
    to_version   INTEGER NOT NULL,
    from_app     TEXT NOT NULL,
    nmb_version  TEXT,
    detail       TEXT
);

-- Version 3 (brief N-07a): the Wi-Fi link beside the probe, one row a minute per station
-- interface. No network name and no hardware address (BSSID) are stored.
CREATE TABLE IF NOT EXISTS wifi_sample (
    ts             INTEGER NOT NULL,
    iface          TEXT NOT NULL,
    signal_dbm     INTEGER NOT NULL,
    signal_avg_dbm INTEGER,
    tx_kbps        INTEGER,
    rx_kbps        INTEGER,
    freq_mhz       INTEGER,
    PRIMARY KEY (iface, ts)
) WITHOUT ROWID;

-- Version 4 (package GAPS-LAST): OONI's measurements, one row per line of a run's reports, kept
-- 90 days. The probe's network (ASN, country) as OONI saw it; never an address of the box.
CREATE TABLE IF NOT EXISTS ooni_measurement (
    id         INTEGER PRIMARY KEY,
    run_id     TEXT NOT NULL,
    seq        INTEGER NOT NULL,
    ts         INTEGER NOT NULL,
    test       TEXT NOT NULL,
    input      TEXT,
    outcome    TEXT NOT NULL,
    category   TEXT,
    asn        TEXT,
    cc         TEXT,
    UNIQUE (run_id, seq)
);
CREATE INDEX IF NOT EXISTS ooni_measurement_ts ON ooni_measurement(ts);
