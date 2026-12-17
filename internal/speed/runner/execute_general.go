//go:build !router

package runner

import (
	"context"
	"errors"
	"slices"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/sched"
)

// reasonEngineConfig is the skip reason of an engine whose settings refused it (R14).
const reasonEngineConfig speed.Reason = "engine_config"

// executeSet runs a job of the engine set that holds the lock (D5, R4, R5, S2): its plan with
// the settings of now (the schedule's: those its evaluation read), each engine in run order. A
// stop ends the job (the engine in flight with an aborted row); an engine error, an engine the
// settings refuse and an engine that would pass the job's bound are each that engine's row (or
// summary) and the job goes on with the next one.
func (r *Runner) executeSet(j *job, conf speedconf.Settings) bool {
	if !r.multi() {
		return false
	}
	plan := r.planFor(&conf, j.origin, j.gen.asked)
	if len(plan) == 0 {
		r.noRow(j, reasonNotConfigured, "")
		r.finish(j, outcomeSkipped, reasonNotConfigured)
		return true
	}
	if j.gen.label == "" {
		j.gen.label = plan[0]
	}
	if t, reason, blocked := r.budgetBlocked(j, plan, conf); blocked {
		r.capSkip(j, t, reason)
		r.finish(j, outcomeSkipped, reason)
		return true
	}
	if r.gated(j) { // package AUTO: a scheduled job waits for a quiet line
		r.gateRow(j)
		r.finish(j, outcomeSkipped, ReasonTrafficGated)
		return true
	}
	for i, code := range plan {
		if j.ctx.Err() != nil {
			if i == 0 { // stopped before its first engine: one aborted row
				r.abortRow(j, "", r.o.Clock.Wall().UnixMilli(), clock.Mono{}, causeOf(j.ctx), nil)
			}
			break
		}
		j.gen.current = code
		from := r.rowCount(j)
		stop := r.runCode(j, code, conf)
		r.noteLast(j, code, from)
		if stop {
			break
		}
	}
	r.finish(j, "", "")
	return true
}

// runCode runs one engine of the plan; true ends the job.
func (r *Runner) runCode(j *job, code string, conf speedconf.Settings) bool {
	if code == engineCode {
		return r.runIperf3(j, conf)
	}
	m, ok := r.maker(code)
	if !ok {
		return false
	}
	return r.runHTTP(j, m, conf)
}

// budgetBlocked reports whether every engine in a scheduled plan would fail budget admission
// before running the traffic gate or DNS lookups.
func (r *Runner) budgetBlocked(j *job, plan []string, conf speedconf.Settings) (target, speed.Reason, bool) {
	if j.origin != budget.OriginScheduled {
		return target{}, "", false
	}
	minOv, ok := r.planMinOvershoot(plan, conf)
	if !ok {
		return target{}, "", false
	}
	t, _, ok := r.defaultLink()
	if !ok {
		return target{}, "", false
	}
	usage, trust := r.o.Store.UsageView()
	v := budget.Admit(budget.Input{Origin: j.origin, Link: t.link, Facts: t.facts, Settings: conf,
		Usage: usage, Trust: trust, Overshoot: minOv})
	if v.Reason == "" {
		return target{}, "", false
	}
	return t, v.Reason, true
}

func (r *Runner) planMinOvershoot(plan []string, conf speedconf.Settings) (uint64, bool) {
	var minOv uint64
	found := false
	for _, code := range plan {
		ov, ok := r.codeOvershoot(code, conf)
		if !ok {
			continue
		}
		if !found || ov < minOv {
			minOv, found = ov, true
		}
	}
	return minOv, found
}

func (r *Runner) codeOvershoot(code string, conf speedconf.Settings) (uint64, bool) {
	if code == engineCode {
		if len(serversOf(conf.Iperf)) == 0 {
			return 0, false
		}
		return overshootOf(planOf(conf.Iperf)), true
	}
	m, ok := r.maker(code)
	if !ok {
		return 0, false
	}
	_, ov := m.Bounds(conf)
	return ov, true
}

func (r *Runner) rowCount(j *job) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(j.rows)
}

