package engine

import (
	"errors"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
)

// Outcome of a send error (brief 3.5).
type sendOutcome uint8

const (
	sentOK sendOutcome = iota
	// unsendable: the network refused it (no route, link down): a lost sample at once.
	unsendable
	// notMeasured: a fault of the probe or the box (a refused call, a full buffer): no sample.
	notMeasured
)

// unsendableErrnos are the "lost (unsendable)" row of brief 3.5.
func unsendableErrnos() []syscall.Errno {
	return []syscall.Errno{syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.EHOSTDOWN,
		syscall.ENODEV, syscall.EADDRNOTAVAIL}
}

func classify(err error) sendOutcome {
	if err == nil {
		return sentOK
	}
	for _, e := range unsendableErrnos() {
		if errors.Is(err, e) {
			return unsendable
		}
	}
	return notMeasured
}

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
	out := classify(sendErr)
	if out == notMeasured {
		e.stats.addTarget(i, &e.stats.notMeasured)
		e.stats.sendError(sendErr)
		return
	}
	e.seq++
	e.counter++
	ai := e.accFor(i, txWall.UnixMilli()/minuteMs, txMono)
	idx := t.acc[ai].Add()
	if idx < 0 {
		e.stats.add(&e.stats.overCapacity, 1)
		return
	}
	e.stats.addTarget(i, &e.stats.sent)
	if out == unsendable {
		e.stats.addTarget(i, &e.stats.lostUnsendable)
		return
	}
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
