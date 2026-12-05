//go:build !router

package client

import (
	"bytes"
	"encoding/json"
	"math"
	"net/netip"
	"slices"
	"unicode/utf8"

	"nmb/internal/speedstore"
)

// What is sent (brief S-13 4.3 and 8.2): the members of the Python client's body in its order,
// compact UTF-8 JSON. A value not measured is null, never 0; a code outside the wire's list is
// null; every free text passes the scrubber and is cut to the wire's limit.
const (
	protocol   = 1
	maxText    = 512 // a speed row's text (wire fText(.., 512))
	maxBoxName = 80
	maxVersion = 40
	// MaxBody is one request's most bytes as encoded (8.2: 2 MiB).
	MaxBody = 2 << 20
	// The wire's ranges (internal/collector/wire limits.go).
	maxID       = 1<<53 - 1
	maxCount    = 1<<31 - 1
	maxUs       = 60_000_000
	maxBps      = 1_000_000_000_000
	maxDuration = 86_400_000
	maxLatMs    = 60000
)

// The wire's code lists (internal/collector/wire tables.go).
func codesTrigger() []string { return []string{"schedule", "manual", "telegram", "web"} }
func codesStatus() []string  { return []string{"ok", "skipped_busy", "error"} }
func codesEngine() []string {
	return []string{"ookla", "cloudflare", "fastcom", "rtr", "iperf3", "librespeed"}
}
func codesIPSource() []string { return []string{"engine", "lookup", "socket", "local"} }
func codesBoxMode() []string  { return []string{"standalone", "mode_a", "mode_b"} }
func codesUplinkKind() []string {
	return []string{"ethernet", "pppoe", "wifi", "usb", "bridge", "passthrough", "lag"}
}
func codesIspPath() []string {
	return []string{"direct_pppoe", "direct_public", "direct_cgnat", "behind_router"}
}
func codesSetupSource() []string { return []string{"recorded", "changed", "derived"} }

// Head is the body's identity part.
type Head struct {
	BoxUID, BoxName, CaseID, Version string
	SentAtMs                         int64
}

// ingest is the body in the member order of the Python client.
type ingest struct {
	Protocol    int        `json:"protocol"`
	BoxUID      string     `json:"box_uid"`
	BoxName     string     `json:"box_name"`
	CaseID      string     `json:"case_id"`
	AppVersion  string     `json:"app_version"`
	SentAt      int64      `json:"sent_at"`
	Speedtests  []speedRow `json:"speedtests"`
	PingHours   []struct{} `json:"ping_hours"`
	Corrections []struct{} `json:"corrections"`
	ShareDiag   bool       `json:"share_diagnostics"`
	Remote      bool       `json:"allow_remote_control"`
}

// speedRow is one row in the wire's member order (wire speedFields).
type speedRow struct {
	ID              int64    `json:"id"`
	TS              int64    `json:"ts"`
	Trigger         *string  `json:"trigger"`
	Status          *string  `json:"status"`
	Engine          *string  `json:"engine"`
	ServerID        *int64   `json:"server_id"`
	ServerName      *string  `json:"server_name"`
	ServerHost      *string  `json:"server_host"`
	ServerLocation  *string  `json:"server_location"`
	DownBps         *int64   `json:"down_bps"`
	UpBps           *int64   `json:"up_bps"`
	PingUs          *int64   `json:"ping_us"`
	JitterUs        *int64   `json:"jitter_us"`
	LossPct         *float64 `json:"loss_pct"`
	DownLoadedLatMs *float64 `json:"down_loaded_lat_ms"`
	UpLoadedLatMs   *float64 `json:"up_loaded_lat_ms"`
	BufferbloatGr   *string  `json:"bufferbloat_grade"`
	ConnectionType  *string  `json:"connection_type"`
	ClientIP        string   `json:"client_ip"`   // "" until Q-O23 (brief 8.2)
	ClientIPv6      string   `json:"client_ipv6"` // the same
	ResultURL       *string  `json:"result_url"`
	Error           *string  `json:"error"`
	BoundIface      *string  `json:"bound_iface"`
	CycleTS         *int64   `json:"cycle_ts"`
	DurationMs      *int64   `json:"duration_ms"`
	NmbVersion      *string  `json:"nmb_version"`
	BoxMode         *string  `json:"box_mode"`
	ClientIPSource  *string  `json:"client_ip_source"`
	ServerIP        *string  `json:"server_ip"`
	UplinkKind      *string  `json:"uplink_kind"`
	IspPath         *string  `json:"isp_path"`
	SetupSource     *string  `json:"setup_source"`
}

