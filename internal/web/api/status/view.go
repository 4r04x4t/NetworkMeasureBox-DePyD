//go:build !router

package status

import (
	"context"
	"time"

	"nmb/internal/clock"
	"nmb/internal/report/figures"
)

// The view's timings (brief 4.1, 4.5): markers polled once a second, the ping figures once a
// minute over the last 24 h.
const (
	pollEvery    = time.Second
	figuresEvery = time.Minute
	windowMs     = 24 * 60 * 60 * 1000
)

// marks are the cheap facts polled each second; a rebuild happens only when they moved.
type marks struct {
	line     string
	running  bool
	hasRun   bool
	nextRun  int64
	interval int64
	lastID   int64
}

// builder is the view's state between builds (bmu held).
type builder struct {
	built   bool
	marks   marks
	line    lineTracker
	minutes minuteRing
	figAt   clock.Mono
	figOK   bool // figures computed at least once
	figs    figureMembers
	speed   speedMembers
	speedID int64 // the newest id the speed members were read at; -1: never
}

func newBuilder() builder { return builder{speedID: -1} }

// Run polls and rebuilds until ctx ends; it builds once at the start.
func (v *View) Run(ctx context.Context) {
	t := v.d.Clock.NewTicker(pollEvery)
	defer t.Stop()
	for {
		v.Step()
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
	}
}

// Step is one poll: collect the probe's new minutes, read the markers, compute the figures
// when a minute passed, and rebuild when anything moved.
func (v *View) Step() {
	v.bmu.Lock()
	defer v.bmu.Unlock()
	b := &v.b
	now, wall := v.d.Clock.Mono(), v.d.Clock.Wall().UnixMilli()
	f := v.feed.Load()
	if f != nil && f.Probe != nil {
		b.minutes.collect(f.Probe(), wall)
	}
	m := v.marks(f, wall)
	figDue := !b.figOK || now.Sub(b.figAt) >= figuresEvery
	if figDue {
		b.figs = v.figures(f, wall)
		b.figAt, b.figOK = now, true
	}
	if b.built && !figDue && m == b.marks && m.lastID == b.speedID {
		return
	}
	if m.lastID != b.speedID || !b.built {
		var ok bool
		b.speed, ok = readSpeed(v.d.Rows)
		if ok { // a failed read is tried again at the next step, not hidden until the next row
			b.speedID = m.lastID
		}
	}
	b.marks, b.built = m, true
	v.store(v.encode(m, wall))
}

// marks reads the markers; the line tracker records a change of state at this wall time.
func (v *View) marks(f *Feed, wall int64) marks {
	var m marks
	state := ""
	if f != nil && f.Line != nil {
		state = f.Line()
	}
	m.line = v.b.line.observe(state, wall, v.d.InitialLine)
	if v.d.Runner != nil {
		st := v.d.Runner()
		m.hasRun, m.running, m.nextRun, m.interval = true, st.Running, st.NextRunTS, st.IntervalS
	}
	m.lastID = -1
	if v.d.Rows != nil {
		m.lastID = v.d.Rows.LastID()
	}
	return m
}

// figures computes the 24-h ping figures (once a minute, off the request path).
func (v *View) figures(f *Feed, wall int64) figureMembers {
	in := figures.Inputs{Window: figures.Window{Start: wall - windowMs, End: wall}}
	if f == nil || f.Probe == nil {
		return figureMembers{}
	}
	targets := f.Probe()
	in.Targets = make([]figures.Target, len(targets))
	for i := range targets {
		in.Targets[i] = figures.Target{ID: int64(i) + 1, Enabled: true}
	}
	partial := false
	if v.d.Window != nil {
		var ok bool
		in.Minutes, in.Outages, ok = v.d.Window(in.Start-minuteMs, wall)
		partial = !ok
	} else {
		in.Minutes = v.b.minutes.window(in.Start)
		if r := v.outages.Load(); r != nil {
			in.Outages, partial = readOutages(*r, in.Start)
		}
	}
	fm := figureMembersOf(figures.Compute(in), targets)
	if partial { // never an undercount: the availability and outage figures are not known
		fm.uptime, fm.outages, fm.total = nil, nil, nil
	}
	return fm
}

// scheduler is scheduler_status (4.17 scheduler.status rule): available only when the runner
// has a schedule.
func schedulerOf(m marks) scheduler {
	if !m.hasRun || m.interval <= 0 {
		return scheduler{Available: false}
	}
	s := scheduler{Available: true}
	if m.nextRun > 0 {
		n := m.nextRun
		s.NextRunTS = &n
	}
	return s
}

// measuringOf is is_measuring: the runner's lock is held (null without a runner).
func measuringOf(m marks) *bool {
	if !m.hasRun {
		return nil
	}
	r := m.running
	return &r
}
