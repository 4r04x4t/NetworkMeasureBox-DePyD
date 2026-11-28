package iperf3

import (
	"context"
	"errors"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
)

// Pauses of the "both" sequence (Python runner.py@ad3758c:189-219; brief M-09 3.2): 3 s between
// the download and the upload, 8 s before the one retry of a failed upload.
const (
	PauseBeforeUpload = 3 * time.Second
	PauseBeforeRetry  = 8 * time.Second
	// furtherPorts: after a busy answer, at most two further ports of a listed range (Q6).
	furtherPorts = 2
)

// Plausibility (brief M-09 3.6 "Impossible result"): above the link's negotiated speed by more
// than 5 %, or above 100 Gbit/s, a rate is refused.
const (
	linkTolerance = 1.05
	maxRateBps    = 100e9
)

// run is one request in progress.
type run struct {
	e       *Engine
	req     speed.Request
	rec     *record
	down    *attempt
	up      *attempt
	used    speed.Usage
	refused *speed.Refused
	remote  *client.Measurement
}

// attempt is the outcome of one direction: the last try's measurement, its reason ("" =
// measured) and its rate.
type attempt struct {
	port   uint16
	m      client.Measurement
	fail   *client.Failure
	reason speed.Reason
	phase  string
	check  string // the plausibility check a result failed
	rate   float64
	asked  int // SO_RCVBUF asked per download stream, 0: autotuned
	// ceiling: tcp_rmem max read before an autotuned download, 0 when not read
	ceiling int
}

func (a *attempt) measured() bool { return a != nil && a.reason == "" }

// directions runs what the plan asks.
func (r *run) directions(ctx context.Context) {
	switch r.req.Plan.Direction {
	case speed.DirectionDown:
		r.down = r.direction(ctx, true)
	case speed.DirectionUp:
		r.up = r.direction(ctx, false)
	case speed.DirectionBoth:
		r.both(ctx)
	}
}

// both is download, then upload as one row: no upload after a failed download; a failed upload
// is tried once more after 8 s, except after a refusal, a cancel or the budget (brief M-09 3.2).
func (r *run) both(ctx context.Context) {
	r.down = r.direction(ctx, true)
	if !r.down.measured() {
		return
	}
	if err := r.req.Clock.Sleep(ctx, PauseBeforeUpload); err != nil {
		r.up = r.stopped(ctx)
		return
	}
	r.up = r.direction(ctx, false)
	if r.up.measured() || !retryable(r.up) {
		return
	}
	if err := r.req.Clock.Sleep(ctx, PauseBeforeRetry); err != nil {
		r.up = r.stopped(ctx)
		return
	}
	r.up = r.direction(ctx, false)
}

// retryable: a failed upload is tried again unless the server refused (or probably refused),
// the run was stopped, or the plan itself was wrong.
func retryable(a *attempt) bool {
	switch a.reason {
	case speed.ReasonServerRefused, speed.ReasonCancelled, speed.ReasonDataBudget, speed.ReasonPlanRefused:
		return false
	}
	return !probableRefusal(a)
}

// probableRefusal is a failure right after the parameters (brief M-09 3.6 "Closed after the
// parameters", reading R5).
func probableRefusal(a *attempt) bool {
	return a.phase == client.PhaseAfterParams &&
		(a.reason == speed.ReasonControlClosed || a.reason == speed.ReasonServerError)
}

// direction runs one direction on the target's port and, after a busy answer, on at most two
// further ports of a listed range.
func (r *run) direction(ctx context.Context, reverse bool) *attempt {
	t := r.req.Target
	port := t.Port
	var a *attempt
	for i := 0; i <= furtherPorts; i++ {
		a = r.try(ctx, reverse, port)
		if a.reason != speed.ReasonServerBusy || t.RangeLast == 0 || port >= t.RangeLast {
			return a
		}
		port++
	}
	return a
}

