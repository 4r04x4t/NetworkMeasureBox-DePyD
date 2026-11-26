package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// What is counted, in send order (package M-02a-fix1 round 2; KF-0500, KF-0501; M-02 3.4, RFC
// 3357 section 4: a loss period is a run of consecutive lost packets in the order they were
// sent). The results come in the order their outcomes are known, which depends on the round
// trips, on the echo timeout and on the engine's loop. So every result waits here until all
// requests sent before it have their outcome too (Config.InFlight says which are still in
// flight), and is then applied, oldest send first: to its target's loss episode, to the line's
// episode and to the open outage's row. Whatever order the outcomes came in, the same stream
// of sends gives the same counts. The wait is the echo timeout at most, and the memory is
// fixed: Window results per target.
//
// The deciding targets wait together (one group: the line's episode and the row need one order
// across them); every other target waits alone.

const (
	// DefaultWindow is Config.Window's value when it is 0; MaxWindow is its bound.
	DefaultWindow = 8
	MaxWindow     = 1024
)

// slot is one result that waits.
type slot struct {
	tx      clock.Mono
	target  int
	outcome result.Outcome
}

// group is the targets whose results are applied in one order.
type group struct {
	members []int
	wait    []slot // by send time; the capacity is fixed
	// done is the send time of the latest result applied.
	done    clock.Mono
	applied bool
}

// ordered is a target in send order: its loss episode, and its part in the open outage's row.
type ordered struct {
	group       int
	n           int // the losses of the open episode
	first, last clock.Mono
	prev        clock.Mono // the result applied before
	seen        bool
	blind       bool // the latest result applied was not measured
	// was is the last episode counted, for a loss that comes too late for the order (stale).
	was struct {
		has         bool
		first, last clock.Mono
	}
	tally // the row's part (book.go)
}

// Window is the window of each target (Config.Window, or DefaultWindow).
func (d *Detector) Window() int { return d.window }

// lineEpisode is the line's loss episode in send order: every deciding target that is
// measured is inside an episode, from the latest of their first losses to the last loss
// before one of them ends.
type lineEpisode struct {
	active      bool
	first, last clock.Mono
}

// shadow is the latest outage, for the line's episodes: an outage is one line macro episode
// (counted when it ends), so a line episode that ends while it is open, or began before its
// end, is the outage's and is not counted again. (None from before its start is left: an
// outage opens only when every request sent before its proof has its outcome.)
type shadow struct {
	has, ended bool
	to         clock.Mono
}

func (s *shadow) until(end clock.Mono) { s.to, s.ended = end, true }

func (s *shadow) covers(first clock.Mono) bool {
	return s.has && (!s.ended || first.Before(s.to))
}

// makeGroups puts the deciding targets into one group and every other target into its own.
func (d *Detector) makeGroups() {
	window := d.cfg.Window
	if window == 0 {
		window = DefaultWindow
	}
	d.window = window
	var deciding []int
	for i := range d.t {
		if d.t[i].deciding {
			deciding = append(deciding, i)
			continue
		}
		d.t[i].q.group = len(d.groups)
		d.groups = append(d.groups, group{members: []int{i}, wait: make([]slot, 0, window)})
	}
	for _, i := range deciding {
		d.t[i].q.group = len(d.groups)
		d.t[i].q.from = make([]since, len(d.t))
	}
	d.groups = append(d.groups, group{members: deciding, wait: make([]slot, 0, window*len(deciding))})
}

// order takes a result into its group and applies every result of the group that has no
// request sent before it in flight any more.
func (d *Detector) order(r result.Result) {
	g := &d.groups[d.t[r.Target].q.group]
	s := slot{tx: r.TxMono, target: r.Target, outcome: r.Outcome}
	if len(g.wait) == cap(g.wait) {
		d.applyFirst(g, 1) // more than the window waits: the oldest is counted now
		d.counts.Unordered++
	}
	if g.applied && s.tx.Before(g.done) {
		d.counts.Unordered++
		d.stale(s)
		return
	}
	at := len(g.wait)
	for at > 0 && s.tx.Before(g.wait[at-1].tx) {
		at--
	}
	g.wait = append(g.wait, slot{})
	copy(g.wait[at+1:], g.wait[at:])
	g.wait[at] = s
	front := d.front(g)
	n := 0
	for n < len(g.wait) && (front.IsZero() || g.wait[n].tx.Before(front)) {
		n++
	}
	d.applyFirst(g, n)
}

// front is the send time of the group's oldest request in flight (the zero Mono: none).
func (d *Detector) front(g *group) clock.Mono {
	var oldest clock.Mono
	for _, i := range g.members {
		if p := d.inFlight(i); !p.IsZero() && (oldest.IsZero() || p.Before(oldest)) {
			oldest = p
		}
	}
	return oldest
}

// applyFirst applies the group's first n waiting results.
func (d *Detector) applyFirst(g *group, n int) {
	for _, s := range g.wait[:n] {
		d.apply(s)
		g.done, g.applied = s.tx, true
	}
	g.wait = g.wait[:copy(g.wait, g.wait[n:])]
}

// stale: a result sent before one that is applied already. An engine that says what is in
// flight never gives one while the window holds what waits (Counts.Unordered counts them). A
// loss is then counted where it still can be, and never twice: in its target's open episode;
// else in the last counted one when it was sent inside that episode's span (the result that
// ended it was applied too early); else as a micro episode of its own, which later stale
// losses sent up to the latest applied result join. An answer changes nothing.
func (d *Detector) stale(s slot) {
	t := &d.t[s.target]
	q := &t.q
	if !s.outcome.Lost() {
		return
	}
	if t.deciding {
		d.bookLoss(q, s)
	}
	switch {
	case q.n > 0:
		q.n++
	case q.was.has && !s.tx.Before(q.was.first) && s.tx.Before(q.was.last):
	default:
		d.counts.TargetMicro++
		q.was.has, q.was.first, q.was.last = true, s.tx, d.groups[q.group].done
	}
}

// apply takes the next result in send order.
func (d *Detector) apply(s slot) {
	t := &d.t[s.target]
	q := &t.q
	if q.seen && s.tx.Sub(q.prev) > d.cfg.MaxGap {
		d.endEpisode(t) // the probe did not observe the target meanwhile
	}
	q.prev, q.seen = s.tx, true
	switch {
	case s.outcome.Lost():
		d.loss(t, s)
	case s.outcome == result.Answered:
		q.blind = false
		if t.deciding {
			d.endLine()
			d.bookAnswer(q)
		}
		d.endEpisode(t)
	default:
		d.endEpisode(t)
		q.blind = true
	}
}

// loss takes a lost request into its target's episode, the line's and the row.
func (d *Detector) loss(t *target, s slot) {
	q := &t.q
	if q.n == 0 {
		q.first = s.tx
	}
	q.n, q.last, q.blind = q.n+1, s.tx, false
	if !t.deciding {
		return
	}
	d.bookLoss(q, s)
	if d.line.active {
		d.line.last = s.tx
		return
	}
	first, all := d.allLosing()
	if all {
		d.line = lineEpisode{active: true, first: first, last: s.tx}
	}
}

// allLosing: every deciding target that is measured is inside an episode, and there is one;
// first is the latest of their first losses.
func (d *Detector) allLosing() (first clock.Mono, all bool) {
	for i := range d.t {
		q := &d.t[i].q
		switch {
		case !d.t[i].deciding || q.blind:
		case q.n == 0:
			return first, false
		case first.IsZero() || q.first.After(first):
			first = q.first
		}
	}
	return first, !first.IsZero()
}

// endEpisode ends the target's episode and counts it.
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
}
