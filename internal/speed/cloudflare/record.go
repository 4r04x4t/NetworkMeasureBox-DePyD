//go:build !router

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"

	"nmb/internal/speed"
)

// record is the raw record (brief 4.6; at most a few KiB: 4 streams, ≤ 3 drops each, ≤ 20 + 2×16
// latency samples). Columns the speed.Result has no field for (ping_us, jitter_us, server_*,
// colo, client_ip, loaded latency, grade, user_agent_custom) are here under their column names
// for the runner to map (as the LibreSpeed engine does). No 0 for a missing figure.
type record struct {
	Engine           string            `json:"engine"`
	EngineVersion    string            `json:"engine_version"`
	Method           method            `json:"method"`
	ServerName       string            `json:"server_name"`
	ServerHost       string            `json:"server_host"`
	ServerLocation   *string           `json:"server_location"`
	Colo             *string           `json:"colo"`
	ColoRay          string            `json:"colo_ray,omitempty"`
	ColoDisagrees    bool              `json:"colo_disagrees,omitempty"`
	TraceUsed        bool              `json:"trace_used,omitempty"`
	ClientIP         *string           `json:"client_ip"`
	ClientIPv6       *string           `json:"client_ipv6"`
	ClientCity       string            `json:"client_city,omitempty"`
	ClientCountry    string            `json:"client_country,omitempty"`
	ClientASN        string            `json:"client_asn,omitempty"`
	Address          string            `json:"address,omitempty"`
	TLS              tlsRecord         `json:"tls"`
	PingUs           *int64            `json:"ping_us"`
	JitterUs         *int64            `json:"jitter_us"`
	LatencyIdleMs    []float64         `json:"latency_idle_ms"`
	LatencyHTTPMs    *float64          `json:"latency_http_ms"`
	EdgeL4           map[string]string `json:"edge_l4,omitempty"`
	DownLoadedMs     *float64          `json:"down_loaded_lat_ms"`
	UpLoadedMs       *float64          `json:"up_loaded_lat_ms"`
	Grade            *string           `json:"bufferbloat_grade"`
	GradeDeltaMs     *float64          `json:"bufferbloat_delta_ms"`
	LossPct          *float64          `json:"loss_pct"`
	ResultURL        *string           `json:"result_url"`
	UserAgentCustom  int               `json:"user_agent_custom"`
	Down             *dirRecord        `json:"download,omitempty"`
	Up               *dirRecord        `json:"upload,omitempty"`
	UploadSkipped    bool              `json:"upload_skipped_budget,omitempty"`
	EstimateBytes    uint64            `json:"estimate_bytes,omitempty"`
	StreamsDropped   int               `json:"streams_dropped"`
	BytesInflightMax uint64            `json:"bytes_down_inflight_max"`
	FailedDirection  *failedDir        `json:"failed_direction,omitempty"`
	Refusal          *refusalRecord    `json:"refusal,omitempty"`
	ImpossibleBps    map[string]uint64 `json:"impossible_bps,omitempty"`
	Error            string            `json:"error,omitempty"`
}

type method struct {
	Streams       int    `json:"streams"`
	PhaseS        int    `json:"phase_s"`
	WarmupS       int    `json:"warmup_s"`
	Sizes         []int  `json:"request_sizes"` // the download sequence
	DownRequest   int    `json:"down_request"`
	UpRequest     int    `json:"up_request"`
	IdleSamples   int    `json:"idle_samples"`
	ProbeMs       int    `json:"probe_interval_ms"`
	Unit          string `json:"unit"`
	UploadCount   string `json:"upload_count"`
	ByteCount     string `json:"byte_count"`
	TLSOverheadNt string `json:"tls_record_overhead"`
}

type tlsRecord struct {
	Version string `json:"version,omitempty"`
	Cipher  string `json:"cipher,omitempty"`
	Mixed   bool   `json:"mixed,omitempty"`
}

type dirRecord struct {
	WindowNs    uint64         `json:"window_ns,omitempty"`
	WindowBytes *uint64        `json:"window_bytes,omitempty"`
	Streams     int            `json:"streams"`
	PerStream   []streamRecord `json:"stream"`
	LoadedMs    []float64      `json:"latency_loaded_ms"`
	ProbeFail   int            `json:"loaded_probe_fail"`
	Reason      string         `json:"reason,omitempty"`
}

type streamRecord struct {
	Bytes  *uint64 `json:"bytes,omitempty"`
	Drops  []drop  `json:"drops,omitempty"`
	GapsNs uint64  `json:"gap_ns"`
}

type failedDir struct {
	Direction string `json:"direction"`
	Cause     string `json:"cause"`
}

type refusalRecord struct {
	Code        int32  `json:"code"`
	RetryAfterS int64  `json:"retry_after_s"`
	Phase       string `json:"phase"`
}

