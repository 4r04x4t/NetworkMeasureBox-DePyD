package store

// Code lists of F-04b 3.4 that the store checks before a write (3.3 point 3: codes, never words).
// The lists still to be written by their owners (bufferbloat grade, alert rule, link class) are
// not checked beyond their text rules until their spec/codes file exists.

// CodeList is one list of allowed stored values.
type CodeList struct {
	Name   string
	Values []string
}

// Has reports whether v is a value of the list.
func (l CodeList) Has(v string) bool {
	for _, x := range l.Values {
		if x == v {
			return true
		}
	}
	return false
}

// Check returns ErrInvalid naming the list when v is not in it.
func (l CodeList) Check(v string) error {
	if !l.Has(v) {
		return Invalid(l.Name)
	}
	return nil
}

// CheckOpt checks a set optional; unset is always allowed (NULL = unknown).
func (l CodeList) CheckOpt(o Opt[string]) error {
	if v, ok := o.Get(); ok {
		return l.Check(v)
	}
	return nil
}

// The lists (values exact, F-04b 3.4). Engine also has librespeed (M-17) and ndt7 (RT-SPD-2),
// which the native build measures with and F-04b 3.4 does not list yet (reported to M-04).
var (
	BoxMode        = CodeList{"box_mode", []string{"standalone", "mode_a", "mode_b"}}
	UplinkKind     = CodeList{"uplink_kind", []string{"ethernet", "pppoe", "wifi", "usb", "bridge", "passthrough", "lag"}}
	ISPPath        = CodeList{"isp_path", []string{"direct_pppoe", "direct_public", "direct_cgnat", "behind_router"}}
	SetupSource    = CodeList{"setup_source", []string{"recorded", "changed", "derived"}}
	StateSource    = CodeList{"network_state_source", []string{"recorded", "derived"}}
	Trigger        = CodeList{"trigger", []string{"schedule", "manual", "telegram", "web"}}
	SpeedStatus    = CodeList{"speed_status", []string{"ok", "skipped_busy", "error"}}
	Engine         = CodeList{"engine", []string{"ookla", "cloudflare", "fastcom", "rtr", "iperf3", "librespeed", "ndt7"}}
	ClientIPSource = CodeList{"client_ip_source", []string{"engine", "lookup", "socket", "local"}}
	Severity       = CodeList{"severity", []string{"debug", "info", "warn", "crit"}}
	TargetRole     = CodeList{"target_role", []string{"Public DNS", "Local Gateway", "ISP First Hop"}}
	PortProto      = CodeList{"proto", []string{"tcp", "udp"}}
	PortVerdict    = CodeList{"verdict", []string{"ok", "throttled", "blocked", "error"}}
	AlertState     = CodeList{"alert_state", []string{"firing", "resolved"}}
	ConnectionType = CodeList{"connection_type", []string{"fiber", "docsis", "xdsl", "fwa", "dialup", "satellite", "ethernet", "other"}}
	CTypeSource    = CodeList{"connection_type_source", []string{"declared", "measured"}}
	ISPNameSource  = CodeList{"isp_name_source", []string{"declared", "engine", "lookup"}}
	OutageCause    = CodeList{"outage_cause", []string{"all_targets_lost", "internet_lost_gateway_answers"}}
	DurationSource = CodeList{"duration_source", []string{"mono", "boottime", "wall_synced", "wall_uncertain"}}
	EndReason      = CodeList{"end_reason", []string{"ok", "failed", "stale_restart", "max_open"}}
	ZoneSource     = CodeList{"zone_source", []string{"setup", "user", "detected"}}
)

// OutageCauseText is the English cause text Python writes for each code (F-04b 3.4
// outage_cause; nmb/probe/engine.py@ad3758c, ProbeEngine._outage_state), kept in the Python
// column cause so Python's readers see what they always saw.
var OutageCauseText = map[string]string{
	"all_targets_lost":              "all probe targets unreachable",
	"internet_lost_gateway_answers": "internet targets unreachable while the local gateway answers",
}