// startable says whether a run of deadline may start in the job: the job's bound (S2) and the
// line of a scheduled job; ok false with stop true ends the job (the line), with stop false
// skips only this run (cycle_time).
func (r *Runner) startable(j *job, deadline time.Duration, host string) (ok, stop bool) {
	if r.o.Clock.Mono().Add(deadline).Sub(j.lockAt) > cycleBound {
		r.noRow(j, reasonCycleTime, host)
		return false, false
	}
	if h := r.lineHold(j); h != sched.HoldNone {
		r.noRow(j, speed.Reason(h), host)
		return false, true
	}
	return true, false
}

// runIperf3 is iPerf3's part of a job. A person's run takes its servers in turn, as the
// router's execute (or the one server it asked for). A scheduled run is the fleet's (package
// AUTO): it starts at the next server of a rotation and fails over to the following ones until
// one measures.
func (r *Runner) runIperf3(j *job, conf speedconf.Settings) bool {
	servers, plan := r.iperfServers(j, conf.Iperf), planOf(conf.Iperf)
	if len(servers) == 0 {
		r.noRow(j, reasonNotConfigured, "")
		return false
	}
	failover := j.origin == budget.OriginScheduled
	for _, s := range servers {
		if j.ctx.Err() != nil {
			return true
		}
		ok, stop := r.startable(j, deadlineOf(plan), s.host)
		if !ok {
			return stop
		}
		from := r.rowCount(j)
		if r.runServer(j, s, plan, conf) {
			return true
		}
		if failover && r.measured(j, from) {
			return false
		}
	}
	return false
}

// iperfServers are the job's servers: the asked one, the rotation of a scheduled job (the best
// public server first when that option is on), else the configured ones in their order.
func (r *Runner) iperfServers(j *job, c speedconf.Iperf) []server {
	if j.gen.server != (server{}) {
		return []server{j.gen.server}
	}
	servers := serversOf(c)
	if j.origin != budget.OriginScheduled {
		return servers
	}
	if len(servers) > 1 {
		r.mu.Lock()
		first := int(r.gen.rotate % uint64(len(servers))) // #nosec G115 -- below maxServers
		r.gen.rotate++
		r.mu.Unlock()
		servers = append(servers[first:], servers[:first]...)
	}
	return r.withBest(j, servers)
}

// withBest puts the best public server first when the option is on and a probe found one
// (package MISCGAPS a); the configured servers follow as the fail-over.
func (r *Runner) withBest(j *job, servers []server) []server {
	if !r.bestOn() {
		return servers
	}
	host, port, ok := r.o.Best.Pick(j.ctx)
	if !ok || host == "" || port == 0 {
		return servers
	}
	best := server{host: host, port: port}
	return append([]server{best}, slices.DeleteFunc(servers, func(s server) bool { return s == best })...)
}

// measured: a row of the job from from on is ok.
func (r *Runner) measured(j *job, from int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range j.rows[from:] {
		if s.Status == statusOK {
			return true
		}
	}
	return false
}

// runHTTP is one run of an HTTP engine (R4, R8, R14, S1): made from the settings, the link of
// the default route (IPv4, else IPv6), admitted against the shared budget, run under its own
// deadline with every connection bound to the link's family, counted, stored.
func (r *Runner) runHTTP(j *job, m EngineMaker, conf speedconf.Settings) bool {
	deadline, overshoot := m.Bounds(conf)
	if ok, stop := r.startable(j, deadline, ""); !ok {
		return stop
	}
	switch r.held(j, m, conf) {
	case ReasonEnginePaused:
		r.pausedRow(j)
		return false
	case ReasonEngineInterval:
		r.noRow(j, ReasonEngineInterval, "")
		return false
	}
	e, err := m.Make(conf)
	if err != nil {
		r.configRow(j, m.Code, configReason(err))
		return false
	}
	t, family, ok := r.defaultLink()
	if !ok {
		r.skipRow(j, "", reasonLinkMissing)
		return false
	}
	usage, trust := r.o.Store.UsageView()
	v := budget.Admit(budget.Input{Origin: j.origin, Link: t.link, Facts: t.facts, Settings: conf, Usage: usage,
		Trust: trust, Overshoot: overshoot})
	if v.Reason != "" {
		r.capSkip(j, t, v.Reason)
		return false
	}
	return r.runHTTPEngine(j, e, t, family, deadline, v)
}

