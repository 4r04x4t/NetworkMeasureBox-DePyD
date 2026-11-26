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
	n           int
	timeouts    int64
	refused     int64
	first, last clock.Mono
	prev        clock.Mono // the result applied before
	seen        bool
	blind       bool // the latest result applied was not measured
	claimed     bool // its losses so far are in the row
	left        bool // it answered inside the outage: its later losses are not the outage's
}

// lineEpisode is the line's loss episode in send order: every deciding target that is
// measured is inside an episode, from the latest of their first losses to the last loss
// before one of them ends.
type lineEpisode struct {
	active      bool
	first, last clock.Mono
}

// booking is the row's loss counts: the lost requests of the deciding targets from the
// outage's start on (and, of a run that reaches over the start, from that run's first loss),
// sent before its end, up to a target's own first answer inside the outage.
type booking struct {
	active, resumed   bool
	start, end        clock.Mono
	ended             bool
	timeouts, refused int64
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

func (b *booking) until(end clock.Mono) { b.end, b.ended = end, true }

func (b *booking) add(timeouts, refused int64) {
	b.timeouts += timeouts
	b.refused += refused
}

// makeGroups puts the deciding targets into one group and every other target into its own.
func (d *Detector) makeGroups() {
	window := d.cfg.Window
	if window == 0 {
		window = DefaultWindow
	}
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
	}
	d.groups = append(d.groups, group{members: deciding, wait: make([]slot, 0, window*len(deciding))})
}

// order takes a result into its group and applies every result of the group that has no
// request sent before it in flight any more.
func (d *Detector) order(r result.Result) {
	g := &d.groups[d.t[r.Target].q.group]
	s := slot{tx: r.TxMono, target: r.Target, outcome: r.Outcome}
	if g.applied && s.tx.Before(g.done) {
		d.stale(s)
		return
	}
	if len(g.wait) == cap(g.wait) {
		d.applyFirst(g, 1) // more than the window waits: the oldest is counted now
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
// flight never gives one within the window. A loss is then counted where it can still be: in
// its target's episode if one is open, else as an episode of its own; an answer changes
// nothing.
func (d *Detector) stale(s slot) {
	t := &d.t[s.target]
	if !s.outcome.Lost() {
		return
	}
	if t.q.n == 0 {
		d.counts.TargetMicro++
		return
	}
	t.q.n++
	if s.outcome == result.LostUnsendable {
		t.q.refused++
	} else {
		t.q.timeouts++
	}
	if t.deciding {
		d.bookLoss(&t.q, s)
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
			if d.book.active && (d.book.resumed || !s.tx.Before(d.book.start)) {
				q.left, q.claimed = true, false
			}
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
	if s.outcome == result.LostUnsendable {
		q.refused++
	} else {
		q.timeouts++
	}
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

// bookLoss counts a deciding target's loss in the open or held outage's row.
func (d *Detector) bookLoss(q *ordered, s slot) {
	b := &d.book
	if !b.active || q.left || b.ended && !s.tx.Before(b.end) || s.tx.Before(b.start) {
		return
	}
	if !q.claimed && !b.resumed {
		// the target's first loss inside the outage: with it the whole episode so far, which
		// reaches back over the start or begins with this loss
		q.claimed = true
		b.add(q.timeouts, q.refused)
		return
	}
	q.claimed = true
	if s.outcome == result.LostUnsendable {
		b.add(0, 1)
	} else {
		b.add(1, 0)
	}
}

// beginBook starts the row's counting at an outage's start, or (resumed) where an outage of
// the run before is carried on, whose losses so far the booking holds already. At a start the
// episodes that reach it are the outage's runs: their losses counted so far are the row's.
func (d *Detector) beginBook(start clock.Mono, resumed bool) {
	d.book.active, d.book.resumed, d.book.start, d.book.ended = true, resumed, start, false
	for i := range d.t {
		q := &d.t[i].q
		q.claimed, q.left = false, false
		if !resumed && d.t[i].deciding && q.n > 0 && !q.last.Before(start) {
			q.claimed = true
			d.book.add(q.timeouts, q.refused)
		}
	}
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
	q.n, q.timeouts, q.refused = 0, 0, 0
}

// endLine ends the line's episode and counts it, unless it is an outage's.
func (d *Detector) endLine() {
	if !d.line.active {
		return
	}
	first, last := d.line.first, d.line.last
	d.line = lineEpisode{}
	switch {
	case d.shadow.covers(first):
	case last.Sub(first) >= MacroSpan:
		d.counts.LineMacro++
	default:
		d.counts.LineMicro++
	}
}
