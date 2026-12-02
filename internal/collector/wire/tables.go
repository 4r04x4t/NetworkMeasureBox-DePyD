package wire

// The tables below are read-only after start. Their order is the order of the Python client's
// rows (collector/client.py@ad3758c, constant SPEED_FIELDS and function build_payload), which is
// also the order of the index constants.

// The members of a speed row (SpeedRow.Vals).
const (
	SpID = iota
	SpTS
	SpTrigger
	SpStatus
	SpEngine
	SpServerID
	SpServerName
	SpServerHost
	SpServerLocation
	SpDownBps
	SpUpBps
	SpPingUs
	SpJitterUs
	SpLossPct
	SpDownLoadedLatMs
	SpUpLoadedLatMs
	SpBufferbloatGrade
	SpConnectionType
	SpClientIP
	SpClientIPv6
	SpResultURL
	SpError
	SpBoundIface
	SpCycleTS
	SpDurationMs
	SpNmbVersion
	SpBoxMode
	SpClientIPSource
	SpServerIP
	SpUplinkKind
	SpIspPath
	SpSetupSource
	NumSpeedFields
)

// The members of a ping hour (PingHour.Vals).
const (
	PhHour = iota
	PhTarget
	PhLabel
	PhSent
	PhLost
	PhRttMinUs
	PhRttAvgUs
	PhRttMaxUs
	PhJitterUs
	NumPingFields
)

// The members of an event (Event.Vals).
const (
	EvID = iota
	EvTS
	EvSeverity
	EvSource
	EvKind
	EvDetail
	NumEventFields
)

// The members of the object isp (Ingest.ISP).
const (
	IspName = iota
	IspAccountID
	IspContractDownMbps
	IspContractUpMbps
	IspConnectionType
	NumISPFields
)

// The members of the /api/ingest body.
const (
	inProtocol = iota
	inBoxUID
	inBoxName
	inCaseID
	inAppVersion
	inSentAt
	numHeadFields = 14
)

const (
	coCID = iota
	coID
	coField
	coValue
	numCorrectionFields
)

const (
	reID = iota
	reOK
	reMessage
	numResultFields
)

const (
	diTS = iota
	diMarkdown
	numDiagFields
)

const (
	flagShare = iota
	flagRemote
	numFlags
)

// The code lists (F-04b 3.4 on pkg/F-04@4ce2ae9; engine with every native engine, brief S-13 B-8).
var (
	codesTrigger     = []string{"schedule", "manual", "telegram", "web"}
	codesStatus      = []string{"ok", "skipped_busy", "error"}
	codesEngine      = []string{"ookla", "cloudflare", "fastcom", "rtr", "iperf3", "librespeed"}
	codesIPSource    = []string{"engine", "lookup", "socket", "local"}
	codesBoxMode     = []string{"standalone", "mode_a", "mode_b"}
	codesUplinkKind  = []string{"ethernet", "pppoe", "wifi", "usb", "bridge", "passthrough", "lag"}
	codesIspPath     = []string{"direct_pppoe", "direct_public", "direct_cgnat", "behind_router"}
	codesSetupSource = []string{"recorded", "changed", "derived"}
	codesSeverity    = []string{"debug", "info", "warn", "crit"}
)

var speedFields = []field{
	fID("id"), fMs("ts"), fCode("trigger", codesTrigger), fCode("status", codesStatus),
	fCode("engine", codesEngine), fInt("server_id", 0, maxCount), fText("server_name", 512),
	fText("server_host", 512), fText("server_location", 512), fInt("down_bps", 0, maxBps),
	fInt("up_bps", 0, maxBps), fUs("ping_us"), fUs("jitter_us"), fReal("loss_pct", 100),
	fReal("down_loaded_lat_ms", 60000), fReal("up_loaded_lat_ms", 60000),
	fText("bufferbloat_grade", 512), fText("connection_type", 512), fIP("client_ip"),
	fIP("client_ipv6"), fText("result_url", 512), fText("error", 512), fText("bound_iface", 512),
	fMs("cycle_ts"), fInt("duration_ms", 0, maxDuration), fText("nmb_version", 512),
	fCode("box_mode", codesBoxMode), fCode("client_ip_source", codesIPSource), fIP("server_ip"),
	fCode("uplink_kind", codesUplinkKind), fCode("isp_path", codesIspPath),
	fCode("setup_source", codesSetupSource),
}

var pingFields = []field{
	fMs("hour"), fText("target", 120), fText("label", 120), fCount("sent"), fCount("lost"),
	fUs("rtt_min_us"), fUs("rtt_avg_us"), fUs("rtt_max_us"), fUs("jitter_us"),
}

var eventFields = []field{
	fID("id"), fMs("ts"), fCode("severity", codesSeverity), fText("source", 40), fText("kind", 80),
	fText("detail", 2000),
}

var correctionFields = []field{
	fID("cid"), fID("id"), fText("field", maxNameBytes), fOther("value", tRaw),
}

var resultFields = []field{fID("id"), fOther("ok", tBool), fText("message", 2000)}

var ispFields = []field{
	fText("name", 120), fText("account_id", 80), fReal("contract_down_mbps", 100000),
	fReal("contract_up_mbps", 100000), fText("connection_type", 40),
}

var diagFields = []field{fMs("ts"), fOther("markdown", tRaw)}

var ingestFields = []field{
	{name: "protocol", typ: tInt, min: 1, max: 1, whole: true}, fOther("box_uid", tUID), fText("box_name", 80), fText("case_id", 80),
	fText("app_version", 40), fMs("sent_at"), fOther("isp", tISP), fList("speedtests", KindSpeed),
	fList("ping_hours", KindPing), fList("corrections", KindCorrection),
	fFlag("share_diagnostics", flagShare), fFlag("allow_remote_control", flagRemote),
	fList("events", KindEvent), fOther("diagnostics", tDiag),
}

var pollFields = []field{
	fOther("box_uid", tUID), fFlag("allow_remote_control", flagRemote),
	{name: "results", typ: tList, sub: KindResult, nullOK: true},
}

// rowFields is the table of each kind of row.
func rowFields(kind int) []field {
	switch kind {
	case KindSpeed:
		return speedFields
	case KindPing:
		return pingFields
	case KindCorrection:
		return correctionFields
	case KindEvent:
		return eventFields
	}
	return resultFields
}

// SpeedFieldName is the wire name of a speed row's member, "" for an index outside the row.
func SpeedFieldName(idx int) string {
	if idx < 0 || idx >= NumSpeedFields {
		return ""
	}
	return speedFields[idx].name
}
