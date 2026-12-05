package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// The results in send order (package M-02a-fix1 round 2, M-02a-fix3; KF-0500 to KF-0506; M-02
// 3.4, RFC 3357 section 4: a loss period is a run of consecutive lost packets in the order they
// were sent). The results come in the order their outcomes are known, which depends on the
// round trips, on the echo timeout and on the engine's loop. So every result waits here until
// all requests sent before it have their outcome too (Config.InFlight says which are still in
// flight), and is then applied, oldest send first: to the decision, to its target's loss
// episode, to the line's episode and to the open outage's row. Whatever order the outcomes
// came in, the same stream of sends gives the same outages and counts. The wait is the echo
// timeout at most, and the memory is fixed: Window results per target.
//
// All targets wait together: the decision needs one order across the deciding targets, and
// the cause of an outage (did the gateway answer just before it?) one across all of them.

const (
	// DefaultWindow is Config.Window's value when it is 0; MaxWindow is its bound.
	DefaultWindow = 8
	MaxWindow     = 1024
)

// slot is one result that waits.
type slot struct {
	tx      clock.Mono
	wall    int64
	target  int
	outcome result.Outcome
}

// sentBefore: request a (sent at tx to target) was sent before request b. The requests of one
// round go out one after the other, in the targets' order; where a clock gives two of them
// the same instant, that order decides.
func sentBefore(aTx clock.Mono, a int, bTx clock.Mono, b int) bool {
	return aTx.Before(bTx) || !bTx.Before(aTx) && a < b
}

// group is the results that wait, and where the order stands.
type group struct {
	wait []slot // by send time; the capacity is fixed
	// done and doneTarget are the latest result applied.
	done       clock.Mono
	doneTarget int
	applied    bool
}

// ordered is a target in send order: its run of losses (the decision's run and the loss
// episode are the same thing), and what the decision knows of it.
type ordered struct {
	n           int // the losses of the open run
	first, last clock.Mono
	firstWall   int64
	prev        clock.Mono // the result applied before
	seen        bool
	// blind: the latest result applied was not measured, since blindSince.
	blind      bool
	blindSince clock.Mono
	// ans is the latest answer applied.
	ans       clock.Mono
	hasAns    bool
	confirmed bool // lost once since a restart (the resume rule)
	// lost is every loss applied so far; at[j] is what it was when target j's present run
	// began (nil for a target that does not decide). An outage starts where one of those runs
	// began, so what a target lost from the start on is a difference when the outage opens.
	lost tally
	at   []tally
	// was is the last episode counted, for a loss that comes too late for the order (stale).
	was struct {
		has         bool
		first, last clock.Mono
	}
}

// tally is a count of losses by kind.
type tally struct{ timeouts, refused int64 }

// lineEpisode is the line's loss episode: every deciding target that is measured is inside a
// run, from the latest of their first losses to the last loss before one of them ends.
type lineEpisode struct {
	active      bool
	first, last clock.Mono
}

// shadow is the latest outage, for the line's episodes: an outage is one line macro episode
// (counted when it ends), so a line episode that ends while it is open, or began before its
// end, is the outage's and is not counted again.
type shadow struct {
	has, ended bool
	to         clock.Mono
}

func (s *shadow) until(end clock.Mono) { s.to, s.ended = end, true }

func (s *shadow) covers(first clock.Mono) bool {
	return s.has && (!s.ended || first.Before(s.to))
}

// makeOrder sizes the window.
func (d *Detector) makeOrder() {
	d.window = d.cfg.Window
	if d.window == 0 {
		d.window = DefaultWindow
	}
	for i := range d.t {
		if d.t[i].deciding {
			d.t[i].q.at = make([]tally, len(d.t))
		}
	}
	d.g.wait = make([]slot, 0, d.window*len(d.t))
}

