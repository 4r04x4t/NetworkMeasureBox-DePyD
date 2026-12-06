package runner

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// sampleEvery is the period of the link counter samples while an engine runs (M-05 3.2.2).
const sampleEvery = 5 * time.Second

// resolveBound bounds one name lookup.
const resolveBound = 6 * time.Second

// capNoteEvery: a cap skip row at most once per link and reason per hour (M05-R1, brief D10).
const capNoteEvery = time.Hour

// target is one server's run as it is prepared: the address, the link and its class.
type target struct {
	s     server
	addr  netip.Addr
	link  string
	facts budget.Facts
}

// runServer is one server's run (brief M-04a R7-R11): the address, the link, the admission,
// the engine, the counting, the row. It reports whether the job's context ended the run.
func (r *Runner) runServer(j *job, s server, plan speed.Plan, conf speedconf.Settings) bool {
	ts, m0 := r.o.Clock.Wall().UnixMilli(), r.o.Clock.Mono()
	t, reason := r.prepare(j.ctx, s)
	if j.ctx.Err() != nil {
		r.abortRow(j, s.host, ts, m0, causeOf(j.ctx), nil)
		return true
	}
	switch reason {
	case "":
	case speed.ReasonDNSFailed, reasonNoRoute:
		r.storeResult(j, rowBase{host: s.host, ts: ts, m0: m0}, speed.Result{Reason: reason}, nil)
		return false
	default:
		r.skipRow(j, s.host, reason)
		return false
	}
	usage, trust := r.o.Store.UsageView()
	v := budget.Admit(budget.Input{Origin: j.origin, Link: t.link, Facts: t.facts, Settings: conf, Usage: usage,
		Trust: trust, Overshoot: overshootOf(plan)})
	if v.Reason != "" {
		r.capSkip(j, t, v.Reason)
		return false
	}
	return r.runEngine(j, t, plan, v)
}

// prepare finds the server's address (a name resolved once), the link of the default route of
// its family and the link's class (brief M-04a D5, D6). The reason says why it cannot run.
func (r *Runner) prepare(ctx context.Context, s server) (target, speed.Reason) {
	t := target{s: s}
	addr, reason := r.resolve(ctx, s.host)
	if reason != "" {
		return t, reason
	}
	t.addr = addr
	family := 4
	if addr.Is6() {
		family = 6
	}
	link, err := r.routeOf(family)
	if err != nil {
		return t, reasonLinkMissing
	}
	facts, err := r.o.Links.Facts(link)
	if err != nil {
		return t, reasonLinkMissing
	}
	t.link, t.facts = link, facts
	return t, ""
}

// reasonNoRoute is the row reason of a name with addresses only in an unrouted family.
const reasonNoRoute speed.Reason = "no_route"

// resolve gives the server's address: a literal as it is, a name through Resolve (the first
// address); else the reason (dns_failed, or no_route).
func (r *Runner) resolve(ctx context.Context, host string) (netip.Addr, speed.Reason) {
	if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" {
		return a.Unmap(), ""
	}
	if r.o.Resolve == nil {
		return netip.Addr{}, speed.ReasonDNSFailed
	}
	ctx, cancel := r.o.Clock.WithTimeout(ctx, resolveBound)
	defer cancel()
	addrs, err := r.o.Resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, lookupReason(err)
	}
	if len(addrs) == 0 || !addrs[0].IsValid() {
		return netip.Addr{}, speed.ReasonDNSFailed
	}
	return addrs[0].Unmap(), ""
}

// capSkip writes the skipped row of an admission that refused the run, at most once per link,
// reason and class (a person's and the schedule's apart, round 2 minor 3) per hour (M05-R1); a
// dropped row is still the status's result.
func (r *Runner) capSkip(j *job, t target, reason speed.Reason) {
	key := capNoteKey(t.link, reason, j.origin)
	now := r.o.Clock.Mono()
	r.mu.Lock()
	last, seen := r.capNotes[key]
	note := !seen || now.Sub(last) >= capNoteEvery
	if note {
		r.capNotes[key] = now
	}
	r.mu.Unlock()
	if !note {
		r.noRow(j, reason, t.s.host)
		return
	}
	r.skipRow(j, t.s.host, reason)
}

// capNoteKey is the throttle key of a cap skip row.
func capNoteKey(link string, reason speed.Reason, o budget.Origin) string {
	return link + "|" + string(reason) + "|" + classCode(o)
}

// usageRun is what the run moved and how it was counted (the row's runner member).
type usageRun struct {
	link      string
	class     budget.Class
	metered   bool
	ran       bool // the engine returned a result of its own (no error, no panic): its bytes are known
	engine    uint64
	counter   budget.Counter
	counted   uint64
	resets    int
	budgetMax *uint64
}

