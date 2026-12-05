//go:build !router

package store

import "nmb/internal/collector/wire"

// The statements of the store. Values are always bound; the only names put into a text come
// from wire's fixed member table (correctionSQL). speedColumns is checked against that table
// by TestSpeedColumnsMatchWire.
const (
	speedColumns = "src_id, ts, trigger, status, engine, server_id, server_name, server_host, server_location, " +
		"down_bps, up_bps, ping_us, jitter_us, loss_pct, down_loaded_lat_ms, up_loaded_lat_ms, bufferbloat_grade, " +
		"connection_type, client_ip, client_ipv6, result_url, error, bound_iface, cycle_ts, duration_ms, " +
		"nmb_version, box_mode, client_ip_source, server_ip, uplink_kind, isp_path, setup_source"

	sqlSpeedInsert = "INSERT INTO speedtest (box_uid, " + speedColumns + ", received, upload_id) VALUES (" +
		"?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) " +
		"ON CONFLICT (box_uid, src_id) DO NOTHING"

	sqlPingUpsert = "INSERT INTO ping_hour (box_uid, hour, target, label, sent, lost, rtt_min_us, rtt_avg_us, " +
		"rtt_max_us, jitter_us, received, upload_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) " +
		"ON CONFLICT (box_uid, hour, target) DO UPDATE SET label = excluded.label, sent = excluded.sent, " +
		"lost = excluded.lost, rtt_min_us = excluded.rtt_min_us, rtt_avg_us = excluded.rtt_avg_us, " +
		"rtt_max_us = excluded.rtt_max_us, jitter_us = excluded.jitter_us, received = excluded.received, " +
		"upload_id = excluded.upload_id"

	sqlEventInsert = "INSERT INTO event (box_uid, src_id, ts, severity, source, kind, detail, received, upload_id) " +
		"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (box_uid, src_id) DO NOTHING"

	sqlReportLast   = "SELECT max(received) FROM diagnostics WHERE box_uid = ?"
	sqlReportInsert = "INSERT INTO diagnostics (box_uid, ts, markdown, received, upload_id) VALUES (?, ?, ?, ?, ?) " +
		"ON CONFLICT (box_uid, ts) DO NOTHING"
	sqlReportTrim = "DELETE FROM diagnostics WHERE box_uid = ? AND rowid NOT IN (SELECT rowid FROM diagnostics " +
		"WHERE box_uid = ? ORDER BY received DESC, ts DESC LIMIT ?)"

	sqlBoxToken   = "SELECT token_name FROM box WHERE box_uid = ?"
	sqlBoxExists  = "SELECT 1 FROM box WHERE box_uid = ?"
	sqlTokenBoxes = "SELECT count(*) FROM box WHERE token_name = ?" // #nosec G101 -- SQL text with a column name, not a credential
	sqlBoxUpsert  = "INSERT INTO box (box_uid, box_name, case_id, isp_name, account_id, contract_down_mbps, " +
		"contract_up_mbps, connection_type, app_version, token_name, source_ip, first_seen, last_seen, " +
		"diagnostics_shared, remote_allowed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?12, ?12, ?13, ?14) " +
		"ON CONFLICT (box_uid) DO UPDATE SET box_name = excluded.box_name, case_id = excluded.case_id, " +
		"isp_name = excluded.isp_name, account_id = excluded.account_id, " +
		"contract_down_mbps = excluded.contract_down_mbps, contract_up_mbps = excluded.contract_up_mbps, " +
		"connection_type = excluded.connection_type, app_version = excluded.app_version, " +
		"source_ip = excluded.source_ip, last_seen = excluded.last_seen, " +
		"withdrawn_at = CASE WHEN excluded.diagnostics_shared THEN NULL WHEN box.diagnostics_shared THEN excluded.last_seen " +
		"ELSE box.withdrawn_at END, " +
		"diagnostics_shared = excluded.diagnostics_shared, remote_allowed = excluded.remote_allowed"
	sqlCaseUpsert = "INSERT INTO box_case (box_uid, case_id, first_seen, last_seen) VALUES (?, ?, ?3, ?3) " +
		"ON CONFLICT (box_uid, case_id) DO UPDATE SET last_seen = excluded.last_seen"

	sqlCountSpeed = "SELECT count(*) FROM speedtest WHERE box_uid = ?"
	sqlCountPing  = "SELECT count(*) FROM ping_hour WHERE box_uid = ?"
	sqlCountEvent = "SELECT count(*) FROM event WHERE box_uid = ?"
	sqlTokenSpeed = "SELECT count(*) FROM speedtest WHERE box_uid IN (SELECT box_uid FROM box WHERE token_name = ?)" // #nosec G101 -- SQL text with a column name, not a credential
	sqlTokenPing  = "SELECT count(*) FROM ping_hour WHERE box_uid IN (SELECT box_uid FROM box WHERE token_name = ?)" // #nosec G101 -- SQL text with a column name, not a credential
	sqlTokenEvent = "SELECT count(*) FROM event WHERE box_uid IN (SELECT box_uid FROM box WHERE token_name = ?)"     // #nosec G101 -- SQL text with a column name, not a credential

	sqlUploadStart   = "INSERT INTO upload_log (received, box_uid, token_name, source_ip, route) VALUES (?, ?, ?, ?, ?)"
	sqlUploadRefusal = "UPDATE upload_log SET refusal = ? WHERE id = ?"
	sqlUploadCounts  = "UPDATE upload_log SET speedtests = ?, ping_hours = ?, events = ?, diagnostics = ?, " +
		"corrected = ?, repeats = ?, id_conflicts = ?, ping_replaced = ? WHERE id = ?"
)

// correctionSQL is the update of one correctable column; false for a member that is not one
// (the row's id and time are never corrected).
func correctionSQL(field int) (string, bool) {
	if field == wire.SpID || field == wire.SpTS {
		return "", false
	}
	name := wire.SpeedFieldName(field)
	if name == "" {
		return "", false
	}
	return "UPDATE speedtest SET " + name + " = ? WHERE box_uid = ? AND src_id = ?", true
}
