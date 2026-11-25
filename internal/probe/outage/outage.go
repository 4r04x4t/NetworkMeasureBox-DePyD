// Package outage is the outage and loss-pattern engine (package M-02a, brief
// docs/briefs/M-02a.md; M-02's brief sections 3.1-3.6): a pure state machine fed with the
// probe's per-request outcomes (internal/probe/result). It reads no clock and no file; the
// times it works with are the results' own send times.
//
// The line is down when every deciding target (the public ones; the others only when there is
// no public one) has a run of consecutive lost results of at least MinProbes probes whose
// first and last loss lie at least Config.Threshold apart on the monotonic clock. A request
// the network refused to send is lost like one that timed out (KF-0025); one that was not
// measured is neither and ends the run. The outage starts at the latest first loss of those
// runs and ends at the send time of the first answered request of a deciding target; an answer
// of the local gateway never ends or hides one (KF-0026). Durations are on the monotonic clock
// (KF-0052).
//
// The results come in the order their outcomes are known, not in send order: a timeout is
// known Timeout after its send, an answer or a refused send at once (brief D2). So a loss sent
// before the target's latest answered request joins no run, an answer sent before a run began
// does not end it, and an answer sent inside a run ends all of it.
package outage

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Limits and fixed rules (M-02 brief 3.2, 3.4, 3.6, 3.7).
const (
	// MinProbes is the least number of lost probes of a deciding target's run (M02-R1).
	MinProbes = 3
	// MacroSpan: a loss episode whose proven span is at least this is macro, else micro.
	MacroSpan = 5 * time.Second
	// ResumeMax is the longest stop of the probe after which an open outage is carried on.
	ResumeMax = 120 * time.Second
	// MaxTargets bounds Config.Roles (the probe's own bound).
	MaxTargets = 16
	// stepTolerance: the wall and the monotonic length of an outage may differ by this much
	// before the row says the wall clock stepped.
	stepTolerance = 2 * time.Second
	// lineGrace is added to the gap bound before the line state is unknown (a timeout is known
	// only the echo timeout after its send).
	lineGrace = 2 * time.Second
)

// Role is what a target is to the decision.
type Role uint8

const (
	// Public targets decide.
	Public Role = iota
	// Gateway is the local router: it never decides while a public target exists.
	Gateway
)

// Codes of a row and of the line state; never translated, never a conclusion.
const (
	CauseAllLost        = "all_targets_lost"
	CauseGatewayAnswers = "internet_lost_gateway_answers"
	SrcMono             = "mono"
	SrcBoot             = "boottime"
	SrcWall             = "wall_uncertain"
	// EndProbeStopped: the row ends at its last proven loss because the probe stopped; what
	// the line did after it is not known.
	EndProbeStopped = "probe_stopped"
	ClockUnsynced   = "unsynced"
	LineUp          = "up"
	LineLosing      = "losing" // every deciding target is inside a run of losses, below the threshold
	LineDown        = "down"
	LineUnknown     = "unknown"
)

// Config is what the detector decides with.
type Config struct {
	Roles     []Role
	Threshold time.Duration
	// MaxGap: two results of one target sent further apart end that target's run.
	MaxGap time.Duration
	// RefMono and RefBoot are one reading of the monotonic clock and of the boot stamp, taken
	// together; BootOK false: the boot is not known, and no outage survives a restart.
	RefMono clock.Mono
	RefBoot clock.BootStamp
	BootOK  bool
}

// Kind is what an event tells.
type Kind uint8

const (
	Opened Kind = iota + 1
	Closed
	Resumed
)

// Event is a transition and the outage's row as it then stands.
type Event struct {
	Kind Kind
	Row  Row
}

// Counts are the detector's counters since it was made.
type Counts struct {
	Outages                  uint64
	LineMicro, LineMacro     uint64 // an outage is a line macro episode
	TargetMicro, TargetMacro uint64
	Gaps                     uint64
}

// run is a target's current run of consecutive lost results.
type run struct {
	n           int
	unsendable  int64
	first, last clock.Mono
	firstWall   int64
}

type target struct {
	role     Role
	deciding bool
	s        run
	// ans is the send time of the latest-sent answered request; epAns the answer that ended
	// the last counted episode.
	ans, epAns       clock.Mono
	hasAns, hasEpAns bool
	lastTx           clock.Mono
	seen             bool
	confirmed        bool // lost once since a restart (the resume rule)
	// blind: the target's latest result was not measured. It then says nothing and is left out
	// of the decision until it is measured again (a family without a socket must not keep
	// every outage from being seen).
	blind bool
}

// Detector is the state machine. It is not safe for concurrent use.
type Detector struct {
	cfg Config
	t   []target
	// The open outage: its row so far, its start on the monotonic clock (not after a restart)
	// and on the boot clock, and its last proven loss.
	open               bool
	cur                Row
	startMono          clock.Mono
	startBoot          int64
	lastMono           clock.Mono
	lastWall, lastBoot int64
	// resumed: carried over a restart; pending: not yet confirmed by a loss of every deciding
	// target.
	resumed, pending bool
	// ep is the line episode: every deciding target is inside a run.
	epActive        bool
	epFirst, epLast clock.Mono
	seen            clock.Mono // the latest send time of a deciding sample
	counts          Counts
}

