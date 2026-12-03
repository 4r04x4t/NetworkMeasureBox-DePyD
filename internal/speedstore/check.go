package speedstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"

	"nmb/internal/netx"
	"nmb/internal/statefile/strictjson"
)

// ErrBadRow is the error of a row that breaks the contract of F-04b 3.5.5.
var ErrBadRow = errors.New("speedstore: row refused")

// textKind is how a text column is checked.
type textKind int

const (
	textFree      textKind = iota // cut to the limit; control characters but TAB and LF become U+FFFD
	textPlain                     // cut to the limit; any control character refuses the row
	textPrintable                 // printable ASCII only, at most the limit, else refused
	textCode                      // one value of the list
	textPublic4                   // a public IPv4 literal (KF-0036), else refused
	textPublic6                   // a public IPv6 literal in RFC 5952 form
	textIP                        // an IP literal
	textLink                      // an interface name (F-04a 3.3 ifname)
	textJSON                      // one JSON object, at most the limit
)

// textCol is one text column's rule.
type textCol struct {
	name  string
	at    func(*Row) **string
	kind  textKind
	limit int
	codes []string
}

// Code lists of F-04b 3.4 the row uses.
func triggers() []string { return []string{"schedule", "manual", "telegram", "web"} }
func statuses() []string { return []string{"ok", "skipped_busy", "error"} }
func engines() []string {
	return []string{"ookla", "cloudflare", "fastcom", "rtr", "iperf3", "librespeed"}
}

// textCols are the text columns with their limits (F-04b 3.5.5, 3.3 point 6, 3.4).
//
//nmb:allow-long one line per column
func textCols() []textCol {
	return []textCol{
		{name: "server_name", at: func(r *Row) **string { return &r.ServerName }, kind: textPlain, limit: 256},
		{name: "result_url", at: func(r *Row) **string { return &r.ResultURL }, kind: textPrintable, limit: 2048},
		{name: "raw_json", at: func(r *Row) **string { return &r.RawJSON }, kind: textJSON, limit: maxLineBytes},
		{name: "error", at: func(r *Row) **string { return &r.Error }, kind: textFree, limit: 1000},
		{name: "bufferbloat_grade", at: func(r *Row) **string { return &r.BufferbloatGrade }, kind: textCode, codes: []string{"A+", "A", "B", "C", "D", "F"}},
		{name: "connection_type", at: func(r *Row) **string { return &r.ConnectionType }, kind: textCode,
			codes: []string{"fiber", "docsis", "xdsl", "fwa", "dialup", "satellite", "ethernet", "other"}},
		{name: "client_ip", at: func(r *Row) **string { return &r.ClientIP }, kind: textPublic4},
		{name: "client_ipv6", at: func(r *Row) **string { return &r.ClientIPv6 }, kind: textPublic6},
		{name: "server_host", at: func(r *Row) **string { return &r.ServerHost }, kind: textPlain, limit: 256},
		{name: "server_location", at: func(r *Row) **string { return &r.ServerLocation }, kind: textPlain, limit: 256},
		{name: "server_ip", at: func(r *Row) **string { return &r.ServerIP }, kind: textIP},
		{name: "colo", at: func(r *Row) **string { return &r.Colo }, kind: textPrintable, limit: 16},
		{name: "bound_iface", at: func(r *Row) **string { return &r.BoundIface }, kind: textLink},
		{name: "bound_ip", at: func(r *Row) **string { return &r.BoundIP }, kind: textIP},
		{name: "tcp_window", at: func(r *Row) **string { return &r.TCPWindow }, kind: textPrintable, limit: 32},
		{name: "nmb_version", at: func(r *Row) **string { return &r.NMBVersion }, kind: textPrintable, limit: 40},
		{name: "box_mode", at: func(r *Row) **string { return &r.BoxMode }, kind: textCode, codes: []string{"standalone", "mode_a", "mode_b"}},
		{name: "uplink_kind", at: func(r *Row) **string { return &r.UplinkKind }, kind: textCode,
			codes: []string{"ethernet", "pppoe", "wifi", "usb", "bridge", "passthrough", "lag"}},
		{name: "isp_path", at: func(r *Row) **string { return &r.ISPPath }, kind: textCode,
			codes: []string{"direct_pppoe", "direct_public", "direct_cgnat", "behind_router"}},
		{name: "setup_source", at: func(r *Row) **string { return &r.SetupSource }, kind: textCode, codes: []string{"recorded", "changed", "derived"}},
		{name: "client_ip_source", at: func(r *Row) **string { return &r.ClientIPSource }, kind: textCode, codes: []string{"engine", "lookup", "socket", "local"}},
		{name: "reason_code", at: func(r *Row) **string { return &r.ReasonCode }, kind: textPrintable, limit: 64},
		{name: "engine_version", at: func(r *Row) **string { return &r.EngineVersion }, kind: textPrintable, limit: 64},
		{name: "box_uid", at: func(r *Row) **string { return &r.BoxUID }, kind: textPrintable, limit: 64},
		{name: "connection_type_source", at: func(r *Row) **string { return &r.ConnectionTypeSource }, kind: textCode, codes: []string{"declared", "measured"}},
		{name: "isp_name", at: func(r *Row) **string { return &r.ISPName }, kind: textPlain, limit: 128},
		{name: "isp_name_source", at: func(r *Row) **string { return &r.ISPNameSource }, kind: textCode, codes: []string{"declared", "engine", "lookup"}},
	}
}

