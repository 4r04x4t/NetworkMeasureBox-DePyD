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
	class budget.Class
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
	case speed.ReasonDNSFailed:
		r.storeResult(j, rowBase{host: s.host, ts: ts, m0: m0}, speed.Result{Reason: reason}, nil)
		return false
	default:
		r.skipRow(j, s.host, reason)
		return false
	}
	usage, usageOK := r.o.Store.UsageView()
	v := budget.Admit(budget.Input{Origin: j.origin, Link: t.link, Class: t.class, Settings: conf, Usage: usage,
		UsageOK: usageOK, Overshoot: overshootOf(plan)})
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
	addr, ok := r.resolve(ctx, s.host)
	if !ok {
		return t, speed.ReasonDNSFailed
	}
	t.addr = addr
	family := 4
	if addr.Is6() {
		family = 6
	}
	link, err := r.o.Links.Route(family)
	if err != nil {
		return t, reasonLinkMissing
	}
	class, err := r.o.Links.Class(link)
	if err != nil {
		return t, reasonLinkMissing
	}
	t.link, t.class = link, class
	return t, ""
}

// resolve gives the server's address: a literal as it is, a name through Resolve (the first
// address), or nothing.
func (r *Runner) resolve(ctx context.Context, host string) (netip.Addr, bool) {
	if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" {
		return a.Unmap(), true
	}
	if r.o.Resolve == nil {
		return netip.Addr{}, false
	}
	ctx, cancel := r.o.Clock.WithTimeout(ctx, resolveBound)
	defer cancel()
	addrs, err := r.o.Resolve(ctx, host)
	if err != nil || len(addrs) == 0 || !addrs[0].IsValid() {
		return netip.Addr{}, false
	}
	return addrs[0].Unmap(), true
}

// capSkip writes the skipped row of an admission that refused the run, at most once per link
// and reason per hour for the cap reasons (M05-R1); a dropped row is still the status's result.
func (r *Runner) capSkip(j *job, t target, reason speed.Reason) {
	key := t.link + "|" + string(reason)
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

// usageRun is what the run moved and how it was counted (the row's runner member).
type usageRun struct {
	link      string
	class     budget.Class
	engine    uint64
	counter   budget.Counter
	counted   uint64
	resets    int
	budgetMax *uint64
}

// runEngine runs the engine on one target under a deadline, samples the link's counter, counts
// the bytes and stores the row. It reports whether the job's context ended the run.
func (r *Runner) runEngine(j *job, t target, plan speed.Plan, v budget.Verdict) bool {
	ts, m0 := r.o.Clock.Wall().UnixMilli(), r.o.Clock.Mono()
	ctx, cancel := r.o.Clock.WithTimeout(j.ctx, deadlineOf(plan))
	defer cancel()
	stop := r.sample(t.link)
	_, trig := triggerOf(j.origin)
	req := speed.Request{Dial: r.o.Dial, Clock: r.o.Clock, Budget: v.Budget, Trigger: trig,
		Link: speed.Link{Name: t.link}, Target: speed.Target{Host: t.addr.String(), Port: t.s.port}, Plan: plan,
		Meter: &speed.Meter{}}
	res := r.safeRun(ctx, req)
	samp := stop()
	u := usageRun{link: t.link, class: t.class, engine: res.Usage.BytesDown + res.Usage.BytesUp, counter: samp.Counter(),
		resets: samp.Resets()}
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
// goes on).
func (r *Runner) safeRun(ctx context.Context, req speed.Request) (res speed.Result) {
	defer func() {
		if recover() != nil {
			r.logq.add(logLine{level: levelWarn, event: "speed_engine_panic"})
			res = speed.Result{Reason: reasonEngineError}
		}
	}()
	res, err := r.o.Engine.Run(ctx, req)
	if err != nil {
		return speed.Result{Reason: reasonEngineError, Usage: res.Usage}
	}
	return res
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
