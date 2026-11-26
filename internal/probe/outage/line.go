package outage

import "nmb/internal/clock"

// The line's episodes and the outages (order.go counts in send order; this is what keeps an
// outage from being counted twice). An outage is one line macro episode, counted when it
// ends. A line episode that touches an outage (it ends while the outage is open, or began
// before the outage's end, or the outage starts no later than the episode's last loss) is
// the outage's own and is not counted.
//
// An episode can end here before its outage opens: the decision's runs reach over a request
// that was not measured when that was fed before the losses around it were known, and an
// outage is proven only a threshold after its start. So an episode that ended with no answer
// of a deciding target sent after it waits: an outage that starts inside it or before it is
// still possible. It is dropped when such an outage opens, and counted as soon as a deciding
// target answers a request sent after it (no outage can then start that early: the runs
// begin after their target's latest answer, and a target that is not measured must not have
// answered since the start).

// maxWaiting bounds the episodes that wait; past it the oldest is counted.
const maxWaiting = 8

// waiting is a line episode that has ended and may yet be an outage's.
type waiting struct {
	last  clock.Mono
	macro bool
}

// endLine ends the line's episode in send order.
func (d *Detector) endLine() {
	if !d.line.active {
		return
	}
	first, last := d.line.first, d.line.last
	d.line = lineEpisode{}
	w := waiting{last: last, macro: last.Sub(first) >= MacroSpan}
	switch {
	case d.shadow.covers(first):
	case d.answeredAfter(last):
		d.countLine(w)
	default:
		if d.nWaiting == maxWaiting {
			d.countLine(d.waiting[0])
			d.nWaiting = copy(d.waiting[:], d.waiting[1:])
		}
		d.waiting[d.nWaiting] = w
		d.nWaiting++
	}
}

// answeredAfter: a deciding target has an answer sent after tx (known to the decision).
func (d *Detector) answeredAfter(tx clock.Mono) bool {
	for i := range d.t {
		if t := &d.t[i]; t.deciding && t.hasAns && t.ans.After(tx) {
			return true
		}
	}
	return false
}

func (d *Detector) countLine(w waiting) {
	if w.macro {
		d.counts.LineMacro++
	} else {
		d.counts.LineMicro++
	}
}

// settleLine goes through the waiting episodes after a deciding answer sent at tx or at an
// outage's start at tx (opened): an episode that lies before tx is counted; one that reaches
// an outage's start is the outage's own.
func (d *Detector) settleLine(opened bool, tx clock.Mono) {
	kept := 0
	for _, w := range d.waiting[:d.nWaiting] {
		switch {
		case opened && !w.last.Before(tx):
		case w.last.Before(tx):
			d.countLine(w)
		default:
			d.waiting[kept] = w
			kept++
		}
	}
	d.nWaiting = kept
}