// intCol is one whole-number column with its range.
type intCol struct {
	name   string
	at     func(*Row) *int64
	lo, hi int64
}

//nmb:allow-long one line per column
func intCols() []intCol {
	const anyPos = math.MaxInt64
	return []intCol{
		{"server_id", func(r *Row) *int64 { return r.ServerID }, math.MinInt64, anyPos},
		{"down_bps", func(r *Row) *int64 { return r.DownBps }, 0, anyPos},
		{"up_bps", func(r *Row) *int64 { return r.UpBps }, 0, anyPos},
		{"ping_us", func(r *Row) *int64 { return r.PingUs }, 0, anyPos},
		{"jitter_us", func(r *Row) *int64 { return r.JitterUs }, 0, anyPos},
		{"retransmits", func(r *Row) *int64 { return r.Retransmits }, 0, anyPos},
		{"cycle_ts", func(r *Row) *int64 { return r.CycleTS }, 0, anyPos},
		{"duration_ms", func(r *Row) *int64 { return r.DurationMs }, 0, anyPos},
		{"bytes_down", func(r *Row) *int64 { return r.BytesDown }, 0, anyPos},
		{"bytes_up", func(r *Row) *int64 { return r.BytesUp }, 0, anyPos},
		{"streams_down", func(r *Row) *int64 { return r.StreamsDown }, 1, anyPos},
		{"streams_up", func(r *Row) *int64 { return r.StreamsUp }, 1, anyPos},
		{"gate_visible", func(r *Row) *int64 { return r.GateVisible }, 0, 1},
		{"gate_peak_kbps", func(r *Row) *int64 { return r.GatePeakKbps }, 0, anyPos},
		{"client_ip_checked_ts", func(r *Row) *int64 { return r.ClientIPCheckedTS }, 0, anyPos},
		{"user_agent_custom", func(r *Row) *int64 { return r.UserAgentCustom }, 0, 1},
	}
}

// Prepare cuts the free text columns to their limits, then checks the row: the codes of
// trigger, status and engine, every column's form and range, reason_code absent on ok rows,
// ip_version 4 or 6, no measured value on a skipped or failed row except a partial one (package
// M-04a). The id is the store's and not checked.
func (r *Row) Prepare() error {
	if !slices.Contains(triggers(), r.Trigger) || !slices.Contains(statuses(), r.Status) || !slices.Contains(engines(), r.Engine) {
		return fmt.Errorf("%w: trigger, status or engine is not a code", ErrBadRow)
	}
	if r.TS < 0 {
		return fmt.Errorf("%w: ts", ErrBadRow)
	}
	for _, c := range textCols() {
		if err := c.prepare(r); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrBadRow, c.name, err)
		}
	}
	for _, c := range intCols() {
		if v := c.at(r); v != nil && (*v < c.lo || *v > c.hi) {
			return fmt.Errorf("%w: %s out of range", ErrBadRow, c.name)
		}
	}
	return r.checkRest()
}

func (r *Row) checkRest() error {
	if r.IPVersion != nil && *r.IPVersion != 4 && *r.IPVersion != 6 {
		return fmt.Errorf("%w: ip_version", ErrBadRow)
	}
	if err := r.checkFloats(); err != nil {
		return err
	}
	if r.Status == "ok" && r.ReasonCode != nil {
		return fmt.Errorf("%w: an ok row has no reason_code", ErrBadRow)
	}
	if r.Status != "ok" && r.ReasonCode == nil {
		return fmt.Errorf("%w: a %s row needs a reason_code", ErrBadRow, r.Status)
	}
	if r.Status != "ok" && r.measured() && !r.partial() {
		return fmt.Errorf("%w: a %s row carries no measured value", ErrBadRow, r.Status)
	}
	return nil
}

