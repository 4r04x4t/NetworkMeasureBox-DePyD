package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Losses that become known after the answer that followed them (package M-02a-fix1, KF-0500
// and KF-0501). The results come in the order their outcomes are known: a request sent in the
// echo timeout before an answer is still in flight when that answer ends the target's run, and
// times out after it. In send order (RFC 3357's loss period, M-02 3.4) it is a loss of that
// run: it is no episode of its own, and when the run was one of an outage's it is a loss of
// that outage's row.

// episode is a target's last counted episode, as the span of send times whose losses are its
// own: from an answer (or, bounded false, from the beginning; for an episode made by a late
// loss: from that loss) to the answer after it.
type episode struct {
	has, bounded bool
	// run: the episode was a run that an answer ended (not made by a late loss).
	run      bool
	from, to clock.Mono
}

func (e episode) holds(tx clock.Mono) bool {
	return e.has && tx.Before(e.to) && (!e.bounded || !tx.Before(e.from))
}

// held is an outage that an answer has ended while requests of its deciding targets, sent
// before that answer, have no outcome yet. Its end stands; its row is handed over (Closed)
// with the result that leaves none of them in flight, which is one echo timeout after the end
// at most, so that the row holds every loss of the outage and is never changed once made.
type held struct {
	active bool
	row    Row
	entry  Entry
	// start and end on the monotonic clock; a resumed outage has no start there.
	start, end clock.Mono
	resumed    bool
}

// before: tx lies before the held outage's start (never, for one carried over a restart: no
// answer of a deciding target is older than its start in this run).
func (h *held) before(tx clock.Mono) bool { return !h.resumed && tx.Before(h.start) }

// closeOrHold ends the open outage at the send time of the answer r, and holds its row back
// while a loss of it may still come.
func (d *Detector) closeOrHold(r result.Result) (Event, bool) {
	h := held{start: d.startMono, end: r.TxMono, resumed: d.resumed}
	h.entry, _ = d.Entry()
	h.row = d.closeAt(r)
	if !d.owed(h.end) {
		return Event{Kind: Closed, Row: h.row}, true
	}
	h.active = true
	d.held = h
	return Event{}, false
}

// owed: a deciding target has a request in flight that was sent before end.
func (d *Detector) owed(end clock.Mono) bool {
	for i := range d.t {
		if !d.t[i].deciding {
			continue
		}
		if p := d.inFlight(i); !p.IsZero() && p.Before(end) {
			return true
		}
	}
	return false
}

// release hands the held row over once nothing of it is in flight any more. A result sent
// more than the gap bound and the line state's grace after the end releases it whatever the
// engine says: no request is in flight that long.
func (d *Detector) release(now clock.Mono) (Event, bool) {
	if !d.held.active || d.owed(d.held.end) && now.Sub(d.held.end) <= d.cfg.MaxGap+lineGrace {
		return Event{}, false
	}
	return d.Flush()
}

// Flush hands over the row of an ended outage that is still held back (the probe stops).
func (d *Detector) Flush() (Event, bool) {
	if !d.held.active {
		return Event{}, false
	}
	row := d.held.row
	d.held = held{}
	return Event{Kind: Closed, Row: row}, true
}

// lateLoss: a loss sent before the target's latest answer. It belongs to the last counted
// episode when it lies in that episode's span; else it is a micro episode of its own, which
// later late losses sent before the same answer join.
func (d *Detector) lateLoss(t *target, r result.Result) {
	if !t.ep.holds(r.TxMono) {
		d.counts.TargetMicro++
		t.ep = episode{has: true, bounded: true, from: r.TxMono, to: t.ans}
		return
	}
	d.heldLoss(t, r, t.ep.run && (!t.ep.bounded || d.held.before(t.ep.from)))
}

// heldLoss books a deciding target's loss on the held outage's row: one sent before the
// outage's end, of the target's run that made the outage (ownRun: the target has no answer
// between the outage's start and this loss).
func (d *Detector) heldLoss(t *target, r result.Result, ownRun bool) {
	if !d.held.active || !t.deciding || !ownRun || !r.TxMono.Before(d.held.end) {
		return
	}
	if r.Outcome == result.LostUnsendable {
		d.held.row.LostUnsendable++
	} else {
		d.held.row.LostTimeout++
	}
}