// New makes a detector; nil for a configuration it cannot decide with.
func New(cfg Config) *Detector {
	if len(cfg.Roles) == 0 || len(cfg.Roles) > MaxTargets || cfg.Threshold <= 0 || cfg.MaxGap <= 0 {
		return nil
	}
	d := &Detector{cfg: cfg, t: make([]target, len(cfg.Roles))}
	public := false
	for _, r := range cfg.Roles {
		public = public || r == Public
	}
	for i, r := range cfg.Roles {
		d.t[i].role, d.t[i].deciding = r, r == Public || !public
	}
	return d
}

// Feed takes one result and reports the transition it made, if any.
func (d *Detector) Feed(r result.Result) (Event, bool) {
	if r.Target < 0 || r.Target >= len(d.t) || r.TxMono.IsZero() {
		return Event{}, false
	}
	t := &d.t[r.Target]
	if t.seen && r.TxMono.Sub(t.lastTx) > d.cfg.MaxGap {
		d.counts.Gaps++
		d.endRun(t)
	}
	if !t.seen || r.TxMono.After(t.lastTx) {
		t.lastTx, t.seen = r.TxMono, true
	}
	switch {
	case r.Outcome == result.Answered:
		return d.answered(t, r)
	case r.Outcome.Lost():
		return d.lost(t, r)
	}
	d.endRun(t)
	t.blind = true
	if d.open && t.deciding {
		d.cur.NotMeasured++
	}
	return Event{}, false
}

// answered: an answer ends the target's run unless it was sent before the run began, and ends
// the open outage when the target decides.
func (d *Detector) answered(t *target, r result.Result) (Event, bool) {
	if t.hasAns && !r.TxMono.After(t.ans) {
		return Event{}, false
	}
	t.ans, t.hasAns, t.blind = r.TxMono, true, false
	inRun := t.s.n > 0 && !r.TxMono.Before(t.s.first)
	var ev Event
	closed := false
	if t.deciding {
		d.sawSample(r.TxMono)
		switch {
		case !d.open:
		case d.pending:
			ev, closed = Event{Kind: Closed, Row: d.stopped()}, true
		case d.resumed || !r.TxMono.Before(d.startMono):
			ev, closed = Event{Kind: Closed, Row: d.closeAt(r)}, true
		}
	}
	if inRun {
		d.endRun(t)
		t.epAns, t.hasEpAns = r.TxMono, true
	}
	return ev, closed
}

// lost: a loss extends the target's run, unless it was sent before the target's latest answer.
func (d *Detector) lost(t *target, r result.Result) (Event, bool) {
	if t.hasAns && r.TxMono.Before(t.ans) {
		// known late: an episode that is over already. It is counted once, unless the answer
		// after it ended a counted episode (then it was that episode's last loss).
		if !t.hasEpAns || t.epAns != t.ans {
			d.counts.TargetMicro++
			t.epAns, t.hasEpAns = t.ans, true
		}
		return Event{}, false
	}
	t.s.add(r)
	t.blind = false
	if !t.deciding {
		return Event{}, false
	}
	d.sawSample(r.TxMono)
	if !d.open {
		return d.judge(r)
	}
	d.lostWhileOpen(t, r)
	return Event{}, false
}

// add takes one more loss into the run.
func (s *run) add(r result.Result) {
	if s.n == 0 || r.TxMono.Before(s.first) {
		s.first, s.firstWall = r.TxMono, r.TxWallMs
	}
	if s.n == 0 || r.TxMono.After(s.last) {
		s.last = r.TxMono
	}
	s.n++
	if r.Outcome == result.LostUnsendable {
		s.unsendable++
	}
}

// lostWhileOpen books a deciding target's loss on the open outage.
func (d *Detector) lostWhileOpen(t *target, r result.Result) {
	t.confirmed = true
	if d.pending && !d.allDeciding(func(t *target) bool { return t.confirmed }) {
		// not carried on yet: the row keeps the last proven loss of the run before
		return
	}
	d.pending = false
	if r.Outcome == result.LostUnsendable {
		d.cur.LostUnsendable++
	} else {
		d.cur.LostTimeout++
	}
	if d.lastMono.IsZero() || r.TxMono.After(d.lastMono) {
		d.lastMono, d.lastWall, d.lastBoot = r.TxMono, r.TxWallMs, d.bootMs(r.TxMono)
	}
}

