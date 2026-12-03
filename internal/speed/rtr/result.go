//go:build !router

package rtr

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/netip"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/rtr/rmbt"
)

// record is the engine's raw_json (brief 4.9): never the token, the client UUID or the loop
// series id (P6). The columns speed.Result has no member for are here under their column names
// for the runner (ping_us, jitter_us, client_ip, server_name, server_host, result_url).
type record struct {
	Engine       string      `json:"engine"`
	ServiceID    string      `json:"service_id"`
	TermsVersion int64       `json:"terms_version,omitempty"`
	TestUUID     string      `json:"test_uuid,omitempty"`
	OpenTestUUID string      `json:"open_test_uuid,omitempty"`
	ServerName   string      `json:"server_name,omitempty"`
	ServerHost   string      `json:"server_host,omitempty"`
	ServerType   string      `json:"server_type,omitempty"`
	ServerVer    string      `json:"server_version,omitempty"`
	Provider     string      `json:"provider,omitempty"`
	ClientIP     string      `json:"client_ip,omitempty"`
	IPVersion    int         `json:"ip_version,omitempty"`
	WaitS        int64       `json:"wait_s"`
	DurationS    int64       `json:"duration_s,omitempty"`
	NetworkType  int         `json:"network_type"`
	Loop         *loopRec    `json:"loop,omitempty"`
	Threads      *pairInt    `json:"threads,omitempty"`
	Chunk        *pairInt    `json:"chunk,omitempty"`
	Pretest      *pairF      `json:"pretest_bps,omitempty"`
	Ping         *pingRec    `json:"ping,omitempty"`
	PingUs       *int64      `json:"ping_us"`
	JitterUs     *int64      `json:"jitter_us"`
	DownBps      *float64    `json:"down_bps,omitempty"`
	UpBps        *float64    `json:"up_bps,omitempty"`
	Bytes        *pairU      `json:"bytes,omitempty"`
	TstarNS      *pairI64    `json:"tstar_ns,omitempty"`
	Failed       string      `json:"failed,omitempty"`
	Submitted    bool        `json:"submitted"`
	SubmitStatus int         `json:"submit_status,omitempty"`
	SubmitError  string      `json:"submit_error,omitempty"`
	ResultURL    string      `json:"result_url,omitempty"`
	ShareURL     string      `json:"share_url,omitempty"`
	HTTPStatus   int         `json:"http_status,omitempty"`
	ControlError string      `json:"control_error,omitempty"`
	Refusal      *refusalRec `json:"refusal,omitempty"`
	beginMs      int64
}

type pairInt struct{ Down, Up int }
type pairF struct{ Down, Up float64 }
type pairU struct{ Down, Up uint64 }
type pairI64 struct{ Down, Up int64 }

type loopRec struct {
	Scheduled   bool  `json:"scheduled"`
	TestCounter int64 `json:"test_counter"`
}

type pingRec struct {
	MinMs    float64 `json:"min_ms"`
	MedianMs float64 `json:"median_ms"`
	Count    int     `json:"count"`
	ServerNS []int64 `json:"server_ns"`
}

type refusalRec struct {
	HTTPStatus  int    `json:"http_status,omitempty"`
	RetryAfterS *int64 `json:"retry_after_s,omitempty"`
}

func (p pairInt) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]int{"down": p.Down, "up": p.Up})
}
func (p pairF) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]float64{"down": p.Down, "up": p.Up})
}
func (p pairU) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]uint64{"down": p.Down, "up": p.Up})
}
func (p pairI64) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]int64{"down": p.Down, "up": p.Up})
}

func (rec *record) fromParams(p params, family int, l *loopState) {
	rec.TestUUID, rec.OpenTestUUID, rec.ServerName, rec.ServerType = p.testUUID, p.openUUID, p.serverName, p.serverType
	rec.ServerHost = p.address + ":" + itoa(p.port)
	rec.Provider, rec.WaitS, rec.DurationS = p.provider, int64(p.wait/time.Second), int64(p.duration/time.Second)
	rec.NetworkType, rec.IPVersion = networkUnknown, family
	if p.remoteIP.IsValid() && family != 0 && p.remoteIP.Is4() == (family == 4) {
		rec.ClientIP = p.remoteIP.String()
	}
	if l != nil {
		rec.Loop = &loopRec{Scheduled: true, TestCounter: l.Counter}
	}
}

