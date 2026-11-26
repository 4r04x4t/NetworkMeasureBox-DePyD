package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// The row's lost probes, counted in send order (order.go; brief D19, notes N4): of every
// deciding target the losses sent before the outage's end, from the first loss of the run
// that made the outage (the decision's run: it began at or before the outage's start, and
// reaches over a request that was not measured when that was fed before the losses around it
// were known), up to the target's own first answer inside the outage.

// booking is the open or held outage's counts.
type booking struct {
	active, resumed   bool
	start, end        clock.Mono
	ended             bool
	timeouts, refused int64
}

// tally is a target's part: all its losses applied so far, and for every deciding target's
// present run in the decision how many of them were applied before that run's first loss
// (the mark). An outage starts at the first loss of one of those runs, so the losses a target
// has from any possible start are a difference when the outage opens.
type tally struct {
	timeouts, refused int64
	from              []since // by target; nil for a target that does not decide
	claimed           bool    // its losses are being added to the row
	left              bool    // it answered inside the outage: its later losses are not the outage's
}

// since is the tally as it stood before the first loss sent at or after mark.
type since struct {
	mark              clock.Mono
	set, based        bool
	timeouts, refused int64
}

// setMark: target j's run in the decision begins at first (or was found to begin there: a
// loss sent before the run's first became known). Nothing sent after it is applied yet in
// the group: the loss that told it was in flight until now, or is sent now.
func (d *Detector) setMark(j int, first clock.Mono) {
	if !d.t[j].deciding {
		return
	}
	for i := range d.t {
		if q := &d.t[i].q; q.from != nil {
			q.from[j] = since{mark: first, set: true}
		}
	}
}

// count takes an applied loss into the tally.
func (q *tally) count(s slot) {
	for j := range q.from {
		if f := &q.from[j]; f.set && !f.based && !s.tx.Before(f.mark) {
			f.based, f.timeouts, f.refused = true, q.timeouts, q.refused
		}
	}
	if s.outcome == result.LostUnsendable {
		q.refused++
	} else {
		q.timeouts++
	}
}

// since is the losses applied from target j's mark on.
func (q *tally) since(j int) (timeouts, refused int64) {
	f := q.from[j]
	if !f.based {
		return 0, 0 // nothing sent at or after the mark is applied yet
	}
	return q.timeouts - f.timeouts, q.refused - f.refused
}

func (b *booking) until(end clock.Mono) { b.end, b.ended = end, true }

// beginBook starts the row's counting at an outage's start, or (resumed) where an outage of
// the run before is carried on, whose losses so far the booking holds already. At a start
// every deciding target brings its losses applied so far: one that is in a run those of its
// run (from its own first loss, which may lie before the start: N4), any other (it is not
// measured at present) those sent from the start on, which is the first loss of the run of
// target starter.
func (d *Detector) beginBook(start clock.Mono, starter int, resumed bool) {
	if !resumed {
		d.book = booking{}
	}
	d.book.active, d.book.resumed, d.book.start = true, resumed, start
	for i := range d.t {
		t := &d.t[i]
		t.q.claimed, t.q.left = false, false
		if resumed || !t.deciding {
			continue
		}
		from := starter
		if t.s.n > 0 {
			from = i
		}
		timeouts, refused := t.q.since(from)
		t.q.claimed = true
		d.book.timeouts += timeouts
		d.book.refused += refused
	}
}

// bookLoss counts a deciding target's applied loss: in its tally, and in the row when it was
// sent before the end by a target that has not answered inside the outage. A target that
// brought nothing at the start (it was not measured, or the outage is carried over a restart)
// takes part from its first loss sent at or after the start.
func (d *Detector) bookLoss(q *ordered, s slot) {
	q.count(s)
	b := &d.book
	if !b.active || q.left || b.ended && !s.tx.Before(b.end) {
		return
	}
	if !q.claimed && s.tx.Before(b.start) {
		return
	}
	q.claimed = true
	if s.outcome == result.LostUnsendable {
		b.refused++
	} else {
		b.timeouts++
	}
}

// bookAnswer: a deciding target's answer is applied. While an outage's row is counted, the
// target has left the runs that made the outage. (No answer from before the start is applied
// that late: an outage opens only when every request sent before its proof has its outcome.)
func (d *Detector) bookAnswer(q *ordered) {
	if d.book.active {
		q.left, q.claimed = true, false
	}
}