// try runs the client once.
func (r *run) try(ctx context.Context, reverse bool, port uint16) *attempt {
	a := &attempt{port: port}
	limit, ok := r.remainingBudget()
	if !ok {
		a.reason, a.phase = speed.ReasonDataBudget, client.PhaseConnect
		r.rec.addTry(reverse, a)
		return a
	}
	cfg := client.Config{Address: address(r.req.Target.Host, port), Reverse: reverse, Streams: r.req.Plan.Streams,
		Duration: r.req.Plan.Duration, BlockSize: r.e.limits.BlockSize, RecvBuffer: r.e.limits.RecvBuffer,
		SockRecvBuffer: sockRecvBuffer(r.e.limits.RecvMemBudget, r.req.Plan.Streams),
		MaxResults:     r.e.limits.MaxResults, MaxBytes: limit, ClientVersion: r.e.deps.Version}
	deps := client.Deps{Dial: r.req.Dial, Clock: r.req.Clock, Random: r.e.deps.Random, TCPInfo: r.e.deps.TCPInfo, SockBuf: r.e.deps.SockBuf}
	if r.req.Meter != nil {
		r.req.Meter.Store(speed.Usage{}) // a new try starts from 0
		deps.Meter = r.req.Meter
	}
	if reverse {
		a.asked = cfg.SockRecvBuffer
		if a.asked == 0 && r.e.deps.RecvCeiling != nil {
			if c, ok := r.e.deps.RecvCeiling(); ok {
				a.ceiling = c
			}
		}
	}
	m, err := client.Run(ctx, cfg, deps)
	a.m = m
	r.used.BytesDown += m.Received
	r.used.BytesUp += m.Sent
	if m.Remote.IsValid() {
		r.remote = &a.m
	}
	r.evaluate(a, err)
	r.rec.addTry(reverse, a)
	return a
}

// remainingBudget is the byte limit of the next try: 0 (none) when unlimited, false when the
// budget is spent.
func (r *run) remainingBudget() (uint64, bool) {
	b := r.req.Budget
	if b.Unlimited {
		return 0, true
	}
	used := r.used.BytesDown + r.used.BytesUp
	if used >= b.MaxBytes {
		return 0, false
	}
	return b.MaxBytes - used, true
}

// stopped is the attempt of a direction that never started because the run was stopped.
func (r *run) stopped(ctx context.Context) *attempt {
	a := &attempt{port: r.req.Target.Port, reason: speed.ReasonCancelled, phase: client.PhaseConnect}
	if ctx.Err() == nil {
		a.reason = speed.ReasonTimeout
	}
	r.rec.addTry(false, a)
	return a
}

// evaluate sets the attempt's reason and rate: the client's failure, else the receiver side's
// rate (download: this side; upload: the server's results, KF-0228), refused when zero or
// impossible.
func (r *run) evaluate(a *attempt, err error) {
	var f *client.Failure
	if errors.As(err, &f) {
		a.fail, a.reason, a.phase = f, f.Reason, f.Phase
		r.noteRefusal(a)
		return
	}
	if err != nil {
		a.reason, a.phase = speed.ReasonProtocolError, client.PhaseEnd
		return
	}
	if a.check = uploadCheck(a.m); a.check != "" {
		a.reason = speed.ReasonImpossibleResult
		return
	}
	bytes, secs := receiverSide(a.m)
	if bytes == 0 || secs <= 0 {
		a.reason = speed.ReasonNoData
		return
	}
	a.rate = float64(bytes) * 8 / secs
	if a.rate > maxRateBps || (r.req.Link.SpeedBps > 0 && a.rate > float64(r.req.Link.SpeedBps)*linkTolerance) {
		a.reason = speed.ReasonImpossibleResult
	}
}

// noteRefusal reports a refusal, or a probable one, for the runner's pause.
func (r *run) noteRefusal(a *attempt) {
	probable := probableRefusal(a)
	if a.reason != speed.ReasonServerRefused && !probable {
		return
	}
	ref := &speed.Refused{Service: "iperf3:" + address(r.req.Target.Host, a.port), Probable: probable, Phase: a.phase}
	if a.fail != nil && a.fail.Server != nil {
		ref.Code = a.fail.Server.Number
	}
	r.refused = ref
}

// receiverSide is the payload and time of the receiving side: for a download this side's bytes
// inside its window; for an upload the server's received bytes over the server's receiving
// time (its streams' start to end), or this side's window when the server sent no times.
func receiverSide(m client.Measurement) (uint64, float64) {
	if m.Reverse {
		return m.WindowRecv, m.Window.Seconds()
	}
	var bytes uint64
	first, last, timed := 0.0, 0.0, len(m.Server.Streams) > 0
	for i, s := range m.Server.Streams {
		bytes += s.Bytes
		timed = timed && s.HasTimes
		if i == 0 || s.StartTime < first {
			first = s.StartTime
		}
		last = max(last, s.EndTime)
	}
	if !timed {
		return bytes, m.Window.Seconds()
	}
	return bytes, last - first
}