// Body encodes one ingest body; scrub masks free text (nil: none).
func Body(h Head, rows []speedstore.Row, scrub func(string) string) ([]byte, error) {
	if scrub == nil {
		scrub = func(s string) string { return s }
	}
	b := ingest{Protocol: protocol, BoxUID: h.BoxUID, BoxName: cut(scrub(h.BoxName), maxBoxName), CaseID: cut(scrub(h.CaseID), maxBoxName),
		AppVersion: cut(h.Version, maxVersion), SentAt: h.SentAtMs, Speedtests: make([]speedRow, 0, len(rows)),
		PingHours: []struct{}{}, Corrections: []struct{}{}}
	for _, r := range rows {
		b.Speedtests = append(b.Speedtests, rowOf(r, scrub))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(b); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func rowOf(r speedstore.Row, scrub func(string) string) speedRow {
	t := func(p *string) *string {
		if p == nil {
			return nil
		}
		s := cut(scrub(*p), maxText)
		return &s
	}
	return speedRow{ID: r.ID, TS: r.TS, Trigger: code(&r.Trigger, codesTrigger()), Status: code(&r.Status, codesStatus()),
		Engine: code(&r.Engine, codesEngine()), ServerID: upTo(r.ServerID, maxCount), ServerName: t(r.ServerName), ServerHost: t(r.ServerHost),
		ServerLocation: t(r.ServerLocation), DownBps: upTo(r.DownBps, maxBps), UpBps: upTo(r.UpBps, maxBps), PingUs: upTo(r.PingUs, maxUs),
		JitterUs: upTo(r.JitterUs, maxUs), LossPct: real(r.LossPct, 100), DownLoadedLatMs: real(r.DownLoadedLatMs, maxLatMs),
		UpLoadedLatMs: real(r.UpLoadedLatMs, maxLatMs),
		BufferbloatGr: t(r.BufferbloatGrade), ConnectionType: t(r.ConnectionType), ResultURL: t(r.ResultURL), Error: t(r.Error),
		BoundIface: t(r.BoundIface), CycleTS: upTo(r.CycleTS, maxID), DurationMs: upTo(r.DurationMs, maxDuration), NmbVersion: t(r.NMBVersion),
		BoxMode: code(r.BoxMode, codesBoxMode()), ClientIPSource: code(r.ClientIPSource, codesIPSource()), ServerIP: addr(r.ServerIP),
		UplinkKind: code(r.UplinkKind, codesUplinkKind()), IspPath: code(r.ISPPath, codesIspPath()),
		SetupSource: code(r.SetupSource, codesSetupSource())}
}

// code is the value when it is in the list, else null.
func code(p *string, list []string) *string {
	if p == nil || !slices.Contains(list, *p) {
		return nil
	}
	s := *p
	return &s
}

// upTo is the value when it is within 0..hi (the wire's range), else null: a value outside is no
// measurement the collector could take, and sending it would refuse the whole body.
func upTo(p *int64, hi int64) *int64 {
	if p == nil || *p < 0 || *p > hi {
		return nil
	}
	v := *p
	return &v
}

// real is the value when it is a finite number within 0..hi, else null.
func real(p *float64, hi float64) *float64 {
	if p == nil || math.IsNaN(*p) || *p < 0 || *p > hi {
		return nil
	}
	v := *p
	return &v
}

// addr is an IP literal in its canonical form, else null.
func addr(p *string) *string {
	if p == nil {
		return nil
	}
	a, err := netip.ParseAddr(*p)
	if err != nil {
		return nil
	}
	s := a.String()
	return &s
}

// cut shortens s to at most n bytes at a character boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
