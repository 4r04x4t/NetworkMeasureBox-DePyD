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
// does not end it, and an answer sent inside a run ends all of it. Those rules decide when the
// line is down and when it is up again. What is counted (the loss episodes and a row's lost
// probes) is taken in send order instead, from every result once all requests sent before it
// have their outcome (order.go), so it does not depend on the order in which outcomes come.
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
	// InFlight gives the send time of a target's oldest request that has no outcome yet (the
	// zero Mono: none), as of the result being fed (engine.OldestInFlight). nil: nothing is
	// ever in flight (results in send order).
	InFlight func(target int) clock.Mono
	// InFlightAfter gives the send time of a target's earliest request in flight that was
	// sent after the given time (the zero Mono: none), as of the result being fed
	// (engine.InFlightAfter). With it a hole in the sends is told from requests that are only
	// not answered yet (hole.go). nil: a hole is judged only when nothing older is in flight.
	InFlightAfter func(target int, after clock.Mono) clock.Mono
	// Window is the most outcomes of one target that can be known while an older request of a
	// target is still in flight (echo timeout / interval, and some); 0: DefaultWindow. Past it
	// the oldest outcome is counted without waiting (order.go).
	Window int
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
	// Unordered: results that could not be counted in send order: the window was full (the
	// oldest waiting result was counted early), or the result was sent before one already
	// counted. 0 with an engine that says what is in flight and a window that fits it.
	Unordered uint64
}

// run is a target's current run of consecutive lost results.
type run struct {
	n           int
	first, last clock.Mono
	firstWall   int64
	// safe is the latest loss of the run sent before every request of the target that is still
	// in flight: up to it the run is proven, past it a request may yet be answered (the zero
	// Mono: none).
	safe clock.Mono
}

type target struct {
	role     Role
	deciding bool
	s        run
	// ans is the send time of the latest-sent answered request.
	ans    clock.Mono
	hasAns bool
	// q is the target in send order: what is counted (order.go).
	q         ordered
	lastTx    clock.Mono
	seen      bool
	confirmed bool // lost once since a restart (the resume rule)
	// pending is the send time of the target's oldest request in flight when its latest result
	// was fed (Config.InFlight).
	pending clock.Mono
	// floor: no loss sent before it joins a run: the first request after the latest hole in
	// the sends, or the latest request that was not measured (hole.go; the zero Mono: none).
	floor clock.Mono
	// blind: the target's latest result was not measured, since blindSince. It then proves no
	// loss; whether an outage may open without it is judge's rule.
	blind      bool
	blindSince clock.Mono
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
	// epActive: every deciding target is inside a run, as far as the outcomes are known (the
	// line state "losing"; the line episodes that are counted are order.go's).
	epActive bool
	seen     clock.Mono // the latest send time of a deciding sample
	counts   Counts
	// held is an outage that has ended, until its row is handed over (late.go).
	held held
	// The results in send order and what is counted from them (order.go).
	groups []group
	line   lineEpisode
	book   booking
	shadow shadow
	window int
	// The line episodes that have ended and wait to be known as an outage's or not (line.go).
	waiting  [maxWaiting]waiting
	nWaiting int
}