// fromTest records the measured parts.
func (rec *record) fromTest(o testOut) {
	rec.ServerVer = o.version
	rec.Threads = &pairInt{Down: o.down.threads, Up: o.up.threads}
	rec.Chunk = &pairInt{Down: o.chunkDown, Up: o.chunkUp}
	rec.Pretest = &pairF{Down: o.pretestDown, Up: o.pretestUp}
	rec.Failed = string(o.failed)
	if len(o.pings) > 0 {
		srv := make([]int64, len(o.pings))
		for i, p := range o.pings {
			srv[i] = p.Server
		}
		mn, med := srv[0], rmbt.Median(srv)
		for _, v := range srv {
			mn = min(mn, v)
		}
		rec.Ping = &pingRec{MinMs: float64(mn) / 1e6, MedianMs: float64(med) / 1e6, Count: len(srv), ServerNS: srv}
		rec.PingUs = ptr((med + 500) / 1000)
		if j, ok := jitter(srv); ok {
			rec.JitterUs = &j
		}
	}
	rec.Bytes = &pairU{Down: o.down.bytes, Up: o.up.bytes}
	rec.TstarNS = &pairI64{Down: o.down.tstar, Up: o.up.tstar}
	if o.down.measured {
		rec.DownBps = ptr(rmbt.BitsPerSecond(o.down.bytes, o.down.tstar))
	}
	if o.up.measured {
		rec.UpBps = ptr(rmbt.BitsPerSecond(o.up.bytes, o.up.tstar))
	}
}

// jitter is the mean absolute change of consecutive server times in µs (F-04b jitter_us);
// fewer than two pings: none.
func jitter(srv []int64) (int64, bool) {
	if len(srv) < 2 {
		return 0, false
	}
	var sum float64
	for i := 1; i < len(srv); i++ {
		sum += math.Abs(float64(srv[i] - srv[i-1]))
	}
	return int64(math.Round(sum / float64(len(srv)-1) / 1000)), true
}

// fail is a result without values: the reason, the refusal, the bytes moved, the record. What
// was measured stays in the record only; the runner stores no value of a failed row (D2, M08-R8).
func (r *run) fail(rec *record, reason speed.Reason, ref *speed.Refused) speed.Result {
	raw, _ := json.Marshal(rec) // plain types: never fails
	return speed.Result{Reason: reason, Refused: ref, Usage: r.usage(), RawJSON: raw}
}

// result is a measured run: ok, or partial with the download kept (D3).
func (r *run) result(rec *record, p params, o testOut) speed.Result {
	res := speed.Result{Reason: o.reason, Usage: r.usage(), ServerIP: o.serverIP, ServerPort: uint16(p.port)} // #nosec G115 -- 1..65535
	res.Down = &speed.Outcome{Measured: o.down.measured, Phase: "download"}
	res.Up = &speed.Outcome{Measured: o.up.measured, Phase: "upload"}
	if !o.up.measured {
		res.Up.Reason = o.failed
	}
	res.DownBps, res.UpBps = rec.DownBps, rec.UpBps
	if o.down.threads > 0 {
		n := o.down.threads
		res.Streams = &n
	}
	if a, err := netip.ParseAddr(o.serverIP); err == nil {
		v := 6
		if a.Unmap().Is4() {
			v = 4
		}
		res.IPVersion = &v
	}
	res.RawJSON, _ = json.Marshal(rec) // plain types: never fails
	return res
}

// submit posts the fully measured run to RTR (brief 3.4 #15, D6). A refusal is returned for
// the row (D2); any other failure leaves the row ok with submitted false and no link (KF-0038).
func (r *run) submit(ctx context.Context, cc *controlConn, uuid string, p params, o testOut, rec *record, share string) *speed.Refused {
	var ans struct{}
	errs, err := cc.post(ctx, "result", r.resultBody(uuid, p, o, rec), &ans)
	var ce *controlError
	switch {
	case errors.As(err, &ce) && ce.reason == ReasonRefused:
		return r.refusal(rec, ce, "result")
	case err != nil:
		if errors.As(err, &ce) {
			rec.SubmitStatus = ce.status
		}
		r.e.log("rtr_submit_failed")
		return nil
	}
	if ce := errorsReason(errs); ce != nil {
		if ce.reason == ReasonRefused {
			return r.refusal(rec, ce, "result")
		}
		rec.SubmitError = ce.text
		r.e.log("rtr_submit_failed")
		return nil
	}
	rec.Submitted, rec.SubmitStatus = true, 200
	if share != "" {
		rec.ShareURL = share
		rec.ResultURL = share + p.openUUID
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

func secondsDuration(s int64) time.Duration {
	if s > int64(math.MaxInt64/time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(s) * time.Second
}