// order takes a result into its group and applies every result of the group that has no
// request sent before it in flight any more.
func (d *Detector) order(r result.Result) {
	g := &d.g
	s := slot{tx: r.TxMono, wall: r.TxWallMs, target: r.Target, outcome: r.Outcome}
	if len(g.wait) == cap(g.wait) {
		d.applyFirst(g, 1) // more than the window waits: the oldest is applied now
		d.counts.Unordered++
	}
	if g.applied && sentBefore(s.tx, s.target, g.done, g.doneTarget) || len(g.wait) == cap(g.wait) {
		d.counts.Unordered++
		d.stale(s)
		return
	}
	at := len(g.wait)
	for at > 0 && sentBefore(s.tx, s.target, g.wait[at-1].tx, g.wait[at-1].target) {
		at--
	}
	g.wait = append(g.wait, slot{})
	copy(g.wait[at+1:], g.wait[at:])
	g.wait[at] = s
	d.release()
}

// release applies the waiting results that have no request sent before them in flight.
func (d *Detector) release() {
	g := &d.g
	front, target := d.front()
	n := 0
	for n < len(g.wait) && (front.IsZero() || sentBefore(g.wait[n].tx, g.wait[n].target, front, target)) {
		n++
	}
	d.applyFirst(g, n)
}

// front is the oldest request in flight: its send time (the zero Mono: none) and target.
func (d *Detector) front() (oldest clock.Mono, target int) {
	for i := range d.t {
		if p := d.inFlight(i); !p.IsZero() && (oldest.IsZero() || p.Before(oldest)) {
			oldest, target = p, i
		}
	}
	return oldest, target
}

// applyFirst applies the group's first n waiting results, or fewer while the transitions that
// wait for More are full (the rest is applied with a later result).
func (d *Detector) applyFirst(g *group, n int) {
	k := 0
	for ; k < n && d.nEvents < maxEvents; k++ {
		s := g.wait[k]
		d.apply(s)
		g.done, g.doneTarget, g.applied = s.tx, s.target, true
	}
	g.wait = g.wait[:copy(g.wait, g.wait[k:])]
}

// stale: a result sent before one that is applied already. An engine that says what is in
// flight never gives one while the window holds what waits (Counts.Unordered counts them). A
// loss is then counted where it still can be, and never twice: in its target's open run and
// the open outage's row; else in the last counted episode when it was sent inside that
// episode's span (the result that ended it was applied too early); else as a micro episode of
// its own, which later stale losses sent up to the latest applied result join. An answer ends
// an open outage that began before it; it changes nothing else.
func (d *Detector) stale(s slot) {
	t := &d.t[s.target]
	q := &t.q
	if !s.outcome.Lost() {
		if s.outcome == result.Answered && t.deciding && d.nEvents < maxEvents && (d.resumed || !s.tx.Before(d.startMono)) {
			d.ends(s)
		}
		return
	}
	switch {
	case q.n > 0:
		q.n++
	case q.was.has && !s.tx.Before(q.was.first) && s.tx.Before(q.was.last):
	default:
		d.counts.TargetMicro++
		q.was.has, q.was.first, q.was.last = true, s.tx, d.g.done
	}
}

// apply takes the next result in send order.
func (d *Detector) apply(s slot) {
	t := &d.t[s.target]
	q := &t.q
	d.restarted(s)
	if q.seen && s.tx.Sub(q.prev) > d.cfg.MaxGap {
		d.hole(t) // the probe did not observe the target meanwhile
	}
	q.prev, q.seen = s.tx, true
	switch {
	case s.outcome.Lost():
		d.loss(t, s)
	case s.outcome == result.Answered:
		d.answer(t, s)
	default:
		d.unmeasured(t, s)
	}
}

// lineLoss takes a deciding target's loss into the line's episode, or begins one.
func (d *Detector) lineLoss(tx clock.Mono) {
	if d.line.active {
		d.line.last = tx
		return
	}
	if first, _, _, all := d.downSince(); all {
		d.line = lineEpisode{active: true, first: first, last: tx}
	}
}

// endEpisode ends the target's run and counts its episode.
func (d *Detector) endEpisode(t *target) {
	q := &t.q
	if q.n == 0 {
		return
	}
	if t.deciding {
		d.endLine()
	}
	if q.last.Sub(q.first) >= MacroSpan {
		d.counts.TargetMacro++
	} else {
		d.counts.TargetMicro++
	}
	// (the span to the result that ended it: the latest applied of its group, or this one)
	q.n, q.was.has, q.was.first, q.was.last = 0, true, q.first, q.prev
	if t.deciding && !d.open {
		d.settleRuns()
	}
}