// runEngine runs the engine on one target under a deadline, samples the link's counter, counts
// the bytes and stores the row. It reports whether the job's context ended the run.
func (r *Runner) runEngine(j *job, t target, plan speed.Plan, v budget.Verdict) bool {
	return r.runEngineWith(j, r.o.Engine, t, plan, deadlineOf(plan), v)
}

// runEngineWith is runEngine for engine e under its own deadline (the router's LibreSpeed runs
// through it too, RTPARITY).
func (r *Runner) runEngineWith(j *job, e speed.Engine, t target, plan speed.Plan, deadline time.Duration, v budget.Verdict) bool {
	ts, m0 := r.o.Clock.Wall().UnixMilli(), r.o.Clock.Mono()
	j.engines++
	if j.origin != budget.OriginScheduled {
		r.rebase(m0) // the engine's interval counts from any run of it (brief M-04b R12)
	}
	ctx, cancel := r.o.Clock.WithTimeout(j.ctx, deadline)
	defer cancel()
	stop := r.sample(t.link)
	_, trig := triggerOf(j.origin)
	req := speed.Request{Dial: r.runDial(), Clock: r.o.Clock, Budget: v.Budget, Trigger: trig,
		Link: speed.Link{Name: t.link}, Target: speed.Target{Host: t.addr.String(), Port: t.s.port}, Plan: plan,
		Meter: &speed.Meter{}}
	wan := r.wanStart(j.ctx)
	res, ran := r.safeRun(ctx, e, req)
	samp := stop()
	wan = r.wanEnd(j.ctx, wan)
	u := usageRun{link: t.link, class: t.facts.Class, metered: t.facts.Metered, ran: ran,
		engine: res.Usage.BytesDown + res.Usage.BytesUp, counter: samp.Counter(), resets: samp.Resets()}
	res.RawJSON = r.withCross(res.RawJSON, u, m0, wan)
	u.counted = budget.Count(u.engine, u.counter)
	if !v.Budget.Unlimited {
		u.budgetMax = &v.Budget.MaxBytes
	}
	r.count(u)
	base := rowBase{host: t.s.host, ts: ts, m0: m0}
	switch {
	case j.ctx.Err() != nil:
		r.abortRow(j, t.s.host, ts, m0, causeOf(j.ctx), &u)
		return true
	case ctx.Err() != nil:
		r.abortRow(j, t.s.host, ts, m0, reasonCycleDeadline, &u)
		return true
	}
	r.storeResult(j, base, res, &u)
	return false
}

// safeRun runs the engine; an error or a panic is an engine_error result (M-04 3.6.3: the job
// goes on) whose bytes are not known (ran false: the row's bytes stay NULL, the usage is the
// counter's delta).
func (r *Runner) safeRun(ctx context.Context, e speed.Engine, req speed.Request) (res speed.Result, ran bool) {
	defer func() {
		if recover() != nil {
			r.logq.add(logLine{level: levelWarn, event: "speed_engine_panic"})
			res, ran = speed.Result{Reason: reasonEngineError}, false
		}
	}()
	res, err := e.Run(ctx, req)
	if err != nil {
		return speed.Result{Reason: reasonEngineError}, false
	}
	return res, true
}

// count adds the run's bytes to the store's counters; a failure is logged and changes nothing
// else (M-05 3.2.5).
func (r *Runner) count(u usageRun) {
	if err := r.o.Store.AddUsage(u.link, int64(min(u.counted, 1<<62))); err != nil { // #nosec G115 -- bounded
		r.logq.add(logLine{level: levelWarn, event: "speed_count_failed"})
	}
}

// sample samples the link's counter now and every sampleEvery until the returned function is
// called, which takes the last sample and gives the sums.
func (r *Runner) sample(link string) func() *budget.Sampler {
	var mu sync.Mutex
	s := &budget.Sampler{}
	take := func() {
		v, err := r.o.Links.Bytes(link)
		mu.Lock()
		s.Add(v, err == nil)
		mu.Unlock()
	}
	take()
	tick := r.o.Clock.NewTicker(sampleEvery)
	quit, done := make(chan struct{}), make(chan struct{})
	go tickSamples(tick, quit, done, take)
	return func() *budget.Sampler {
		close(quit)
		<-done
		tick.Stop()
		take()
		return s
	}
}

func tickSamples(tick clock.Ticker, quit <-chan struct{}, done chan<- struct{}, take func()) {
	defer close(done)
	for {
		select {
		case <-quit:
			return
		case <-tick.C():
			take()
		}
	}
}
