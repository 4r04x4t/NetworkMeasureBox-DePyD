//go:build !router

package ookla

import (
	"encoding/json"
	"net/netip"
	"strings"

	"nmb/internal/speed"
)

// record is the engine's raw_json (brief 4.6): an allow-list of the program's result under
// the row's column names, never interface.macAddr or interface.internalIp (NF-M10-6).
type record struct {
	Schema         int      `json:"schema"`
	Engine         string   `json:"engine"`
	ProgramVersion string   `json:"program_version"`
	Class          Class    `json:"class"`
	Anomaly        bool     `json:"refusal_anomaly,omitempty"`
	OoklaMessage   string   `json:"ookla_message,omitempty"`
	Timestamp      string   `json:"timestamp,omitempty"`
	PingUs         *int64   `json:"ping_us"`
	JitterUs       *int64   `json:"jitter_us"`
	LossPct        *float64 `json:"loss_pct"`
	LoadedDownMs   *float64 `json:"loaded_latency_down_ms"`
	LoadedUpMs     *float64 `json:"loaded_latency_up_ms"`
	BloatDeltaMs   *float64 `json:"bufferbloat_delta_ms"`
	BloatGrade     *string  `json:"bufferbloat_grade"`
	ClientIP       string   `json:"client_ip,omitempty"`
	ISPName        string   `json:"isp_name,omitempty"`
	InterfaceName  string   `json:"interface_name,omitempty"`
	IsVPN          *bool    `json:"is_vpn,omitempty"`
	ServerID       *int64   `json:"server_id"`
	RequestedID    *uint32  `json:"requested_server_id,omitempty"`
	ServerMismatch bool     `json:"server_mismatch,omitempty"`
	ServerName     *string  `json:"server_name"`
	ServerHost     *string  `json:"server_host"`
	ServerLocation *string  `json:"server_location"`
	ServerIP       *string  `json:"server_ip"`
	ResultURL      *string  `json:"result_url"`
	// Server failover (OOKLA-FAILOVER): the earlier tries of this run, the id first asked for
	// and why it failed; nil when the first server answered.
	Tries          []Try   `json:"tries,omitempty"`
	FallbackFrom   *uint32 `json:"fallback_from,omitempty"`
	FallbackReason Class   `json:"fallback_reason,omitempty"`
	Download       *dirRec `json:"download,omitempty"`
	Upload         *dirRec `json:"upload,omitempty"`
}

type dirRec struct {
	Bps       int64  `json:"bps"`
	Bytes     uint64 `json:"bytes"`
	ElapsedMs *int64 `json:"elapsed_ms"`
}

// finish maps one program outcome to the run's result (4.5-4.7).
func (e *Engine) finish(o Output, iface string, start []netip.Addr) speed.Result {
	rec := record{Schema: 1, Engine: Code, ProgramVersion: e.deps.Install.Version}
	switch {
	case o.Cancelled:
		return e.withRecord(speed.Result{Reason: speed.ReasonCancelled}, &rec)
	case o.TimedOut:
		return e.withRecord(speed.Result{Reason: speed.ReasonTimeout}, &rec)
	case o.HomeUnwritable:
		return e.withRecord(speed.Result{Reason: ReasonHomeUnwritable}, &rec)
	case o.Unavailable:
		return e.withRecord(speed.Result{Reason: ReasonUnavailable}, &rec)
	case o.StartFailed:
		e.log("ookla_start_failed")
		return e.withRecord(speed.Result{Reason: ReasonEngineError}, &rec)
	case o.Overflow:
		rec.Class = ClassBadOutput
		return e.withRecord(speed.Result{Reason: ReasonBadOutput}, &rec)
	}
	rec.Class = Classify(o.Exit, o.Stdout, o.Stderr)
	if rec.Class != ClassOK && rec.Class != ClassPartial && rec.Class != ClassNoResult {
		return e.failure(o, &rec)
	}
	p, err := parseResult(o.Stdout)
	if err != nil { // Classify parsed the same bytes; unreachable, failed closed
		rec.Class = ClassBadOutput
		return e.withRecord(speed.Result{Reason: ReasonBadOutput}, &rec)
	}
	res := speed.Result{Usage: speed.Usage{BytesDown: p.byteDown, BytesUp: p.byteUp}}
	rec.InterfaceName = cleanText(p.raw.Interface.Name, 16)
	if !bound(iface, start, p.raw.Interface) {
		e.log("ookla_bind_mismatch")
		res.Reason = ReasonBindMismatch // no measured value of another link; the bytes stay
		return e.withRecord(res, &rec)
	}
	e.measured(&res, &rec, p)
	return e.withRecord(res, &rec)
}

// failure: a class with no measured value; a refusal goes to the pause, Ookla's message kept.
func (e *Engine) failure(o Output, rec *record) speed.Result {
	rec.OoklaMessage = mask(firstMessage(o.Stdout, o.Stderr))
	res := speed.Result{}
	switch rec.Class {
	case ClassRefused:
		rec.Anomaly = Anomaly(o.Exit, o.Stdout, o.Stderr)
		res.Reason = ReasonRefused
		res.Refused = &speed.Refused{Service: Code, Code: int32(o.Exit), Phase: "configuration"} // #nosec G115 -- an exit status, -1..255
		e.log("ookla_refused")
	case ClassServerNotFound:
		res.Reason = ReasonServerNotFound
	case ClassNetwork:
		res.Reason = ReasonNetwork
	case ClassTermsRequired:
		res.Reason = ReasonTermsRequired
		e.log("ookla_terms_changed")
	case ClassBadOutput:
		res.Reason = ReasonBadOutput
	default:
		res.Reason = ReasonEngineError
	}
	return e.withRecord(res, rec)
}

