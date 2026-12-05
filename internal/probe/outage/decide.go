package outage

import (
	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// The decision, read from the results in send order (order.go applies them; brief M02A-R2 to
// R10, R15; package M-02a-fix3). A target's run is its consecutive losses in send order. The
// line is down when every deciding target that is measured is in a run of MinProbes losses
// that reaches Config.Threshold past the latest of their first losses, which is the outage's
// start (R5: the losses are applied, so no request sent before them can still be answered). A
// target whose latest result was not measured takes no part, and must not have answered since
// the start. The outage ends at the first answer of a deciding target, by send time (R6); at a
// hole in a deciding target's sends, or when every deciding target has been unmeasured for
// more than the gap bound, it ends at its last loss (R10, probe_stopped).

// hole: more than the gap bound lies between two consecutive requests of the target.
func (d *Detector) hole(t *target) {
	d.counts.Gaps++
	d.endEpisode(t)
	if d.open && t.deciding {
		d.stop()
	}
}

// loss takes a lost request into its target's run, and judges the line by it.
func (d *Detector) loss(t *target, s slot) {
	q := &t.q
	if q.n == 0 {
		q.first, q.firstWall = s.tx, s.wall
		d.runBegins(s.target)
	}
	q.n, q.last, q.blind = q.n+1, s.tx, false
	if s.outcome == result.LostUnsendable {
		q.lost.refused++
	} else {
		q.lost.timeouts++
	}
	if !t.deciding {
		return
	}
	d.lineLoss(s.tx)
	if d.open {
		d.lossOpen(q, s)
		return
	}
	d.judge(s)
}

// runBegins notes what every deciding target has lost so far, for an outage that starts at
// the first loss of target j's run.
func (d *Detector) runBegins(j int) {
	if !d.t[j].deciding {
		return
	}
	for i := range d.t {
		if q := &d.t[i].q; q.at != nil {
			q.at[j] = q.lost
		}
	}
}

// lossOpen books a deciding target's loss on the open outage. One that was carried over a
// restart is carried on only when every measured deciding target is lost once in the new run
// (R15); the row counts the losses from the one that carries it on.
func (d *Detector) lossOpen(q *ordered, s slot) {
	q.confirmed = true
	if d.pending && !d.allMeasured(func(u *ordered) bool { return u.confirmed }) {
		return
	}
	d.pending = false
	if s.outcome == result.LostUnsendable {
		d.cur.LostUnsendable++
	} else {
		d.cur.LostTimeout++
	}
	d.lastMono, d.lastWall, d.lastBoot = s.tx, s.wall, d.bootMs(s.tx)
}

// allMeasured: fn holds for every deciding target that is measured, and there is one.
func (d *Detector) allMeasured(fn func(*ordered) bool) bool {
	n := 0
	for i := range d.t {
		if q := &d.t[i].q; d.t[i].deciding && !q.blind {
			if !fn(q) {
				return false
			}
			n++
		}
	}
	return n > 0
}

// judge: with no outage open, the loss just applied may complete the proof that the line is
// down.
func (d *Detector) judge(s slot) {
	start, wall, starter, ok := d.downSince()
	if !ok {
		return
	}
	for i := range d.t {
		q := &d.t[i].q
		switch {
		case !d.t[i].deciding:
		case q.blind:
			if q.hasAns && !q.ans.Before(start) {
				return // it answered inside what would be the outage
			}
		case q.n < MinProbes || q.last.Sub(start) < d.cfg.Threshold:
			return
		}
	}
	d.open, d.resumed, d.pending, d.answered = true, false, false, false
	d.startMono, d.startBoot = start, d.bootMs(start)
	d.lastMono, d.lastWall, d.lastBoot = s.tx, s.wall, d.bootMs(s.tx)
	d.cur = Row{StartTS: wall, Cause: d.cause(s.tx)}
	for i := range d.t {
		q := &d.t[i].q
		if !d.t[i].deciding {
			continue
		}
		// a target in a run: from its own first loss, which may lie before the start (N4);
		// one that is not measured at present: what it lost from the start on
		from := q.at[starter]
		if !q.blind {
			from = q.at[i]
		}
		d.cur.LostTimeout += q.lost.timeouts - from.timeouts
		d.cur.LostUnsendable += q.lost.refused - from.refused
	}
	d.counts.Outages++
	d.shadow = shadow{has: true}
	d.settleLine(start)
	d.emit(Opened, d.cur)
}

// downSince: every measured deciding target is in a run, and there is one; start is the
// latest of their first losses, wall its wall time, starter the target whose run began there.
func (d *Detector) downSince() (start clock.Mono, wall int64, starter int, ok bool) {
	for i := range d.t {
		q := &d.t[i].q
		switch {
		case !d.t[i].deciding || q.blind:
		case q.n == 0:
			return start, 0, 0, false
		case start.IsZero() || q.first.After(start):
			start, wall, starter = q.first, q.firstWall, i
		}
	}
	return start, wall, starter, !start.IsZero()
}

// cause is decided at the start: a gateway that is not down and answered within the threshold
// before now says the loss lies beyond it. A gateway that was not measured says nothing.
func (d *Detector) cause(now clock.Mono) string {
	if d.cfg.Portal != nil && d.cfg.Portal() {
		return CausePortal
	}
	for i := range d.t {
		t, q := &d.t[i], &d.t[i].q
		down := q.n >= MinProbes && q.last.Sub(q.first) >= d.cfg.Threshold
		if !t.deciding && t.role == Gateway && q.hasAns && !down && now.Sub(q.ans) <= d.cfg.Threshold {
			return CauseGatewayAnswers
		}
	}
	return CauseAllLost
}

// answer: an answered request ends its target's run, the line's episode and the open outage.
// (An outage carried over a restart that an answer meets before it is carried on ends where
// the run before left it.)
func (d *Detector) answer(t *target, s slot) {
	q := &t.q
	q.blind, q.ans, q.hasAns = false, s.tx, true
	if t.deciding {
		d.endLine()
		d.ends(s)
	}
	d.endEpisode(t)
}

// ends: a deciding target's answer ends the open outage.
func (d *Detector) ends(s slot) {
	switch {
	case !d.open:
	case d.pending:
		d.stop()
	default:
		d.close(s)
	}
}

// unmeasured: the request proves nothing. It ends the target's run where it was sent and never
// opens or closes an outage by what it says; but when every deciding target has been without
// a measurement for more than the gap bound, an open outage ends at its last loss.
func (d *Detector) unmeasured(t *target, s slot) {
	q := &t.q
	d.endEpisode(t)
	if !q.blind {
		q.blind, q.blindSince = true, s.tx
	}
	if !d.open || !t.deciding {
		return
	}
	d.cur.NotMeasured++
	for i := range d.t {
		if u := &d.t[i].q; d.t[i].deciding && (!u.blind || s.tx.Sub(u.blindSince) <= d.cfg.MaxGap) {
			return
		}
	}
	d.counts.Gaps++ // counted like a hole: the probe stopped observing
	d.stop()
}

// close ends the open outage at the send time of the answer s.
func (d *Detector) close(s slot) {
	row := d.cur
	row.DurationMs, row.DurationSrc = s.tx.Sub(d.startMono).Milliseconds(), SrcMono
	if d.resumed {
		row.DurationMs, row.DurationSrc = max(d.bootMs(s.tx)-d.startBoot, 0), SrcBoot
	}
	row.EndTS = row.StartTS + row.DurationMs
	if diff := s.wall - row.EndTS; diff > stepTolerance.Milliseconds() || diff < -stepTolerance.Milliseconds() {
		row.ClockStep = true
	}
	d.counts.LineMacro++
	d.shadow.until(s.tx)
	d.finish()
	d.emit(Closed, row)
}

// stop ends the open outage at its last loss: the probe stopped observing (a restart, a
// stall, a stretch without a measurement), and what the line did then is not known.
func (d *Detector) stop() {
	var row Row
	if d.resumed {
		e, _ := d.Entry()
		row = e.stoppedRow()
		row.Resumed = true
		d.shadow = shadow{} // its line episode of this run, if any, is counted by its own span
	} else {
		row = d.cur
		row.End, row.DurationSrc = EndProbeStopped, SrcMono
		row.DurationMs = d.lastMono.Sub(d.startMono).Milliseconds()
		row.EndTS = row.StartTS + row.DurationMs
		d.counts.LineMacro++
		d.shadow.until(d.lastMono)
	}
	d.finish()
	d.emit(Closed, row)
}

func (d *Detector) finish() {
	d.open, d.resumed, d.pending, d.answered = false, false, false, false
	d.cur, d.startMono, d.lastMono = Row{}, clock.Mono{}, clock.Mono{}
}

// restarted judges the stop between the run before and this one at the results applied while
// an outage of the run before is not carried on yet: a request sent more than ResumeMax after
// the saved last loss finds it ended (R15; Resume looked at the time of the start only, and
// the new probe may send nothing, or measure nothing, for long).
func (d *Detector) restarted(s slot) {
	if !d.open || !d.pending {
		return
	}
	if d.bootMs(s.tx)-d.lastBoot > ResumeMax.Milliseconds() {
		d.counts.Gaps++
		d.stop()
	}
}
