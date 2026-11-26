package engine

import (
	"time"

	"nmb/internal/clock"
)

// finishAfterMs is how long after a minute's end it is finished: every request of it is then
// answered or lost (brief 3.6.1: the timeout plus FinishOffset).
const finishAfterMs = int64((Timeout + FinishOffset) / time.Millisecond)

// finishMinutes finishes every accumulator whose minute is over by the wall clock and has no
// request in flight (so a forward step of the wall clock does not cut a reply off), or that is
// older than staleMinute on the monotonic clock (a wall clock that went back).
func (e *Engine) finishMinutes(now clock.Mono) {
	wallMs := e.clk.Wall().UnixMilli()
	for i := range e.targets {
		t := &e.targets[i]
		// the older minute first: the RFC 3550 estimator runs in send order
		for _, ai := range t.olderFirst() {
			over := wallMs >= finishAt(t.acc[ai].Minute) && t.inflight[ai] == 0
			if t.acc[ai].Used && (over || now.Sub(t.first[ai]) >= staleMinute) {
				e.finish(i, ai)
			}
		}
	}
}

// finishAt is the wall ms at which minute m is finished.
func finishAt(m int64) int64 { return (m+1)*minuteMs + finishAfterMs }

// finish emits the summary of one accumulator and frees it. A request of it that is still
// pending (only after a jump of the wall clock) stays lost there; its reply is counted late.
// A minute without samples (sent 0: every due request failed locally or was dropped) is not
// emitted, as no minute is without a socket (brief 3.6.2, REQ-CL-0152: F-04b's sent >= 1); its
// gaps stay in the counters and in the reading's Last (the status's probe_<n>_why).
func (e *Engine) finish(i, ai int) {
	t := &e.targets[i]
	s := t.acc[ai].Summarize(i, &t.j3550, e.scratch)
	t.acc[ai].Used = false
	e.stats.minuteDone(s)
	if s.Sent > 0 {
		e.deps.Emit(s)
	}
}

// untilFinish is the time to the next minute that is due to be finished, by the wall clock. A
// minute with requests in flight waits for them (the expiry wakes the loop).
func (e *Engine) untilFinish() (time.Duration, bool) {
	wallMs := e.clk.Wall().UnixMilli()
	var best int64
	found := false
	for i := range e.targets {
		if at, ok := e.targets[i].nextFinish(); ok && (!found || at-wallMs < best) {
			best, found = at-wallMs, true
		}
	}
	return time.Duration(max(best, 0)) * time.Millisecond, found
}

// nextFinish is the wall ms of the target's earliest minute that waits for nothing but time.
func (t *target) nextFinish() (int64, bool) {
	var at int64
	found := false
	for ai := range t.acc {
		if a := &t.acc[ai]; a.Used && t.inflight[ai] == 0 && (!found || finishAt(a.Minute) < at) {
			at, found = finishAt(a.Minute), true
		}
	}
	return at, found
}

// olderFirst is the order of the target's two accumulators by their minute.
func (t *target) olderFirst() [2]int {
	if t.acc[1].Used && (!t.acc[0].Used || t.acc[1].Minute < t.acc[0].Minute) {
		return [2]int{1, 0}
	}
	return [2]int{0, 1}
}
