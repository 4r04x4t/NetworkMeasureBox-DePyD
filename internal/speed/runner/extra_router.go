//go:build router

package runner

import (
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// The router's second engine (package RTPARITY): a job a person started runs LibreSpeed over
// plain HTTP after the iPerf3 servers. The schedule stays iPerf3 only, so the data budget of
// the automatic runs does not change.

// extraFor: a person's job has the HTTP engine to run, even with no iPerf3 server.
func (r *Runner) extraFor(j *job) bool {
	return r.o.HTTP != nil && j.origin != budget.OriginScheduled
}

// runExtra runs the HTTP engine of a person's job on the link of the default route, admitted
// against the shared budget like an iPerf3 server; a stopped job runs nothing more.
func (r *Runner) runExtra(j *job, conf speedconf.Settings) {
	if !r.extraFor(j) || j.ctx.Err() != nil {
		return
	}
	m := r.o.HTTP
	j.gen.current = m.Code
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
	r.runEngineWith(j, e, t, speed.Plan{Direction: speed.DirectionBoth}, deadline, v)
}
