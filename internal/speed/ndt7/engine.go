//go:build !router

package ndt7

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
)

const (
	// Code is the engine identifier in speedtest.engine and mixed_engines.
	Code = "ndt7"
	// EngineVersion identifies the native NDT7 engine implementation.
	EngineVersion = "ndt7-method/1"

	phaseTimeout  = 15 * time.Second
	locateTimeout = 10 * time.Second
	runTimeout    = 45 * time.Second
	overshootCap  = 24 << 20
	uploadChunk   = 64 << 10
)

// Deps are the NDT7 engine's external dependencies.
type Deps struct {
	Random    func([]byte) error
	UserAgent string
	LocateURL string
	TLSConfig *tls.Config
	Resolve   func(ctx context.Context, host string) ([]netip.Addr, error)
}

// Engine implements speed.Engine for M-Lab NDT7.
type Engine struct {
	d Deps
}

// New constructs an NDT7 Engine.
func New(d Deps) (*Engine, error) {
	if d.Random == nil {
		return nil, errors.New("ndt7: random source required")
	}
	if d.LocateURL == "" {
		d.LocateURL = DefaultLocateURL
	}
	return &Engine{d: d}, nil
}

// Code returns "ndt7".
func (e *Engine) Code() string { return Code }

// RunBound returns the maximum duration of one NDT7 test.
func RunBound() time.Duration { return runTimeout }

// Overshoot returns the conservative byte-budget headroom for NDT7.
func Overshoot() uint64 { return overshootCap }

type measurement struct {
	AppInfo *struct {
		ElapsedTime int64 `json:"ElapsedTime"` // microseconds
		NumBytes    int64 `json:"NumBytes"`
	} `json:"AppInfo"`
	TCPInfo *struct {
		MinRTT       int64 `json:"MinRTT"` // microseconds
		RTT          int64 `json:"RTT"`    // microseconds
		BytesSent    int64 `json:"BytesSent"`
		BytesRetrans int64 `json:"BytesRetrans"`
	} `json:"TCPInfo"`
}

// Run executes one NDT7 download + upload measurement.
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if !req.Budget.Decided {
		return speed.Result{Reason: speed.ReasonBudgetUndecided}, nil
	}
	if !req.Budget.Unlimited && req.Budget.MaxBytes == 0 {
		return speed.Result{Reason: speed.ReasonDataBudget}, nil
	}
	clk := req.Clock
	if clk == nil {
		clk = clock.New(nil, nil)
	}
	if req.Dial == nil {
		return speed.Result{}, errors.New("ndt7: dial function required")
	}
	lctx, lcancel := clk.WithTimeout(ctx, locateTimeout)
	defer lcancel()
	tgt, err := locate(lctx, e.d.LocateURL, e.d.UserAgent, req.Dial, e.d.TLSConfig)
	if err != nil {
		return speed.Result{Reason: classifyErr(err)}, nil
	}
	return e.measureBoth(ctx, clk, req, tgt), nil
}

func (e *Engine) measureBoth(ctx context.Context, clk clock.Clock, req speed.Request, tgt target) speed.Result {
	res := speed.Result{}
	var used uint64
	down, pingUs, retrans, dBytes, dErr := e.runDownload(ctx, clk, req, tgt.DownURL, used)
	used += dBytes
	if down != nil {
		res.DownBps = down
		res.Down = &speed.Outcome{Measured: true}
	} else {
		res.Down = &speed.Outcome{Reason: classifyErr(dErr)}
	}
	if retrans != nil {
		res.Retrans = retrans
	}
	up, uBytes, uErr := e.runUpload(ctx, clk, req, tgt.UpURL, used)
	used += uBytes
	if up != nil {
		res.UpBps = up
		res.Up = &speed.Outcome{Measured: true}
	} else {
		res.Up = &speed.Outcome{Reason: classifyErr(uErr)}
	}
	if pingUs != nil {
		ms := float64(*pingUs) / 1000.0
		res.UpLoadedMs = &ms
	}
	res.Usage = speed.Usage{BytesDown: dBytes, BytesUp: uBytes}
	res.RawJSON, _ = json.Marshal(map[string]any{
		"machine": tgt.Machine, "location": tgt.Location, "ping_us": pingUs,
	})
	if res.DownBps == nil && res.UpBps == nil {
		res.Reason = firstReason(dErr, uErr)
	} else if dErr != nil || uErr != nil {
		res.Reason = speed.ReasonPartial
	}
	return res
}

