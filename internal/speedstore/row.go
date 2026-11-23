// Package speedstore is STORE-min of package SPD-1 (brief SPD-1 R13-R18, D5-D9): the speed test
// result rows as JSON lines whose members are the columns of F-04b 3.5.5, in a ring bounded by
// bytes under the run folder and mirrored to the USB data stick while it is mounted, and the
// usage counters of the speed tests in one state file. It stands in for C-02 (the row is the
// table's row, so the import is a mapping of members to columns) and for M-05's counters.
package speedstore

// Row is one speed test row (F-04b 3.5.5). A nil member is NULL: not measured, not known or not
// applicable (F-04b 3.3 point 2: never 0, never a placeholder). The JSON member names are the
// column names, and nothing else is written.
type Row struct {
	ID                   int64    `json:"id"`
	TS                   int64    `json:"ts"`
	Trigger              string   `json:"trigger"`
	Status               string   `json:"status"`
	ServerID             *int64   `json:"server_id,omitempty"`
	ServerName           *string  `json:"server_name,omitempty"`
	DownBps              *int64   `json:"down_bps,omitempty"`
	UpBps                *int64   `json:"up_bps,omitempty"`
	PingUs               *int64   `json:"ping_us,omitempty"`
	JitterUs             *int64   `json:"jitter_us,omitempty"`
	LossPct              *float64 `json:"loss_pct,omitempty"`
	ResultURL            *string  `json:"result_url,omitempty"`
	RawJSON              *string  `json:"raw_json,omitempty"`
	Error                *string  `json:"error,omitempty"`
	DownLoadedLatMs      *float64 `json:"down_loaded_lat_ms,omitempty"`
	UpLoadedLatMs        *float64 `json:"up_loaded_lat_ms,omitempty"`
	BufferbloatGrade     *string  `json:"bufferbloat_grade,omitempty"`
	BufferbloatDeltaMs   *float64 `json:"bufferbloat_delta_ms,omitempty"`
	ConnectionType       *string  `json:"connection_type,omitempty"`
	ClientIP             *string  `json:"client_ip,omitempty"`
	ClientIPv6           *string  `json:"client_ipv6,omitempty"`
	ServerHost           *string  `json:"server_host,omitempty"`
	ServerLocation       *string  `json:"server_location,omitempty"`
	ServerIP             *string  `json:"server_ip,omitempty"`
	Engine               string   `json:"engine"`
	Colo                 *string  `json:"colo,omitempty"`
	BoundIface           *string  `json:"bound_iface,omitempty"`
	BoundIP              *string  `json:"bound_ip,omitempty"`
	Retransmits          *int64   `json:"retransmits,omitempty"`
	TCPWindow            *string  `json:"tcp_window,omitempty"`
	CycleTS              *int64   `json:"cycle_ts,omitempty"`
	DurationMs           *int64   `json:"duration_ms,omitempty"`
	NMBVersion           *string  `json:"nmb_version,omitempty"`
	BoxMode              *string  `json:"box_mode,omitempty"`
	UplinkKind           *string  `json:"uplink_kind,omitempty"`
	ISPPath              *string  `json:"isp_path,omitempty"`
	SetupSource          *string  `json:"setup_source,omitempty"`
	ClientIPSource       *string  `json:"client_ip_source,omitempty"`
	ReasonCode           *string  `json:"reason_code,omitempty"`
	EngineVersion        *string  `json:"engine_version,omitempty"`
	BytesDown            *int64   `json:"bytes_down,omitempty"`
	BytesUp              *int64   `json:"bytes_up,omitempty"`
	StreamsDown          *int64   `json:"streams_down,omitempty"`
	StreamsUp            *int64   `json:"streams_up,omitempty"`
	IPVersion            *int64   `json:"ip_version,omitempty"`
	GateVisible          *int64   `json:"gate_visible,omitempty"`
	GatePeakKbps         *int64   `json:"gate_peak_kbps,omitempty"`
	CPUPeakPct           *float64 `json:"cpu_peak_pct,omitempty"`
	BoxUID               *string  `json:"box_uid,omitempty"`
	ClientIPCheckedTS    *int64   `json:"client_ip_checked_ts,omitempty"`
	ConnectionTypeSource *string  `json:"connection_type_source,omitempty"`
	ISPName              *string  `json:"isp_name,omitempty"`
	ISPNameSource        *string  `json:"isp_name_source,omitempty"`
	UserAgentCustom      *int64   `json:"user_agent_custom,omitempty"`
}

// Columns are the column names of F-04b 3.5.5 in the table's order; a test keeps Row's JSON
// names equal to them.
func Columns() []string {
	return []string{"id", "ts", "trigger", "status", "server_id", "server_name", "down_bps", "up_bps", "ping_us",
		"jitter_us", "loss_pct", "result_url", "raw_json", "error", "down_loaded_lat_ms", "up_loaded_lat_ms",
		"bufferbloat_grade", "bufferbloat_delta_ms", "connection_type", "client_ip", "client_ipv6", "server_host",
		"server_location", "server_ip", "engine", "colo", "bound_iface", "bound_ip", "retransmits", "tcp_window",
		"cycle_ts", "duration_ms", "nmb_version", "box_mode", "uplink_kind", "isp_path", "setup_source",
		"client_ip_source", "reason_code", "engine_version", "bytes_down", "bytes_up", "streams_down", "streams_up",
		"ip_version", "gate_visible", "gate_peak_kbps", "cpu_peak_pct", "box_uid", "client_ip_checked_ts",
		"connection_type_source", "isp_name", "isp_name_source", "user_agent_custom"}
}