// checkFloats: percentages within 0..100, latencies finite.
func (r *Row) checkFloats() error {
	for name, v := range map[string]*float64{"loss_pct": r.LossPct, "cpu_peak_pct": r.CPUPeakPct} {
		if v != nil && (math.IsNaN(*v) || *v < 0 || *v > 100) {
			return fmt.Errorf("%w: %s", ErrBadRow, name)
		}
	}
	for name, v := range map[string]*float64{"down_loaded_lat_ms": r.DownLoadedLatMs, "up_loaded_lat_ms": r.UpLoadedLatMs,
		"bufferbloat_delta_ms": r.BufferbloatDeltaMs} {
		if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
			return fmt.Errorf("%w: %s", ErrBadRow, name)
		}
	}
	return nil
}

// reasonPartial is the reason of an error row that keeps its measured direction (M-04 3.6.1; the
// rule of M-04 B1 for F-04b K-b2/K-b3, taken by package M-04a).
const reasonPartial = "partial"

// partial: an error row with reason partial, which keeps the values of the direction it measured.
func (r *Row) partial() bool {
	return r.Status == "error" && r.ReasonCode != nil && *r.ReasonCode == reasonPartial
}

// measured: the row holds a measured value (a skipped or failed row may not, F-04b 3.5.5).
func (r *Row) measured() bool {
	return r.DownBps != nil || r.UpBps != nil || r.PingUs != nil || r.JitterUs != nil || r.LossPct != nil ||
		r.DownLoadedLatMs != nil || r.UpLoadedLatMs != nil
}

func (c textCol) prepare(r *Row) error {
	p := c.at(r)
	if *p == nil {
		return nil
	}
	v, err := c.check(**p)
	if err != nil {
		return err
	}
	*p = &v
	return nil
}

var errForm = errors.New("not of its form")

// check gives the value to store or refuses it.
func (c textCol) check(v string) (string, error) {
	switch c.kind {
	case textFree:
		return cutRunes(replaceControls(v), c.limit), nil
	case textPlain:
		if hasControl(v) || !utf8.ValidString(v) {
			return "", errForm
		}
		return cutRunes(v, c.limit), nil
	case textPrintable:
		return v, printable(v, c.limit)
	case textCode:
		if !slices.Contains(c.codes, v) {
			return "", errForm
		}
		return v, nil
	case textLink:
		if !netx.ValidLink(v) {
			return "", errForm
		}
		return v, nil
	case textJSON:
		return v, jsonObject(v, c.limit)
	}
	return checkIP(c.kind, v)
}

func checkIP(kind textKind, v string) (string, error) {
	ip, err := netip.ParseAddr(v)
	if err != nil || ip.Zone() != "" || ip.String() != v {
		return "", errForm
	}
	public := ip.IsGlobalUnicast() && !ip.IsPrivate()
	switch {
	case kind == textPublic4 && (!ip.Is4() || !public || ip.Is4() && ip.As4()[0] == 100 && ip.As4()[1]&0xc0 == 64):
		return "", errForm // RFC 6598 shared space (100.64/10) is not a public address either
	case kind == textPublic6 && (!ip.Is6() || ip.Is4In6() || !public):
		return "", errForm
	}
	return v, nil
}

func printable(v string, limit int) error {
	if v == "" || len(v) > limit {
		return errForm
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return errForm
		}
	}
	return nil
}

func jsonObject(v string, limit int) error {
	if len(v) > limit || strictjson.Check([]byte(v), maxJSONDepth) != nil {
		return errForm
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(v), &obj) != nil || obj == nil {
		return errForm
	}
	return nil
}

// maxJSONDepth bounds the nesting of raw_json.
const maxJSONDepth = 16

func hasControl(v string) bool {
	return strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f })
}

// replaceControls replaces control characters other than TAB and LF, and invalid UTF-8, by U+FFFD.
func replaceControls(v string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || (r < 0x20 || r >= 0x7f && r <= 0x9f) && r != '\t' && r != '\n' {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(v, string(utf8.RuneError)))
}

// cutRunes cuts v to at most limit bytes at a rune boundary.
func cutRunes(v string, limit int) string {
	if len(v) <= limit {
		return v
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(v[cut]) {
		cut--
	}
	return v[:cut]
}