func (e *Engine) runDownload(ctx context.Context, clk clock.Clock, req speed.Request, rawURL string, used uint64) (*float64, *int64, *int64, uint64, error) {
	pctx, cancel := clk.WithTimeout(ctx, phaseTimeout)
	defer cancel()
	ws, err := dialWS(pctx, rawURL, e.d.UserAgent, req.Dial, e.d.TLSConfig, e.d.Random)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	stop := context.AfterFunc(pctx, ws.close)
	defer func() { stop(); ws.close() }()
	start := clk.Mono()
	var total uint64
	var appBps *float64
	var pingUs *int64
	var retrans *int64
	for pctx.Err() == nil {
		op, payload, rerr := ws.readFrame()
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return fallbackBps(appBps, total, clk.Mono().Sub(start)), pingUs, retrans, total, rerr
		}
		total += uint64(len(payload))
		updateMeter(req.Meter, total, 0)
		if op == opText {
			b, p, rt := parseMeasurement(payload)
			appBps, pingUs, retrans = pickFloat(b, appBps), pickOpt(p, pingUs), pickOpt(rt, retrans)
		}
		if !req.Budget.Unlimited && used+total >= req.Budget.MaxBytes {
			break
		}
	}
	return fallbackBps(appBps, total, clk.Mono().Sub(start)), pingUs, retrans, total, nil
}

func (e *Engine) runUpload(ctx context.Context, clk clock.Clock, req speed.Request, rawURL string, used uint64) (*float64, uint64, error) {
	if !req.Budget.Unlimited && used >= req.Budget.MaxBytes {
		return nil, 0, errors.New("budget exhausted")
	}
	pctx, cancel := clk.WithTimeout(ctx, phaseTimeout)
	defer cancel()
	ws, err := dialWS(pctx, rawURL, e.d.UserAgent, req.Dial, e.d.TLSConfig, e.d.Random)
	if err != nil {
		return nil, 0, err
	}
	stop := context.AfterFunc(pctx, ws.close)
	defer func() { stop(); ws.close() }()
	chunk := make([]byte, uploadChunk)
	_ = e.d.Random(chunk)
	start := clk.Mono()
	var total uint64
	for pctx.Err() == nil {
		if !req.Budget.Unlimited && used+total >= req.Budget.MaxBytes {
			break
		}
		if err := ws.writeFrame(opBin, chunk); err != nil {
			return fallbackBps(nil, total, clk.Mono().Sub(start)), total, err
		}
		total += uint64(len(chunk))
		updateMeter(req.Meter, e.meterDown(req.Meter), total)
	}
	return fallbackBps(nil, total, clk.Mono().Sub(start)), total, nil
}

func (e *Engine) meterDown(m *speed.Meter) uint64 {
	if m == nil {
		return 0
	}
	return m.Load().BytesDown
}

func updateMeter(m *speed.Meter, down, up uint64) {
	if m != nil {
		m.Store(speed.Usage{BytesDown: down, BytesUp: up})
	}
}

func parseMeasurement(b []byte) (*float64, *int64, *int64) {
	var m measurement
	if json.Unmarshal(b, &m) != nil {
		return nil, nil, nil
	}
	var bps *float64
	var ping, retrans *int64
	if m.AppInfo != nil && m.AppInfo.ElapsedTime > 0 && m.AppInfo.NumBytes > 0 {
		v := float64(m.AppInfo.NumBytes*8*1_000_000) / float64(m.AppInfo.ElapsedTime)
		bps = &v
	}
	if m.TCPInfo != nil {
		r := m.TCPInfo.MinRTT
		if r <= 0 {
			r = m.TCPInfo.RTT
		}
		if r > 0 {
			ping = &r
		}
		if m.TCPInfo.BytesRetrans >= 0 {
			rt := m.TCPInfo.BytesRetrans
			retrans = &rt
		}
	}
	return bps, ping, retrans
}

func fallbackBps(measured *float64, bytes uint64, dur time.Duration) *float64 {
	if measured != nil {
		return measured
	}
	if bytes == 0 || dur <= 0 {
		return nil
	}
	v := float64(bytes*8) / dur.Seconds()
	return &v
}

func classifyErr(err error) speed.Reason {
	if errors.Is(err, context.DeadlineExceeded) {
		return speed.ReasonTimeout
	}
	if errors.Is(err, context.Canceled) {
		return speed.ReasonCancelled
	}
	return speed.ReasonServerUnreachable
}

func firstReason(a, b error) speed.Reason {
	if a != nil {
		return classifyErr(a)
	}
	if b != nil {
		return classifyErr(b)
	}
	return speed.ReasonNoData
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func pickOpt(a, b *int64) *int64 {
	if a != nil {
		return a
	}
	return b
}

func pickFloat(a, b *float64) *float64 {
	if a != nil {
		return a
	}
	return b
}
