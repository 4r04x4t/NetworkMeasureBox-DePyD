//go:build !router

package store

// schema is the Python server's seven tables column for column (nmb/collector/server.py,
// constant SCHEMA and the columns function connect adds), so a Python collector's database
// opens here and this one opens in Python again. Native additions are additive only (brief
// S-13 6.3): received and upload_id on the stored rows, the tables upload_log, row_conflict and
// collector_meta, and an index for retention; the audit tables of native boxes (brief 7.3,
// B-1: audit, audit_chain, audit_conflict; rotated is 0 for the current streams and numbers
// the streams audit-rotate closed, so a rotated stream keeps its records).
const schema = `
CREATE TABLE IF NOT EXISTS box (
    box_uid TEXT PRIMARY KEY, box_name TEXT, case_id TEXT, isp_name TEXT, account_id TEXT,
    contract_down_mbps REAL, contract_up_mbps REAL, connection_type TEXT, app_version TEXT,
    token_name TEXT, source_ip TEXT, first_seen INTEGER, last_seen INTEGER, diagnostics_shared INTEGER DEFAULT 0,
    remote_allowed INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS box_case (
    box_uid TEXT NOT NULL, case_id TEXT NOT NULL, first_seen INTEGER, last_seen INTEGER,
    PRIMARY KEY (box_uid, case_id)
);
CREATE TABLE IF NOT EXISTS speedtest (
    box_uid TEXT NOT NULL, src_id INTEGER NOT NULL, ts INTEGER, trigger TEXT, status TEXT, engine TEXT,
    server_id INTEGER, server_name TEXT, server_host TEXT, server_location TEXT,
    down_bps INTEGER, up_bps INTEGER, ping_us INTEGER, jitter_us INTEGER, loss_pct REAL,
    down_loaded_lat_ms REAL, up_loaded_lat_ms REAL, bufferbloat_grade TEXT, connection_type TEXT,
    client_ip TEXT, client_ipv6 TEXT, result_url TEXT, error TEXT, bound_iface TEXT,
    cycle_ts INTEGER, duration_ms INTEGER, nmb_version TEXT, box_mode TEXT, client_ip_source TEXT, server_ip TEXT,
    uplink_kind TEXT, isp_path TEXT, setup_source TEXT,
    PRIMARY KEY (box_uid, src_id)
);
CREATE INDEX IF NOT EXISTS ix_speed_ts ON speedtest(box_uid, ts);
CREATE TABLE IF NOT EXISTS event (
    box_uid TEXT NOT NULL, src_id INTEGER NOT NULL, ts INTEGER, severity TEXT, source TEXT, kind TEXT, detail TEXT,
    PRIMARY KEY (box_uid, src_id)
);
CREATE INDEX IF NOT EXISTS ix_event_ts ON event(box_uid, ts);
CREATE TABLE IF NOT EXISTS command (
    id INTEGER PRIMARY KEY, box_uid TEXT NOT NULL, created INTEGER, kind TEXT, args TEXT,
    state TEXT DEFAULT 'queued', sent INTEGER, done INTEGER, ok INTEGER, result TEXT
);
CREATE INDEX IF NOT EXISTS ix_command_box ON command(box_uid, state);
CREATE TABLE IF NOT EXISTS diagnostics (
    box_uid TEXT NOT NULL, ts INTEGER NOT NULL, markdown TEXT, PRIMARY KEY (box_uid, ts)
);
CREATE TABLE IF NOT EXISTS ping_hour (
    box_uid TEXT NOT NULL, hour INTEGER NOT NULL, target TEXT NOT NULL, label TEXT,
    sent INTEGER, lost INTEGER, rtt_min_us INTEGER, rtt_avg_us INTEGER, rtt_max_us INTEGER, jitter_us INTEGER,
    PRIMARY KEY (box_uid, hour, target)
);
CREATE TABLE IF NOT EXISTS collector_meta (k TEXT PRIMARY KEY, v TEXT);
CREATE TABLE IF NOT EXISTS upload_log (
    id INTEGER PRIMARY KEY, received INTEGER NOT NULL, box_uid TEXT NOT NULL, token_name TEXT,
    source_ip TEXT, route TEXT NOT NULL, speedtests INTEGER, ping_hours INTEGER, events INTEGER,
    diagnostics INTEGER, corrected INTEGER, repeats INTEGER, refusal TEXT
);
CREATE INDEX IF NOT EXISTS ix_upload_box ON upload_log(box_uid, id);
CREATE TABLE IF NOT EXISTS row_conflict (
    id INTEGER PRIMARY KEY, box_uid TEXT NOT NULL, kind TEXT NOT NULL, src_id INTEGER NOT NULL, target TEXT,
    received INTEGER, upload_id INTEGER, row TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_conflict_box ON row_conflict(box_uid, kind, src_id);
CREATE TABLE IF NOT EXISTS audit (
    box_uid TEXT NOT NULL, chain TEXT NOT NULL, rotated INTEGER NOT NULL DEFAULT 0, seq INTEGER NOT NULL,
    received INTEGER NOT NULL, source_ip TEXT, line TEXT NOT NULL,
    PRIMARY KEY (box_uid, chain, rotated, seq)
);
CREATE TABLE IF NOT EXISTS audit_chain (
    box_uid TEXT NOT NULL, chain TEXT NOT NULL, rotated INTEGER NOT NULL DEFAULT 0, opened INTEGER NOT NULL,
    source_ip TEXT, first_seq INTEGER NOT NULL, last_seq INTEGER NOT NULL, last_hash TEXT, closed INTEGER,
    conflict_at INTEGER, refused INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (box_uid, chain, rotated)
);
CREATE TABLE IF NOT EXISTS audit_conflict (
    id INTEGER PRIMARY KEY, box_uid TEXT NOT NULL, chain TEXT NOT NULL, seq INTEGER NOT NULL,
    received INTEGER NOT NULL, source_ip TEXT, line TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_audit_conflict_box ON audit_conflict(box_uid, chain, seq);
`

// addedColumns are the columns added to a database that lacks them: the Python server's own
// later columns, then the native ones. Names and types are constants of this file only.
var addedColumns = []struct{ table, column, typ string }{
	{"box", "diagnostics_shared", "INTEGER DEFAULT 0"},
	{"box", "remote_allowed", "INTEGER DEFAULT 0"},
	{"speedtest", "cycle_ts", "INTEGER"}, {"speedtest", "duration_ms", "INTEGER"},
	{"speedtest", "nmb_version", "TEXT"}, {"speedtest", "box_mode", "TEXT"},
	{"speedtest", "client_ip_source", "TEXT"}, {"speedtest", "server_ip", "TEXT"},
	{"speedtest", "uplink_kind", "TEXT"}, {"speedtest", "isp_path", "TEXT"},
	{"speedtest", "setup_source", "TEXT"},
	{"box", "last_poll", "INTEGER"},
	{"box", "withdrawn_at", "INTEGER"},
	{"speedtest", "received", "INTEGER"}, {"speedtest", "upload_id", "INTEGER"},
	{"event", "received", "INTEGER"}, {"event", "upload_id", "INTEGER"},
	{"ping_hour", "received", "INTEGER"}, {"ping_hour", "upload_id", "INTEGER"},
	{"diagnostics", "received", "INTEGER"}, {"diagnostics", "upload_id", "INTEGER"},
	{"upload_log", "id_conflicts", "INTEGER"}, {"upload_log", "ping_replaced", "INTEGER"},
	{"upload_log", "log_lines", "INTEGER"}, {"upload_log", "audit_records", "INTEGER"},
	{"upload_log", "log_dropped", "INTEGER"},
}