func methodRecord() method {
	return method{Streams: streams, PhaseS: int(phaseLen.Seconds()), WarmupS: int(warmup.Seconds()),
		Sizes: downSequence(), DownRequest: downRequest, UpRequest: upRequest, IdleSamples: idleSamples,
		ProbeMs: int(probeInterval.Milliseconds()), Unit: "http_body", UploadCount: "tcp_acked",
		ByteCount: "tcp_info", TLSOverheadNt: "removed_by_checkpoints"}
}

// setMeta fills the server and client fields (brief 4.1): server_location is the edge's city
// (package SRVLOC), never the client's; no coordinates, postal code or time zone (M06-R11).
func (rec *record) setMeta(m meta) {
	rec.ServerName = "Cloudflare Edge"
	if m.Colo != "" {
		c, loc := m.Colo, coloLocation(m.Colo)
		rec.Colo, rec.ServerLocation = &c, &loc
		rec.ServerName = "Cloudflare Edge (" + m.Colo + ")"
	}
	rec.ColoRay = m.RayColo
	rec.ColoDisagrees = m.RayColo != "" && m.Colo != "" && m.RayColo != m.Colo
	if a := m.ClientIP; isGlobal(a) {
		s := a.String()
		if a.Is4() {
			rec.ClientIP = &s
		} else {
			rec.ClientIPv6 = &s
		}
	}
	rec.ClientCity, rec.ClientCountry, rec.ClientASN = m.City, m.Country, m.ASN
}

// noValues removes every measured value of a refused run: row columns and window figures.
func (rec *record) noValues() {
	rec.PingUs, rec.JitterUs, rec.LatencyIdleMs, rec.LatencyHTTPMs = nil, nil, nil, nil
	rec.DownLoadedMs, rec.UpLoadedMs, rec.Grade, rec.GradeDeltaMs = nil, nil, nil, nil
	rec.ImpossibleBps, rec.EstimateBytes = nil, 0
	for _, d := range []*dirRecord{rec.Down, rec.Up} {
		if d == nil {
			continue
		}
		d.WindowNs, d.WindowBytes, d.LoadedMs = 0, nil, nil
		for i := range d.PerStream {
			d.PerStream[i].Bytes = nil
		}
	}
}

// fail is a run that measured nothing (before or at the metadata).
func (r *run) fail(reason speed.Reason) speed.Result {
	return r.assemble(speed.Result{Reason: reason})
}

// assemble adds what every result carries: the refusal, usage and the raw record.
func (r *run) assemble(res speed.Result) speed.Result {
	if ref := r.refused.Load(); ref != nil {
		res.Reason, res.Refused, res.DownBps, res.UpBps = speed.ReasonServerRefused, ref, nil, nil
		res.UpLoadedMs = nil
		r.rec.Refusal = &refusalRecord{Code: ref.Code, RetryAfterS: int64(ref.RetryAfter.Seconds()), Phase: ref.Phase}
	}
	res.Usage = r.usage()
	if res.DownBps != nil && res.UpBps != nil {
		r.rec.EstimateBytes = EstimateBytes(uint64(*res.DownBps), uint64(*res.UpBps), r.rmemMax())
	}
	r.rec.BytesInflightMax = r.inflight.Load()
	r.rec.Engine, r.rec.EngineVersion, r.rec.ServerHost = Code, EngineVersion, r.e.d.Host
	if r.rec.ServerName == "" {
		r.rec.ServerName = "Cloudflare Edge"
	}
	if r.e.d.Custom {
		r.rec.UserAgentCustom = 1
	}
	if r.tcpInfoMissing.Load() {
		r.rec.Method.ByteCount = "wrapper"
	}
	if r.addr.IsValid() {
		res.ServerIP, res.ServerPort = r.addr.String(), port
		v := 4
		if r.addr.Is6() {
			v = 6
		}
		res.IPVersion = &v
	}
	res.RawJSON, _ = json.Marshal(r.rec) // plain types: never fails
	return res
}

// result applies the status rule (brief 4.5, D5) to the measured directions.
func (r *run) result(ctx context.Context, down, up *dirResult) speed.Result {
	r.latency(down, up)
	r.rec.Down, r.rec.Up = r.dirRec(down), r.dirRec(up)
	res := speed.Result{Down: outcome(down), Up: outcome(up)}
	n := streams
	res.Streams = &n
	if down != nil && down.rate != nil {
		v := float64(*down.rate)
		res.DownBps = &v
	}
	if up != nil && up.rate != nil {
		v := float64(*up.rate)
		res.UpBps = &v
		res.UpLoadedMs = r.rec.UpLoadedMs
	}
	res.Reason = r.overall(ctx, down, up)
	if res.Reason != "" && res.Reason != speed.ReasonPartial {
		res.DownBps, res.UpBps, res.UpLoadedMs = nil, nil, nil // failed or aborted: no values
		r.rec.DownLoadedMs, r.rec.UpLoadedMs, r.rec.Grade, r.rec.GradeDeltaMs = nil, nil, nil, nil
	}
	if res.Reason == speed.ReasonServerRefused {
		r.rec.noValues() // a refused run is failed with no value, in the row and in raw (D1)
	}
	return r.assemble(res)
}