// judge: with no outage open, a loss of a deciding target may begin the line episode and may
// open the outage.
func (d *Detector) judge(r result.Result) (Event, bool) {
	if !d.allDeciding(func(t *target) bool { return t.s.n > 0 }) {
		return Event{}, false
	}
	start := d.latestFirst()
	if !d.epActive {
		d.epActive, d.epFirst, d.epLast = true, start.first, start.first
	}
	if !r.TxMono.Before(d.epLast) {
		d.epLast = r.TxMono
	}
	if !d.allDeciding(d.down) {
		return Event{}, false
	}
	d.open, d.resumed, d.pending = true, false, false
	d.startMono, d.startBoot = start.first, d.bootMs(start.first)
	d.lastMono, d.lastWall, d.lastBoot = r.TxMono, r.TxWallMs, d.bootMs(r.TxMono)
	d.cur = Row{StartTS: start.firstWall, Cause: d.cause(r.TxMono)}
	for i := range d.t {
		if t := &d.t[i]; t.deciding && !t.blind {
			d.cur.LostUnsendable += t.s.unsendable
			d.cur.LostTimeout += int64(t.s.n) - t.s.unsendable
		}
	}
	d.counts.Outages++
	return Event{Kind: Opened, Row: d.cur}, true
}

// down: the target's run reaches the threshold with MinProbes probes.
func (d *Detector) down(t *target) bool {
	return t.s.n >= MinProbes && t.s.last.Sub(t.s.first) >= d.cfg.Threshold
}

// allDeciding: fn holds for every deciding target that is measured, and there is one.
func (d *Detector) allDeciding(fn func(*target) bool) bool {
	n := 0
	for i := range d.t {
		if t := &d.t[i]; t.deciding && !t.blind {
			if !fn(t) {
				return false
			}
			n++
		}
	}
	return n > 0
}

// latestFirst is the run that began last among the deciding targets (each has one).
func (d *Detector) latestFirst() run {
	var best run
	for i := range d.t {
		if t := &d.t[i]; t.deciding && t.s.n > 0 && (best.n == 0 || t.s.first.After(best.first)) {
			best = t.s
		}
	}
	return best
}

// cause is decided at the start: a gateway that is not down and answered within the threshold
// before now says the loss lies beyond it. A gateway that was not measured says nothing.
func (d *Detector) cause(now clock.Mono) string {
	for i := range d.t {
		t := &d.t[i]
		if !t.deciding && t.role == Gateway && t.hasAns && !d.down(t) && now.Sub(t.ans) <= d.cfg.Threshold {
			return CauseGatewayAnswers
		}
	}
	return CauseAllLost
}

func (d *Detector) sawSample(tx clock.Mono) {
	if d.seen.IsZero() || tx.After(d.seen) {
		d.seen = tx
	}
}

// endRun ends the target's run and counts its episode.
func (d *Detector) endRun(t *target) {
	if t.s.n == 0 {
		return
	}
	if t.s.last.Sub(t.s.first) >= MacroSpan {
		d.counts.TargetMacro++
	} else {
		d.counts.TargetMicro++
	}
	t.s = run{}
	if !t.deciding || !d.epActive || d.open {
		return // an open outage carries its episode until it closes
	}
	d.epActive = false
	if d.epLast.Sub(d.epFirst) >= MacroSpan {
		d.counts.LineMacro++
	} else {
		d.counts.LineMicro++
	}
}

// bootMs is m on the boot clock; 0 when the boot is not known.
func (d *Detector) bootMs(m clock.Mono) int64 {
	if !d.cfg.BootOK {
		return 0
	}
	return d.cfg.RefBoot.Ms + m.Sub(d.cfg.RefMono).Milliseconds()
}

// closeAt ends the open outage at the send time of the answer r.
func (d *Detector) closeAt(r result.Result) Row {
	row := d.cur
	row.DurationMs, row.DurationSrc = r.TxMono.Sub(d.startMono).Milliseconds(), SrcMono
	if d.resumed {
		row.DurationMs, row.DurationSrc = max(d.bootMs(r.TxMono)-d.startBoot, 0), SrcBoot
	}
	row.EndTS = row.StartTS + row.DurationMs
	if diff := r.TxWallMs - row.EndTS; diff > stepTolerance.Milliseconds() || diff < -stepTolerance.Milliseconds() {
		row.ClockStep = true
	}
	d.counts.LineMacro++
	d.finish()
	return row
}

// stopped ends the carried outage at its last proven loss (the probe had stopped).
func (d *Detector) stopped() Row {
	e, _ := d.Entry()
	row := e.stoppedRow()
	row.Resumed = true
	d.finish()
	return row
}

func (d *Detector) finish() {
	d.open, d.resumed, d.pending, d.epActive = false, false, false, false
	d.cur, d.startMono, d.lastMono = Row{}, clock.Mono{}, clock.Mono{}
}

// Open is the open outage's row so far.
func (d *Detector) Open() (Row, bool) { return d.cur, d.open }

// Counts are the counters.
func (d *Detector) Counts() Counts { return d.counts }

// LineState is the line as the detector knows it at now: unknown while no deciding sample is
// recent (also before the first one).
func (d *Detector) LineState(now clock.Mono) string {
	switch {
	case d.seen.IsZero() || now.Sub(d.seen) > d.cfg.MaxGap+lineGrace:
		return LineUnknown
	case d.open:
		return LineDown
	case d.epActive:
		return LineLosing
	}
	return LineUp
}
