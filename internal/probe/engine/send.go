package engine

import (
	"nmb/internal/clock"
	"nmb/internal/probe/echo"
)

// A send that fails is unsendable, whatever the error (M-01 round 2, the TP-Link without a WAN
// route: every sendto failed with ENETUNREACH, and counting those as sent and lost showed 100 %
// loss of a line nothing was sent on). The request is in the minute's unsendable count, never
// in sent or lost, and the errno code of the last one is in the reading.

// sendRound sends one request to every target, back to back (Python engine.py@ad3758c:211-230).
// Each request is timed right before its own send (NF-M01-3).
func (e *Engine) sendRound() {
	for i := range e.targets {
		e.sendOne(i)
	}
}

func (e *Engine) sendOne(i int) {
	t := &e.targets[i]
	f := e.famOf(t.fam)
	if f.conn == nil {
		e.stats.addTarget(i, &e.stats.notMeasured)
		return
	}
	seq, ctr := e.seq, e.counter
	// the clock is read right before the send; building the 64 bytes in between takes well
	// under a microsecond (the payload carries the send wall time for diagnosis, brief 3.4.2)
	txMono, txWall := e.clk.Mono(), e.clk.Wall()
	msg, err := echo.Build(e.buf[:], t.fam, seq, echo.Token{Nonce: e.nonce, Gen: f.gen, Counter: ctr}, txWall.UnixNano())
	if err != nil {
		e.stats.addTarget(i, &e.stats.notMeasured)
		return
	}
	sendErr := f.conn.Send(msg, t.addr)
	e.seq++
	e.counter++
	ai := e.accFor(i, txWall.UnixMilli()/minuteMs, txMono)
	if sendErr != nil {
		t.acc[ai].NotSent()
		e.stats.addTarget(i, &e.stats.unsendable)
		e.stats.sendError(sendErr)
		return
	}
	idx := t.acc[ai].Add()
	if idx < 0 {
		e.stats.add(&e.stats.overCapacity, 1)
		return
	}
	e.stats.addTarget(i, &e.stats.sent)
	old := e.pend.put(pending{seq: seq, counter: ctr, gen: f.gen, fam: t.fam, target: i, acc: ai,
		minute: t.acc[ai].Minute, index: idx, txMono: txMono, txWallNs: txWall.UnixNano()})
	if old.state == slotPending {
		// cannot happen within the table's size; the old request stays lost in its minute
		e.leaveMinute(old)
		e.stats.add(&e.stats.pendingOverwritten, 1)
	}
	t.inflight[ai]++
}

// accFor is the accumulator of the target for the minute m: the one that holds it, else a free
// one, else the older one, which is finished first.
func (e *Engine) accFor(i int, m int64, now clock.Mono) int {
	t := &e.targets[i]
	for ai := range t.acc {
		if t.acc[ai].Used && t.acc[ai].Minute == m {
			return ai
		}
	}
	ai := 0
	switch {
	case !t.acc[0].Used:
	case !t.acc[1].Used:
		ai = 1
	default:
		if t.acc[1].Minute < t.acc[0].Minute {
			ai = 1
		}
		e.finish(i, ai)
	}
	t.acc[ai].Reset(m)
	t.first[ai], t.inflight[ai] = now, 0
	return ai
}
