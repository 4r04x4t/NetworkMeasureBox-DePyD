package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Holes in the sends, and what a run must not reach over (package M-02a-fix2, KF-0503; brief
// M02A-R10: time the probe did not observe is never outage evidence).
//
// A hole is more than Config.MaxGap between two consecutive requests of one target, by their
// send times. The results come in the order their outcomes are known, so the result that
// shows a hole need not be that of the first request after it: that one may still be in
// flight (a timeout) when a later request is refused or answered. The sends between the
// latest result so far and the result being fed are therefore read from the engine
// (Config.InFlightAfter): every request sent in that time is in flight, or it would be the
// latest result. A hole is so judged at the first result of any request sent after it,
// whatever the order of the outcomes.
//
// At a hole the target's run ends, and an open outage ends at its last proven loss
// (probe_stopped). The first request after the hole becomes the target's floor: a loss sent
// before it that becomes known later joins no run, so no run and no threshold time reaches
// over the hole. A request that was not measured is a floor in the same way: it ends the run
// where it was sent, also when the losses sent just before it become known after it.

// maxWalk bounds the requests in flight that one result's walk reads.
const maxWalk = MaxWindow

func (t *target) beforeFloor(tx clock.Mono) bool { return !t.floor.IsZero() && tx.Before(t.floor) }

func (t *target) raiseFloor(tx clock.Mono) {
	if t.floor.IsZero() || tx.After(t.floor) {
		t.floor = tx
	}
}

// gap looks for a hole in the target's sends between its latest result so far and r, when r
// is the latest sent. It returns the event of an open outage that the hole ends.
func (d *Detector) gap(i int, r result.Result) (Event, bool) {
	t := &d.t[i]
	if !t.seen {
		return Event{}, false
	}
	// (for a result sent before the latest one there is nothing to walk: its neighbours were
	// read when that one came)
	after, found := d.hole(i, t.lastTx, r.TxMono)
	if !found {
		return Event{}, false
	}
	d.counts.Gaps++
	d.endRun(t)
	t.raiseFloor(after)
	if !d.open || !t.deciding {
		return Event{}, false
	}
	return Event{Kind: Closed, Row: d.stopped()}, true
}

// hole walks the target's sends from one result's send time to the next (from, to) over the
// requests in flight between them; after is the first request after the latest hole.
func (d *Detector) hole(i int, from, to clock.Mono) (after clock.Mono, found bool) {
	if d.cfg.InFlightAfter == nil {
		// the engine does not say what lies between: judged only when nothing older is in flight
		p := d.inFlight(i)
		return to, (p.IsZero() || !p.Before(to)) && to.Sub(from) > d.cfg.MaxGap
	}
	for n := 0; n < maxWalk && from.Before(to); n++ {
		next := d.cfg.InFlightAfter(i, from)
		if next.IsZero() || !next.Before(to) {
			next = to
		}
		if next.Sub(from) > d.cfg.MaxGap {
			after, found = next, true
		}
		from = next
	}
	return after, found
}

// lossBeforeFloor: a loss sent before the target's floor, known after it. It joins no run. Of
// an open outage that began before it, it is a loss all the same (the last proven loss).
func (d *Detector) lossBeforeFloor(t *target, r result.Result) {
	t.settle(r)
	if t.deciding && d.open {
		d.sawSample(r.TxMono)
		d.lostWhileOpen(t, r)
	}
}
