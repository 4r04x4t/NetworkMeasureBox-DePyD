//go:build router

package runner

import (
	"slices"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// The router's further engines (packages RTPARITY, RTHTTPS-2): a job a person started runs
// LibreSpeed over plain HTTP after the iPerf3 servers, then each engine of More whose code is in
// speedtest.mixed_engines (Cloudflare and fast.com through the HTTPS broker). The schedule stays
// iPerf3 only, so the data budget of the automatic runs does not change.

// extraFor: a person's job has the HTTP engines to run, even with no iPerf3 server.
func (r *Runner) extraFor(j *job) bool {
	return (r.o.HTTP != nil || len(r.o.More) > 0) && j.origin != budget.OriginScheduled
}

// runExtra runs the further engines of a person's job in order; a stopped job runs nothing more.
func (r *Runner) runExtra(j *job, conf speedconf.Settings) {
	if !r.extraFor(j) {
		return
	}
	if r.o.HTTP != nil {
		r.runMaker(j, r.o.HTTP, conf)
	}
	for _, m := range r.o.More {
		if slices.Contains(conf.Speedtest.MixedEngines, m.Code) {
			r.runMaker(j, m, conf)
		}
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