// bound: the program used the asked interface and one of its addresses at start (4.6).
func bound(iface string, start []netip.Addr, got rawIface) bool {
	if iface == "" {
		return true
	}
	if got.Name != iface {
		return false
	}
	a, err := netip.ParseAddr(strings.TrimSpace(got.InternalIP))
	if err != nil {
		return false
	}
	for _, s := range start {
		if s.Unmap() == a.Unmap() {
			return true
		}
	}
	return false
}

// measured fills the figures of a bound run (4.5, 4.6).
func (e *Engine) measured(res *speed.Result, rec *record, p *parsed) {
	res.Down, res.DownBps, rec.Download = dirOutcome(p.down)
	res.Up, res.UpBps, rec.Upload = dirOutcome(p.up)
	switch {
	case p.down != nil && p.up != nil:
	case p.down != nil || p.up != nil:
		res.Reason = speed.ReasonPartial
	default:
		res.Reason = ReasonNoResult
	}
	rec.Timestamp = cleanText(p.raw.Timestamp, 64)
	rec.PingUs, rec.JitterUs, rec.LossPct = p.pingUs, p.jitterUs, p.lossPct
	if p.down != nil {
		rec.LoadedDownMs = p.down.loadedMs
	}
	if p.up != nil {
		rec.LoadedUpMs = p.up.loadedMs
		res.UpLoadedMs = p.up.loadedMs
	}
	rec.BloatDeltaMs, rec.BloatGrade = grade(p.pingUs, rec.LoadedDownMs, rec.LoadedUpMs)
	rec.ClientIP = globalAddr(p.raw.Interface.ExternalIP)
	rec.ISPName = cleanText(p.raw.ISP, ispMax)
	rec.IsVPN = p.raw.Interface.IsVPN
	e.serverFields(res, rec, p.server)
	rec.ResultURL = opt(linkOf(p.raw.Result))
}

func dirOutcome(d *direction) (*speed.Outcome, *float64, *dirRec) {
	if d == nil {
		return &speed.Outcome{Reason: speed.ReasonNoData, Phase: "transfer"}, nil, nil
	}
	bps := float64(d.bps)
	return &speed.Outcome{Measured: true, Phase: "transfer"}, &bps, &dirRec{Bps: d.bps, Bytes: d.bytes, ElapsedMs: d.elapsed}
}

func (e *Engine) serverFields(res *speed.Result, rec *record, s rawServer) {
	if s.ID != nil && *s.ID > 0 && *s.ID <= maxServerID {
		rec.ServerID = s.ID
	}
	if id := e.cur; id != 0 {
		rec.RequestedID = &id
		rec.ServerMismatch = rec.ServerID == nil || *rec.ServerID != int64(id)
	}
	rec.ServerName = opt(cleanText(s.Name, textMax))
	rec.ServerHost = opt(serverHost(s))
	rec.ServerLocation = opt(serverLocation(s))
	if a, err := netip.ParseAddr(strings.TrimSpace(s.IP)); err == nil && a.Zone() == "" {
		v := a.Unmap().String()
		rec.ServerIP = &v
		res.ServerIP = v
		ipv := 6
		if a.Unmap().Is4() {
			ipv = 4
		}
		res.IPVersion = &ipv
	}
	if s.Port != nil && *s.Port > 0 && *s.Port <= 65535 {
		res.ServerPort = uint16(*s.Port)
	}
}

// grade is Python's bufferbloat grade (ookla.py@ad3758c, calculate_bufferbloat) from the worst
// rise of the sampled loaded latencies over idle; none without idle or a loaded sample (KF-0125).
func grade(pingUs *int64, down, up *float64) (*float64, *string) {
	if pingUs == nil || (down == nil && up == nil) {
		return nil, nil
	}
	idle := float64(*pingUs) / 1000
	worst := -1.0
	for _, l := range []*float64{down, up} {
		if l != nil && *l-idle > worst {
			worst = *l - idle
		}
	}
	if worst < 0 {
		worst = 0
	}
	g := "F"
	for _, t := range []struct {
		max float64
		g   string
	}{{5, "A+"}, {30, "A"}, {60, "B"}, {120, "C"}, {250, "D"}} {
		if worst <= t.max {
			g = t.g
			break
		}
	}
	return &worst, &g
}

func (e *Engine) withRecord(res speed.Result, rec *record) speed.Result {
	res.RawJSON, _ = json.Marshal(rec) // plain types: never fails
	return res
}

func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// firstMessage is the program's first error message (both forms), or "".
func firstMessage(stdout, stderr []byte) string {
	for _, m := range messages(stdout, stderr) {
		if m != "" && !containsAny(m, noticeTexts) {
			return m
		}
	}
	return ""
}

// mask bounds Ookla's message to messageMax bytes on a rune boundary, drops control
// characters and replaces every address-like word (NF-M10-7: kept, bounded, masked).
func mask(s string) string {
	words := strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0xfffd {
			return ' '
		}
		return r
	}, s))
	for i, w := range words {
		t := strings.Trim(w, "()[],;.\"'")
		if _, err := netip.ParseAddr(t); err == nil {
			words[i] = "<addr>"
		} else if _, err := netip.ParseAddrPort(t); err == nil {
			words[i] = "<addr>"
		}
	}
	var b strings.Builder
	for _, r := range strings.Join(words, " ") {
		if b.Len()+len(string(r)) > messageMax {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
