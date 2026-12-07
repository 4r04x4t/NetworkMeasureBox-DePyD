//go:build router

package runner

import (
	"slices"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// The router's further engines (packages RTPARITY, RTHTTPS-2, RTFIX3): a job a person started
// runs exactly the engines whose codes are in speedtest.mixed_engines, one after the other: the
// iPerf3 servers, LibreSpeed over plain HTTP, then Cloudflare and fast.com through the HTTPS
// broker. Before each further engine the runner settles (Settle: memory back to the system and a
// wait for MemAvailable), so one engine's buffers are gone before the next starts (fault 6). The
// schedule stays iPerf3 only, so the data budget of the automatic runs does not change.

// iperfCode is iPerf3's code in speedtest.mixed_engines.
const iperfCode = "iperf3"

// wanted: a person's job on the router runs an engine only when mixed_engines names it.
func wanted(conf speedconf.Settings, code string) bool {
	return slices.Contains(conf.Speedtest.MixedEngines, code)
}

// personServers are the iPerf3 servers of the job: a person's job has none unless iperf3 is in
// mixed_engines (RTFIX3: mixed_engines = cloudflare ran iPerf3 and LibreSpeed as well).
func (r *Runner) personServers(j *job, conf speedconf.Settings, servers []server) []server {
	if j.origin == budget.OriginScheduled || wanted(conf, iperfCode) {
		return servers
	}
	return nil
}

// extraFor: a person's job has a further engine to run, even with no iPerf3 server.
func (r *Runner) extraFor(j *job, conf speedconf.Settings) bool {
	if j.origin == budget.OriginScheduled {
		return false
	}
	return slices.ContainsFunc(r.extras(), func(m *EngineMaker) bool { return wanted(conf, m.Code) })
}

// extras are the further engines in their order.
func (r *Runner) extras() []*EngineMaker {
	all := make([]*EngineMaker, 0, 1+len(r.o.More))
	if r.o.HTTP != nil {
		all = append(all, r.o.HTTP)
	}
	return append(all, r.o.More...)
}

// runExtra runs the further engines of a person's job in order; a stopped job runs nothing more.
func (r *Runner) runExtra(j *job, conf speedconf.Settings) {
	if !r.extraFor(j, conf) {
		return
	}
	for _, m := range r.extras() {
		if !wanted(conf, m.Code) || j.ctx.Err() != nil {
			continue
		}
		if r.o.Settle != nil {
			r.o.Settle(j.ctx)
		}
		r.runMaker(j, m, conf)
	}
}

// runMaker runs one engine on the link of the default route, admitted against the shared budget
// like an iPerf3 server.
func (r *Runner) runMaker(j *job, m *EngineMaker, conf speedconf.Settings) {
	if j.ctx.Err() != nil {
		return
	}
	j.gen.current, j.gen.version = m.Code, m.Version
	deadline, overshoot := m.Bounds(conf)
	if r.o.Clock.Mono().Add(deadline).Sub(j.lockAt) > cycleBound {
		r.noRow(j, reasonCycleTime, "")
		return
	}
	e, err := m.Make(conf)
	if err != nil {
		r.errorRow(j, reasonEngineConfig)
		return
	}
	t, _, ok := r.defaultLink()
	if !ok {
		r.skipRow(j, "", reasonLinkMissing)
		return
	}
	usage, trust := r.o.Store.UsageView()
	v := budget.Admit(budget.Input{Origin: j.origin, Link: t.link, Facts: t.facts, Settings: conf, Usage: usage,
		Trust: trust, Overshoot: overshoot})
	if v.Reason != "" {
		r.capSkip(j, t, v.Reason)
		return
	}
	dir := m.Direction
	if dir == "" {
		dir = speed.DirectionBoth
	}
	r.runEngineWith(j, e, t, speed.Plan{Direction: dir}, deadline, v)
}