// New makes a detector; nil for a configuration it cannot decide with.
func New(cfg Config) *Detector {
	if len(cfg.Roles) == 0 || len(cfg.Roles) > MaxTargets || cfg.Threshold <= 0 || cfg.MaxGap <= 0 ||
		cfg.Window < 0 || cfg.Window > MaxWindow {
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
	d.makeGroups()
	return d
}

// Feed takes one result and reports the transition it made, if any. The result first takes
// part in the decision (in the order the outcomes are known), then in what is counted (in send
// order); an ended outage's row is handed over when nothing of it is in flight any more.
func (d *Detector) Feed(r result.Result) (Event, bool) {
	if r.Target < 0 || r.Target >= len(d.t) || r.TxMono.IsZero() {
		return Event{}, false
	}
	ev, changed := d.decide(r)
	d.order(r)
	switch {
	case !changed:
		return d.release(r.TxMono)
	case ev.Kind == Opened:
		ev.Row = d.row()
	}
	return ev, changed
}

// decide is the line's decision on one result.
func (d *Detector) decide(r result.Result) (Event, bool) {
	t := &d.t[r.Target]
	t.pending = d.inFlight(r.Target)
	ev, stopped := d.gap(r.Target, r)
	if !t.seen || r.TxMono.After(t.lastTx) {
		t.lastTx, t.seen = r.TxMono, true
	}
	var next Event
	var changed bool
	switch {
	case r.Outcome == result.Answered:
		next, changed = d.answered(t, r)
	case r.Outcome.Lost():
		next, changed = d.lost(t, r)
	default:
		next, changed = d.notMeasured(t, r)
	}
	if stopped {
		return ev, true // nothing opens or closes on the result that showed the gap
	}
	return next, changed
}

// notMeasured: the result proves nothing. It ends the target's run and never opens or closes
// an outage by what it says; but when every deciding target has been without a measurement
// for more than MaxGap, an open outage ends at its last proven loss (M02A-R10).
func (d *Detector) notMeasured(t *target, r result.Result) (Event, bool) {
	d.endRun(t)
	t.raiseFloor(r.TxMono) // the run ends where it was sent, whenever the losses before it are known
	if !t.blind {
		t.blind, t.blindSince = true, r.TxMono
	}
	if !d.open || !t.deciding {
		return Event{}, false
	}
	d.cur.NotMeasured++
	for i := range d.t {
		if u := &d.t[i]; u.deciding && (!u.blind || r.TxMono.Sub(u.blindSince) <= d.cfg.MaxGap) {
			return Event{}, false
		}
	}
	d.counts.Gaps++ // counted like a gap: the probe stopped observing
	return Event{Kind: Closed, Row: d.stopped()}, true
}

// answered: an answer ends the target's run unless it was sent before the run began, and ends
// the open outage when the target decides.
func (d *Detector) answered(t *target, r result.Result) (Event, bool) {
	if t.hasAns && !r.TxMono.After(t.ans) {
		t.settle(r)
		return Event{}, false
	}
	t.ans, t.hasAns, t.blind = r.TxMono, true, false
	inRun := t.s.n > 0 && !r.TxMono.Before(t.s.first)
	var ev Event
	closed := false
	if t.deciding {
		d.sawSample(r.TxMono)
		d.settleLine(false, r.TxMono)
		switch {
		case !d.open:
		case d.pending:
			ev, closed = Event{Kind: Closed, Row: d.stopped()}, true
		case d.resumed || !r.TxMono.Before(d.startMono):
			d.hold(r) // the Closed event is release's, in this Feed when nothing is owed
		}
	}
	if inRun {
		d.endRun(t)
	}
	t.settle(r)
	return ev, closed
}

// lost: a loss extends the target's run, unless it was sent before the target's latest answer.
func (d *Detector) lost(t *target, r result.Result) (Event, bool) {
	if t.hasAns && r.TxMono.Before(t.ans) {
		t.settle(r) // known late: a loss of a run that is over (it is counted in send order)
		return Event{}, false
	}
	if t.beforeFloor(r.TxMono) {
		d.lossBeforeFloor(t, r)
		return Event{}, false
	}
	first := t.s.first
	if t.s.add(r); t.s.first != first {
		d.setMark(r.Target, t.s.first) // the run begins, or begins earlier than was known
	}
	t.blind = false
	t.settle(r)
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
}

// settle moves the run's proven end after the result r of the target: to the run's last loss
// when no request sent before it is in flight any more, else to r itself when it is a loss of
// the run sent before the oldest request in flight.
func (t *target) settle(r result.Result) {
	s := &t.s
	switch {
	case s.n == 0:
	case t.pending.IsZero() || s.last.Before(t.pending):
		s.safe = s.last
	case r.Outcome.Lost() && r.TxMono.Before(t.pending) && !r.TxMono.Before(s.first) && (s.safe.IsZero() || r.TxMono.After(s.safe)):
		s.safe = r.TxMono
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
	if d.resumed && !d.book.active {
		// carried on from here: the row counts the losses sent from this one on (in send order)
		d.beginBook(r.TxMono, r.Target, true)
	}
	// the last proven loss moves only to a loss with no older request in flight
	proven := t.pending.IsZero() || r.TxMono.Before(t.pending)
	if proven && (d.lastMono.IsZero() || r.TxMono.After(d.lastMono)) {
		d.lastMono, d.lastWall, d.lastBoot = r.TxMono, r.TxWallMs, d.bootMs(r.TxMono)
	}
}

func (d *Detector) sawSample(tx clock.Mono) {
	if d.seen.IsZero() || tx.After(d.seen) {
		d.seen = tx
	}
}

// endRun ends the target's run in the decision; the line is then no longer losing.
func (d *Detector) endRun(t *target) {
	if t.s.n == 0 {
		return
	}
	t.s = run{}
	if t.deciding && !d.open {
		d.epActive = false
		d.settleRuns()
	}
}

func (d *Detector) inFlight(target int) clock.Mono {
	if d.cfg.InFlight == nil {
		return clock.Mono{}
	}
	return d.cfg.InFlight(target)
}

// bootMs is m on the boot clock; 0 when the boot is not known.
func (d *Detector) bootMs(m clock.Mono) int64 {
	if !d.cfg.BootOK {
		return 0
	}
	return d.cfg.RefBoot.Ms + m.Sub(d.cfg.RefMono).Milliseconds()
}

// closeAt ends the open outage at the send time of the answer r; the row's loss counts are
// filled in when it is handed over.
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
	d.shadow.until(r.TxMono)
	d.finish()
	return row
}

// stopped ends the open outage at its last proven loss: the probe stopped observing (a
// restart, a stall, a stretch without a measurement), and what the line did then is not known.
func (d *Detector) stopped() Row {
	var row Row
	if d.resumed {
		e, _ := d.Entry()
		row = e.stoppedRow()
		row.Resumed = true
		d.shadow = shadow{} // its line episode of this run, if any, is counted by its own span
	} else {
		row = d.row()
		row.End, row.DurationSrc = EndProbeStopped, SrcMono
		row.DurationMs = d.lastMono.Sub(d.startMono).Milliseconds()
		row.EndTS = row.StartTS + row.DurationMs
		d.counts.LineMacro++
		d.shadow.until(d.lastMono)
	}
	d.finish()
	return row
}

func (d *Detector) finish() {
	d.open, d.resumed, d.pending, d.epActive = false, false, false, false
	d.cur, d.startMono, d.lastMono = Row{}, clock.Mono{}, clock.Mono{}
}

// Open is the open outage's row so far.
func (d *Detector) Open() (Row, bool) {
	if !d.open {
		return Row{}, false
	}
	return d.row(), true
}

// row is the open outage's row with the losses counted so far.
func (d *Detector) row() Row {
	row := d.cur
	row.LostTimeout, row.LostUnsendable = d.book.timeouts, d.book.refused
	return row
}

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
