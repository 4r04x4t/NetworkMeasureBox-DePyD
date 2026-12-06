package export

// Column policy (csv_export.py@7b7b05b:6-11): a published column never moves or changes, scripts
// read them by position; a new fact is appended at the end. The lists below are the frozen
// lists; spec/vectors/export/columns.json holds the same lists for both code bases (the
// spec/csv/ files of F-04 O-10 wait for their meta-schema, see the brief's notes).

// setupColumns are the four setup codes at the end of the ping, speed and outage rows
// (REQ-RM-0199).
func setupColumns() []string { return []string{"box_mode", "uplink_kind", "isp_path", "setup_source"} }

// PingColumns are the 19 columns of the per-minute ping CSV (csv_export.py@7b7b05b:130-135).
func PingColumns() []string {
	return append([]string{
		"timestamp_iso", "timestamp_ms", "target_id", "target_addr", "target_label",
		"sent", "lost", "loss_pct", "rtt_min_ms", "rtt_avg_ms", "rtt_p95_ms", "rtt_max_ms", "jitter_ms",
		"target_role", "time_zone",
	}, append(setupColumns(), localColumns()...)...)
}

// OldSpeedColumns is how many leading speed columns keep the order they had before 2026-11-10
// (REQ-RE-0296, tests/test_csv_exports.py@7b7b05b:15-19).
const OldSpeedColumns = 27

// SpeedColumns are the columns of the speed CSV: Python's 44 in their order
// (csv_export.py@7b7b05b:190-198), then the columns appended by the native build.
func SpeedColumns() []string {
	return []string{
		"timestamp_iso", "timestamp_ms", "trigger", "status", "engine", "colo", "connection_type",
		"client_ip", "client_ipv6", "isp_name", "down_mbps", "up_mbps", "down_pct_of_offered", "up_pct_of_offered",
		"ping_ms", "jitter_ms", "loss_pct",
		"bufferbloat_grade", "bufferbloat_delta_ms", "down_loaded_lat_ms", "up_loaded_lat_ms",
		"server_id", "server_name", "server_host", "server_location", "result_url", "error",
		"row_id", "time_zone", "cycle_time_iso", "duration_s", "bound_iface", "bound_ip", "retransmits",
		"tcp_window", "box_id", "nmb_version", "box_mode", "client_ip_source", "server_ip", "servers_all",
		"uplink_kind", "isp_path", "setup_source",
		// appended by R-02 (brief question 3): the ISP the engine saw for this row
		"isp_seen",
		// appended by SETUPCOL (owner 2026-12-06): the time in the box's own zone
		"time_local", "time_zone_local",
	}
}

// OutageColumns are the 14 columns of the outage CSV (csv_export.py@7b7b05b:360-361). The list
// is frozen here; its encoder is part R-02c.
func OutageColumns() []string {
	return append([]string{
		"outage_id", "start_time_iso", "end_time_iso", "start_ms", "end_ms", "duration_sec", "cause",
		"cause_kind", "counted_sec", "own_action_sec",
	}, append(setupColumns(), "start_time_local", "end_time_local", "time_zone_local")...)
}

// EventColumns are the 8 columns of the event CSV (csv_export.py@7b7b05b:403).
func EventColumns() []string {
	return []string{"event_id", "time_iso", "time_ms", "time_zone", "severity", "source", "kind", "detail", "time_local", "time_zone_local"}
}

// localColumns are the local time columns appended to a row with one time (owner 2026-12-06).
func localColumns() []string { return []string{"time_local", "time_zone_local"} }
