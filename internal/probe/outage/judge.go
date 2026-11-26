package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// judge: with no outage open, a loss of a deciding target may begin the line episode and may
// open the outage. The outage opens when, from the latest first loss on (its start), every
// deciding target is proven lost for the threshold: its run has MinProbes probes and reaches
// that far with no request in flight before its proven end (M02A-R5: a request that may yet be
// answered proves nothing). A target that is not measured proves no loss either; the outage
// opens without it only when it has no request in flight and no answer at or after the start.
func (d *Detector) judge(r result.Result) (Event, bool) {
	start, ok := d.latestFirst()
	if !ok {
		return Event{}, false
	}
	d.epActive = true
	last, ok := d.proven(start.first)
	if !ok || d.held.active {
		return Event{}, false // one outage at a time: the one before is not handed over yet
	}
	d.open, d.resumed, d.pending = true, false, false
	d.startMono, d.startBoot = start.first, d.bootMs(start.first)
	d.lastMono, d.lastWall, d.lastBoot = last, start.firstWall+last.Sub(start.first).Milliseconds(), d.bootMs(last)
	d.cur = Row{StartTS: start.firstWall, Cause: d.cause(r.TxMono)}
	d.beginBook(start.first, d.starter(start.first), false)
	d.settleLine(true, start.first)
	d.shadow = shadow{has: true}
	d.counts.Outages++
	return Event{Kind: Opened, Row: d.cur}, true // Feed fills in the losses counted so far
}

// proven: from start on every deciding target is proven lost for the threshold; last is the
// earliest of their proven ends.
func (d *Detector) proven(start clock.Mono) (last clock.Mono, ok bool) {
	for i := range d.t {
		t := &d.t[i]
		switch {
		case !t.deciding:
		case t.blind:
			// (asked now: a request sent since the target's last result has none yet)
			if !d.inFlight(i).IsZero() || t.hasAns && !t.ans.Before(start) {
				return last, false
			}
		case t.s.n < MinProbes || t.s.safe.Sub(start) < d.cfg.Threshold:
			return last, false
		case last.IsZero() || t.s.safe.Before(last):
			last = t.s.safe
		}
	}
	return last, true
}

// starter is a measured deciding target whose run began at first.
func (d *Detector) starter(first clock.Mono) int {
	for i := range d.t {
		if t := &d.t[i]; t.deciding && !t.blind && t.s.n > 0 && t.s.first == first {
			return i
		}
	}
	return 0 // (not reached: first is the first of such a run)
}

// down: the target's own run reaches the threshold with MinProbes probes (the cause's rule).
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

// latestFirst is the run that began last among the measured deciding targets; false when one
// of them has no run, or none is measured.
func (d *Detector) latestFirst() (run, bool) {
	var best run
	for i := range d.t {
		t := &d.t[i]
		if !t.deciding || t.blind {
			continue
		}
		if t.s.n == 0 {
			return run{}, false
		}
		if best.n == 0 || t.s.first.After(best.first) {
			best = t.s
		}
	}
	return best, best.n > 0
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
