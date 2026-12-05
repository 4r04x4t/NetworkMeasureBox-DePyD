package librespeed

import (
	"encoding/json"
	"net/netip"

	"nmb/internal/speed"
)

// record is the engine's raw_json (brief M-17 3.8): bounded (at most 8 candidates, 11 ping
// samples, 8 streams per direction). The row columns the speed.Result has no field for yet
// (ping_us, jitter_us, server_id, server_name, server_host, server_location, client_ip; brief
// B1) are here under their column names for the runner to map.
type record struct {
	Engine           string       `json:"engine"`
	ServerID         *int         `json:"server_id"`
	ServerName       string       `json:"server_name"`
	ServerHost       string       `json:"server_host"`
	ServerLocation   *string      `json:"server_location"`
	Scheme           string       `json:"scheme"`
	TLSVersion       string       `json:"tls_version,omitempty"`
	ListSource       string       `json:"list_source"`
	Candidates       []candRecord `json:"candidates"`
	Dropped          []string     `json:"dropped,omitempty"`
	PingUs           *int64       `json:"ping_us"`
	JitterUs         *int64       `json:"jitter_us"`
	SmoothedJitterUs *int64       `json:"librespeed_jitter_us"`
	PingSamplesMs    []float64    `json:"ping_samples_ms"`
	PingReason       string       `json:"ping_reason,omitempty"`
	ClientIP         string       `json:"client_ip,omitempty"`
	Down             *dirRecord   `json:"download,omitempty"`
	Up               *dirRecord   `json:"upload,omitempty"`
	UploadBuffered   bool         `json:"upload_counts_buffered"`
}

type candRecord struct {
	ID        int     `json:"id"`
	OK        bool    `json:"ok"`
	ConnectMs float64 `json:"connect_ms"`
}

type dirRecord struct {
	Streams       int      `json:"streams"`
	WindowMs      float64  `json:"counted_ms"`
	CountedBytes  uint64   `json:"counted_bytes"`
	PerStream     []uint64 `json:"stream_bytes"`
	Statuses      []int    `json:"statuses"`
	Reason        string   `json:"reason,omitempty"`
	LibreSpeedBps *float64 `json:"librespeed_bps"` // payload rate x 1.06 (worker), record only
}

func (rec *record) server(ch choice) {
	s := ch.srv
	rec.ServerName, rec.ServerHost, rec.TLSVersion = s.Name, s.Host, ch.tls
	if s.ID > 0 {
		id := s.ID
		rec.ServerID = &id
	}
	if loc := s.location(); loc != "" {
		rec.ServerLocation = &loc
	}
	rec.Scheme = "http"
	if ch.https {
		rec.Scheme = "https"
	}
}

func dirRec(d *dirResult) *dirRecord {
	if d == nil {
		return nil
	}
	out := &dirRecord{Streams: d.streams, WindowMs: ms(d.length), CountedBytes: d.counted,
		PerStream: d.perStream, Statuses: d.statuses, Reason: string(d.reason)}
	if d.rate != nil {
		v := *d.rate * overheadFactor
		out.LibreSpeedBps = &v
	}
	return out
}

// finish is a result without a measurement (refused before or during the choice).
func (r *run) finish(reason speed.Reason, _ *choice, ref *speed.Refused) speed.Result {
	r.rec.Engine = Code
	raw, _ := json.Marshal(r.rec) // plain types: never fails
	return speed.Result{Reason: reason, Refused: ref, Usage: r.usage(), RawJSON: raw}
}

// result assembles the measured run.
func (r *run) result(ch choice, down, up *dirResult) speed.Result {
	r.rec.Engine = Code
	r.rec.Down, r.rec.Up = dirRec(down), dirRec(up)
	r.rec.UploadBuffered = up != nil
	res := speed.Result{Down: outcome(down), Up: outcome(up), ServerIP: ch.peer, Usage: r.usage()}
	res.Reason = overall(down, up)
	if down != nil {
		res.DownBps = down.rate
		n := down.streams
		res.Streams = &n
		res.Refused = down.refused
	}
	if up != nil {
		res.UpBps = up.rate
		if res.Refused == nil {
			res.Refused = up.refused
		}
	}
	if a, err := netip.ParseAddr(ch.peer); err == nil {
		v := 6
		if a.Unmap().Is4() {
			v = 4
		}
		res.IPVersion = &v
	}
	res.ServerPort = ch.port()
	res.RawJSON, _ = json.Marshal(r.rec) // plain types: never fails
	return res
}

func (ch choice) port() uint16 {
	if ch.srv.Port != 0 {
		return ch.srv.Port
	}
	if ch.https {
		return 443
	}
	return 80
}

func outcome(d *dirResult) *speed.Outcome {
	if d == nil {
		return nil
	}
	return &speed.Outcome{Measured: d.rate != nil, Reason: d.reason, Phase: "transfer"}
}

// overall is the run's reason: a stop (data_budget_reached, cancelled) whatever was measured
// before it (brief M-17 3.6, M17-R22), else "" when every asked direction was measured, the
// direction's reason when one was asked, partial when one of two was measured.
func overall(down, up *dirResult) speed.Reason {
	if s := stopReason(down, up); s != "" {
		return s
	}
	var asked, measured int
	var reason speed.Reason
	for _, d := range []*dirResult{down, up} {
		if d == nil {
			continue
		}
		asked++
		if d.rate != nil {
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
	}
	return reason
}

// stopReason is the reason of a direction the budget or a cancel stopped; "" when none was.
// A direction stopped after its grace still has a rate, so the rate cannot decide this.
func stopReason(down, up *dirResult) speed.Reason {
	for _, d := range []*dirResult{down, up} {
		if d != nil && (d.reason == speed.ReasonDataBudget || d.reason == speed.ReasonCancelled) {
			return d.reason
		}
	}
	return ""
}
