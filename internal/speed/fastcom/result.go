//go:build !router

package fastcom

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"

	"nmb/internal/speed"
)

// stableMbps is the stable speed (brief 3.3; Python fastcom.py@ad3758c:321-330): ref = the
// median of the second half of the samples; from the first sample >= 0.9 ref, the mean to the
// end. False without samples (the direction is then not measured).
func stableMbps(samples []float64) (float64, bool) {
	if len(samples) == 0 {
		return 0, false
	}
	ref := median(samples[len(samples)/2:])
	start := len(samples) - 1
	for i, v := range samples {
		if v >= 0.9*ref {
			start = i
			break
		}
	}
	var sum float64
	for _, v := range samples[start:] {
		sum += v
	}
	return sum / float64(len(samples)-start), true
}

func median(v []float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// record is the engine's raw_json (brief 3.5): Python's keys and meanings, new keys added; the
// row columns speed.Result has no member for (ping_us, jitter_us, client_ip, server_*) under
// their column names for the runner to map. No token and no request query anywhere.
type record struct {
	Schema         int         `json:"schema"`
	Engine         string      `json:"engine"`
	Method         string      `json:"method"`
	Transport      string      `json:"transport"`
	TokenSource    string      `json:"token_source"`
	Streams        int         `json:"streams"`
	TestSeconds    float64     `json:"test_seconds"`
	WarmupSeconds  float64     `json:"warmup_seconds"`
	Client         *clientRec  `json:"client,omitempty"`
	ClientIP       string      `json:"client_ip,omitempty"`
	ISPName        string      `json:"isp_name,omitempty"`
	Servers        []serverRec `json:"servers"`
	Dropped        int         `json:"dropped_targets,omitempty"`
	ClosestServer  string      `json:"closest_server,omitempty"`
	ServerName     string      `json:"server_name,omitempty"`
	ServerHost     string      `json:"server_host,omitempty"`
	ServerLocation *string     `json:"server_location"`
	Colo           *string     `json:"colo"`
	PingUs         *int64      `json:"ping_us"`
	JitterUs       *int64      `json:"jitter_us"`
	UnloadedMs     *float64    `json:"unloaded_latency_ms"`
	JitterMs       *float64    `json:"jitter_ms"`
	LoadedDownMs   *float64    `json:"loaded_latency_down_ms"`
	LoadedUpMs     *float64    `json:"loaded_latency_up_ms"`
	BloatDeltaMs   *float64    `json:"bufferbloat_delta_ms"`
	BloatAtLeast   bool        `json:"bufferbloat_at_least"`
	Download       *dirRec     `json:"download,omitempty"`
	Upload         *dirRec     `json:"upload,omitempty"`
	IPVersion      *int        `json:"ip_version"`
}

type clientRec struct {
	IP      string `json:"ip,omitempty"`
	ISP     string `json:"isp,omitempty"`
	ASN     string `json:"asn,omitempty"`
	City    string `json:"city,omitempty"`
	Country string `json:"country,omitempty"`
}

type serverRec struct {
	Host         string    `json:"host"`
	Name         string    `json:"name,omitempty"`
	Label        string    `json:"label,omitempty"`
	Kind         string    `json:"kind,omitempty"`
	City         string    `json:"city,omitempty"`
	Country      string    `json:"country,omitempty"`
	TCPConnectMs *float64  `json:"tcp_connect_ms"`
	LatencyMs    *float64  `json:"latency_ms"`
	SamplesMs    []float64 `json:"latency_samples_ms"`
	DownMbps     *float64  `json:"download_mbps"`
	UpMbps       *float64  `json:"upload_mbps"`
	Errors       []string  `json:"errors,omitempty"`
}

type dirRec struct {
	MeanMbps      *float64  `json:"mean_mbps"`
	StableMbps    *float64  `json:"stable_mbps"`
	PeakMbps      *float64  `json:"peak_mbps"`
	SamplesMbps   []float64 `json:"samples_mbps"`
	SamplesTms    []int64   `json:"samples_t_ms"`
	Bytes         uint64    `json:"bytes"`
	LoadedMs      *float64  `json:"loaded_latency_ms"`
	ProbeTimeouts int       `json:"probe_timeouts"`
	StreamsEff    int       `json:"streams_effective"`
	NoSamples     bool      `json:"no_samples"`
	CountMethod   string    `json:"count_method"`
	Reason        string    `json:"reason,omitempty"`
	Errors        []string  `json:"errors,omitempty"`
}

func (rec *record) client(a apiAnswer) {
	c := a.Client
	rec.Client = &clientRec{IP: clip(c.IP), ISP: clip(c.ISP), ASN: clip(c.ASN), City: clip(c.Location.City),
		Country: clip(c.Location.Country)}
	rec.ClientIP, rec.ISPName = rec.Client.IP, rec.Client.ISP
}

// finish is a result without a measurement.
func (r *run) finish(reason speed.Reason) speed.Result {
	r.fill()
	r.mu.Lock()
	ref := r.refused
	r.mu.Unlock()
	if ref != nil {
		reason = ReasonRefused
	}
	raw, _ := json.Marshal(r.rec) // plain types: never fails
	return speed.Result{Reason: reason, Refused: ref, Usage: r.usage(), RawJSON: raw}
}

func (r *run) fill() {
	r.rec.Schema, r.rec.Engine, r.rec.Method, r.rec.Streams = 2, Code, "fastcom_api_v2", streamCount
	r.rec.Transport = "https"
	if r.e.cfg.PlainHTTP {
		r.rec.Transport = "http"
	}
	r.rec.TestSeconds, r.rec.WarmupSeconds = r.e.tm.window.Seconds(), r.e.tm.warmup.Seconds()
	if r.rec.Servers == nil {
		r.rec.Servers = []serverRec{}
	}
}

// result assembles a run that reached the transfers.
func (r *run) result(ts []*target, down, up *dirResult) speed.Result {
	if r.stopped() {
		// A refusal, the budget or a cancel: no measured value (brief 3.5, 3.10).
		return r.finish(r.stopReason())
	}
	r.fill()
	r.servers(ts, down, up)
	r.latencyFigures(ts)
	res := speed.Result{Usage: r.usage()}
	res.Down, res.DownBps = outcome(down)
	res.Up, res.UpBps = outcome(up)
	res.Reason = overall(down, up)
	r.rec.Download, r.rec.Upload = dirRecOf(down), dirRecOf(up)
	r.loaded(down, up, &res)
	n := streamCount
	res.Streams = &n
	closest := ts[0]
	if closest.peer.IsValid() {
		res.ServerIP = closest.peer.String()
		v := 6
		if closest.peer.Is4() {
			v = 4
		}
		res.IPVersion, r.rec.IPVersion = &v, &v
	}
	res.ServerPort = closest.ep.port
	r.serverColumns(ts)
	res.RawJSON, _ = json.Marshal(r.rec) // plain types: never fails
	return res
}

func outcome(d *dirResult) (*speed.Outcome, *float64) {
	if d == nil {
		return nil, nil
	}
	o := &speed.Outcome{Measured: d.stable != nil, Reason: d.reason, Phase: "transfer"}
	if d.stable == nil {
		return o, nil
	}
	bps := *d.stable * 1e6
	return o, &bps
}

// overall: "" when every asked direction was measured, partial when one of two was (D4), else
// the first direction's reason, fastcom_no_data when neither moved data.
func overall(down, up *dirResult) speed.Reason {
	var asked, measured int
	var reason speed.Reason
	for _, d := range []*dirResult{down, up} {
		if d == nil {
			continue
		}
		asked++
		if d.stable != nil {
			measured++
		} else if reason == "" {
			reason = d.reason
		}
	}
	switch {
	case measured == asked:
		return ""
	case measured > 0:
		return speed.ReasonPartial
	case reason == speed.ReasonNoData:
		return ReasonNoData
	}
	return reason
}

func dirRecOf(d *dirResult) *dirRec {
	if d == nil {
		return nil
	}
	out := &dirRec{MeanMbps: d.mean, StableMbps: d.stable, PeakMbps: d.peak, SamplesMbps: d.samples,
		SamplesTms: d.samplesTms, Bytes: d.windowBytes, ProbeTimeouts: d.probe.timeouts, StreamsEff: d.effective,
		NoSamples: len(d.samples) == 0, CountMethod: d.countMethod, Reason: string(d.reason), Errors: d.errors}
	if len(d.probe.samplesMs) > 0 {
		m := median(d.probe.samplesMs)
		out.LoadedMs = &m
	}
	if out.SamplesMbps == nil {
		out.SamplesMbps = []float64{}
	}
	return out
}

// loaded sets the loaded latencies and the bufferbloat delta from the directions with loaded
// samples only (KF-0125); "at least" when a timed-out probe entered a median (D6).
func (r *run) loaded(down, up *dirResult, res *speed.Result) {
	if r.rec.Download != nil {
		r.rec.LoadedDownMs = r.rec.Download.LoadedMs
	}
	if r.rec.Upload != nil {
		r.rec.LoadedUpMs = r.rec.Upload.LoadedMs
		res.UpLoadedMs = r.rec.Upload.LoadedMs
	}
	r.rec.BloatAtLeast = (down != nil && down.probe.timeouts > 0) || (up != nil && up.probe.timeouts > 0)
	if r.rec.UnloadedMs == nil {
		return
	}
	worst := math.Inf(-1)
	for _, v := range []*float64{r.rec.LoadedDownMs, r.rec.LoadedUpMs} {
		if v != nil {
			worst = max(worst, *v)
		}
	}
	if !math.IsInf(worst, -1) {
		d := max(worst-*r.rec.UnloadedMs, 0)
		r.rec.BloatDeltaMs = &d
	}
}

// latencyFigures: ping_us = the minimum over every server's samples; jitter = the mean absolute
// difference of the closest server's successive samples (NULL with fewer than 2).
func (r *run) latencyFigures(ts []*target) {
	best, ok := math.Inf(1), false
	for _, t := range ts {
		if v, has := t.latencyMs(); has {
			best, ok = min(best, v), true
		}
	}
	if !ok {
		return
	}
	us := int64(math.Round(best * 1000))
	r.rec.UnloadedMs, r.rec.PingUs = &best, &us
	s := ts[0].samplesMs
	if len(s) < 2 {
		return
	}
	var sum float64
	for i := 1; i < len(s); i++ {
		sum += math.Abs(s[i] - s[i-1])
	}
	j := sum / float64(len(s)-1)
	ju := int64(math.Round(j * 1000))
	r.rec.JitterMs, r.rec.JitterUs = &j, &ju
}

func (r *run) servers(ts []*target, down, up *dirResult) {
	for _, t := range ts {
		t.mu.Lock()
		s := serverRec{Host: t.ep.host, City: t.city, Country: t.country, TCPConnectMs: t.connectMs,
			SamplesMs: t.samplesMs, Errors: t.errors}
		s.DownMbps = perServer(down, t.bytesDown)
		s.UpMbps = perServer(up, t.bytesUp)
		t.mu.Unlock()
		if !t.ep.https {
			s.Host = t.ep.host // plain HTTP: the API gives addresses; no name (F-M07-10)
		} else {
			s.Name = t.ep.host
		}
		s.Label, s.Kind = parseLabel(t.ep.host)
		if v, ok := t.latencyMs(); ok {
			s.LatencyMs = &v
		}
		if s.SamplesMs == nil {
			s.SamplesMs = []float64{}
		}
		r.rec.Servers = append(r.rec.Servers, s)
	}
}

func perServer(d *dirResult, b uint64) *float64 {
	if d == nil || d.windowSpan <= 0 || d.stable == nil {
		return nil
	}
	v := float64(b) * 8 / d.windowSpan.Seconds() / 1e6
	return &v
}

// serverColumns: server_name "Fast.com (Netflix): <label>", server_host, server_location
// "<city>, <country> · <n> servers", colo (brief 3.5, 3.3).
func (r *run) serverColumns(ts []*target) {
	c := ts[0]
	label, _ := parseLabel(c.ep.host)
	name := label
	if name == "" {
		name = c.ep.host
	}
	r.rec.ClosestServer, r.rec.ServerHost = c.ep.host, c.ep.host
	r.rec.ServerName = "Fast.com (Netflix): " + name
	loc := ""
	if c.city != "" {
		loc = c.city
		if c.country != "" {
			loc += ", " + c.country
		}
		loc += " · " + strconv.Itoa(len(ts)) + " servers"
		r.rec.ServerLocation = &loc
	}
	if len(label) >= 3 && isLetters(label[:3]) {
		colo := label[:3]
		r.rec.Colo = &colo
	}
}

func isLetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

// RunBound is the longest one Run may take: discovery (three fetches, twice on a stale token),
// the latency of five servers, two windows with their slack, and the cleanup.
func RunBound() time.Duration {
	tm := defaultTiming()
	fetch := tm.connect + 2*tm.head
	lat := tm.connect + (latencyTimed+1)*(tm.head+tm.gap)
	return 6*fetch + urlCount*lat + 2*(tm.window+tm.connect+tm.head) + 10*time.Second
}

// Overshoot is what may still arrive after the budget stop: socket buffers of the download
// streams and the probe, and a fixed part.
func Overshoot() uint64 { return (streamCount+1)*(1<<20) + (1 << 20) }