// overall: a gate stop or cancel aborts (no values); the budget in the download fails the run;
// both measured ok; one measured partial with the other's cause in raw; none: the first cause.
func (r *run) overall(ctx context.Context, down, up *dirResult) speed.Reason {
	if r.refused.Load() != nil {
		return speed.ReasonServerRefused // overrides the partial rule (brief 4.5, D1)
	}
	if ctx.Err() != nil && !r.budget.Load() && r.refused.Load() == nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return speed.ReasonTimeout
		}
		return speed.ReasonCancelled
	}
	measured, asked, first := tally(down, up)
	if r.budget.Load() && down != nil && down.rate == nil {
		return speed.ReasonDataBudget
	}
	if r.budget.Load() && up == nil && r.req.Plan.Direction != speed.DirectionDown {
		up = &dirResult{reason: speed.ReasonDataBudget}
		asked++
		first = up
	}
	switch {
	case measured == asked:
		return ""
	case measured > 0:
		r.rec.FailedDirection = &failedDir{Direction: dirName(first), Cause: string(first.reason)}
		return speed.ReasonPartial
	}
	return first.reason
}

// tally counts the asked and measured directions and finds the first that was not measured.
func tally(down, up *dirResult) (measured, asked int, first *dirResult) {
	for _, d := range []*dirResult{down, up} {
		if d == nil {
			continue
		}
		asked++
		if d.rate != nil {
			measured++
		} else if first == nil {
			first = d
		}
	}
	return measured, asked, first
}

func dirName(d *dirResult) string {
	if d.down {
		return "download"
	}
	return "upload"
}

func outcome(d *dirResult) *speed.Outcome {
	if d == nil {
		return nil
	}
	return &speed.Outcome{Measured: d.rate != nil, Reason: d.reason, Phase: "transfer"}
}

// latency fills ping, jitter, loaded latency and the grade from the sampled directions only
// (REQ-CL-0140, REQ-CL-0196): never the idle value as loaded, no grade without a loaded sample.
func (r *run) latency(down, up *dirResult) {
	idle := r.rec.LatencyIdleMs
	if m := median(idle); m != nil {
		v := int64(*m * 1000)
		r.rec.PingUs = &v
	}
	if j := jitter(idle); j != nil {
		v := int64(*j * 1000)
		r.rec.JitterUs = &v
	}
	if down != nil {
		r.rec.DownLoadedMs = median(down.lat.samples)
	}
	if up != nil {
		r.rec.UpLoadedMs = median(up.lat.samples)
	}
	if r.e.d.Grade != nil && (r.rec.DownLoadedMs != nil || r.rec.UpLoadedMs != nil) {
		r.rec.Grade, r.rec.GradeDeltaMs = r.e.d.Grade(median(idle), r.rec.DownLoadedMs, r.rec.UpLoadedMs)
	}
}

func (r *run) dirRec(d *dirResult) *dirRecord {
	if d == nil {
		return nil
	}
	out := &dirRecord{Streams: d.taking, LoadedMs: d.lat.samples, ProbeFail: d.lat.fails, Reason: string(d.reason)}
	if d.windowNs > 0 {
		b := d.bytes
		out.WindowNs, out.WindowBytes = d.windowNs, &b
	}
	for _, st := range d.streams {
		st.mu.Lock()
		b := st.deliveredLocked()
		out.PerStream = append(out.PerStream, streamRecord{Bytes: &b, Drops: st.drops, GapsNs: st.lostLocked()})
		r.rec.StreamsDropped += len(st.drops)
		switch {
		case st.written:
			r.rec.Method.UploadCount = "written"
		case st.outq && r.rec.Method.UploadCount != "written":
			r.rec.Method.UploadCount = "outq"
		}
		st.mu.Unlock()
	}
	if d.reason == speed.ReasonImpossibleResult {
		if r.rec.ImpossibleBps == nil {
			r.rec.ImpossibleBps = map[string]uint64{}
		}
		r.rec.ImpossibleBps[dirName(d)] = d.impBps
		text := "impossible_result: " + dirName(d) + " " + strconv.FormatUint(d.impBps, 10) +
			" bit/s above 1.05 x link " + strconv.FormatUint(r.req.Link.SpeedBps, 10) + " bit/s"
		if r.rec.Error != "" {
			text = r.rec.Error + "; " + text
		}
		r.rec.Error = text
		r.e.log("cloudflare_impossible_result", dirName(d))
	}
	return out
}

// notGlobal are special-purpose ranges (RFC 6890 registries) that are never a public address.
var notGlobal = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

// isGlobal says a is a public unicast address (stored as the client address only then).
func isGlobal(a netip.Addr) bool {
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range notGlobal {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