// defaultLink is the link of the default route, IPv4 first, with its facts.
func (r *Runner) defaultLink() (target, int, bool) {
	for _, family := range []int{4, 6} {
		link, err := r.routeOf(family)
		if err != nil {
			continue
		}
		facts, err := r.o.Links.Facts(link)
		if err != nil {
			return target{}, 0, false
		}
		return target{link: link, facts: facts}, family, true
	}
	return target{}, 0, false
}

// configReasoner is a Make error that names why the engine may not start (ookla's terms or
// install); any other error is engine_config.
type configReasoner interface{ ConfigReason() speed.Reason }

func configReason(err error) speed.Reason {
	var cr configReasoner
	if errors.As(err, &cr) && cr.ConfigReason() != "" {
		return cr.ConfigReason()
	}
	return reasonEngineConfig
}

// configRow writes the error row of an engine the settings or its records refused (LOGFIX 7b:
// a problem of the box's configuration is an error with its reason, not skipped_busy), at most
// once per engine, reason and class an hour (section 11 minors); a dropped row is a summary only.
func (r *Runner) configRow(j *job, code string, reason speed.Reason) {
	key := code + "|" + string(reason) + "|" + classCode(j.origin)
	now := r.o.Clock.Mono()
	r.mu.Lock()
	if r.gen.configNotes == nil {
		r.gen.configNotes = map[string]clock.Mono{}
	}
	last, seen := r.gen.configNotes[key]
	note := !seen || now.Sub(last) >= capNoteEvery
	if note {
		r.gen.configNotes[key] = now
	}
	r.mu.Unlock()
	if !note {
		r.noRow(j, reason, "")
		return
	}
	r.errorRow(j, reason)
}

// runHTTPEngine runs the engine on the admitted link (runEngine's steps for an engine that
// picks its own server). It reports whether the job's context ended the run.
func (r *Runner) runHTTPEngine(j *job, e speed.Engine, t target, family int, deadline time.Duration, v budget.Verdict) bool {
	ts, m0 := r.o.Clock.Wall().UnixMilli(), r.o.Clock.Mono()
	j.engines++
	if j.origin != budget.OriginScheduled {
		r.rebase(m0)
	}
	ctx, cancel := r.o.Clock.WithTimeout(j.ctx, deadline)
	defer cancel()
	stop := r.sample(t.link)
	_, trig := triggerOf(j.origin)
	bd := r.boundDial(family)
	req := speed.Request{Dial: bd.dial, Clock: r.o.Clock, Budget: v.Budget, Trigger: trig,
		Link: speed.Link{Name: t.link}, Plan: speed.Plan{Direction: speed.DirectionBoth}, Meter: &speed.Meter{}}
	r.attempt(e.Code())
	wan := r.wanStart(j.ctx)
	res, ran := r.safeRunWith(ctx, e, req)
	r.settle(e.Code(), res, ran)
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
	switch {
	case j.ctx.Err() != nil:
		r.abortRow(j, "", ts, m0, causeOf(j.ctx), &u)
		return true
	case ctx.Err() != nil:
		r.abortRow(j, "", ts, m0, reasonCycleDeadline, &u)
		return false // the engine's own deadline: the next engine is tried (S2)
	}
	if bd.mismatch.Load() {
		res.RawJSON = withMark(res.RawJSON, "link_mismatch")
	}
	r.storeResult(j, rowBase{ts: ts, m0: m0}, res, &u)
	return false
}

// safeRunWith is safeRun for an engine of the set.
func (r *Runner) safeRunWith(ctx context.Context, e speed.Engine, req speed.Request) (res speed.Result, ran bool) {
	defer func() {
		if recover() != nil {
			r.logq.add(logLine{level: levelWarn, event: "speed_engine_panic", values: []kv{{"engine", e.Code()}}})
			res, ran = speed.Result{Reason: reasonEngineError}, false
		}
	}()
	res, err := e.Run(ctx, req)
	if err != nil {
		return speed.Result{Reason: reasonEngineError}, false
	}
	return res, true
}
