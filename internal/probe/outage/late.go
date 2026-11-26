package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// The row of an outage that has ended (package M-02a-fix1, KF-0501). The requests sent in the
// echo timeout before the answer that ends an outage are in flight then and time out after it;
// they are losses of the outage. A row is never changed once made, so it is made when the
// last of them is known.

// held is an outage that an answer has ended, until its row is handed over. Its end stands:
// from it on no outage is open and the line is up. Its Closed event is returned by the Feed
// that leaves no request of a deciding target, sent before the end, in flight: the Feed of
// the answer itself when there is none, else one echo timeout after the end at most. Until
// then the losses sent before the end are added to the row as they are counted (order.go).
type held struct {
	active bool
	row    Row
	entry  Entry
	end    clock.Mono
}

// hold ends the open outage at the send time of the answer r and keeps its row for release.
func (d *Detector) hold(r result.Result) {
	h := held{active: true, end: r.TxMono}
	h.entry, _ = d.Entry()
	h.row = d.closeAt(r)
	d.book.until(h.end)
	d.held = h
}

// owed: a deciding target has a request in flight that was sent before end. (A gateway's
// request is no loss of an outage and keeps no row waiting.)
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
//
// The wait is bounded in results, not in time: the detector reads no clock, and a held row
// means a request in flight, which the engine resolves (its timeout, or its stop) and feeds;
// the daemon flushes at its stop. A caller whose engine can end without resolving its
// requests must call Flush.
func (d *Detector) release(now clock.Mono) (Event, bool) {
	switch {
	case !d.held.active:
		return Event{}, false
	case !d.owed(d.held.end):
		return d.handOver() // every loss sent before the end is counted
	case now.Sub(d.held.end) <= d.cfg.MaxGap+lineGrace:
		return Event{}, false
	}
	return d.flushHeld()
}

// Flush hands over the row of an ended outage that is still held back (the probe stops), with
// the losses known by then: the results that still wait for an older request are counted
// first, in their order.
func (d *Detector) Flush() (Event, bool) {
	d.flushLine() // no outage opens any more: the line episodes that waited for one are counted
	return d.flushHeld()
}

func (d *Detector) flushHeld() (Event, bool) {
	if !d.held.active {
		return Event{}, false
	}
	g := &d.groups[len(d.groups)-1] // the deciding targets' group (makeGroups)
	d.applyFirst(g, len(g.wait))
	return d.handOver()
}

// handOver makes the held row with the losses counted.
func (d *Detector) handOver() (Event, bool) {
	row := d.held.row
	row.LostTimeout, row.LostUnsendable = d.book.timeouts, d.book.refused
	d.held = held{}
	return Event{Kind: Closed, Row: row}, true
}
