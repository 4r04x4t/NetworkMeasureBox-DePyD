package engine

import (
	"errors"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/result"
)

// Outcome of a send error (brief 3.5; KF-0025).
type sendOutcome uint8

const (
	sentOK sendOutcome = iota
	// unsendable: the network or the router itself refused it (no route, link down, a local
	// firewall drop: EPERM): a lost sample at once, counted as lost_unsendable.
	unsendable
	// notMeasured: a fault of the probe or the box (a bad argument, a full buffer): no sample.
	notMeasured
)

// unsendableErrnos are the "lost (unsendable)" row of brief 3.5 and of
// spec/vectors/probe/send-classify.json. EPERM is a send the router itself refused (a local
// nft output drop): line loss, as the owner decided on 2026-11-28 (FIX-eperm, KF-0510). Only
// IPv4 sees it: on IPv6 the ping socket's sendto succeeds after a local drop (the kernel's
// icmpv6_push_pending_frames drops the error), and the request ends lost by timeout.
// EPERM is also the seccomp filter's default answer (internal/sandbox defaultAction), so
// sendto must stay allowed there whatever its arguments: an argument rule on sendto would turn
// the filter's refusals into fake outages (TestMipsSendtoHasNoArgumentRule).
func unsendableErrnos() []syscall.Errno {
	return []syscall.Errno{syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.EHOSTDOWN,
		syscall.ENODEV, syscall.EADDRNOTAVAIL, syscall.EPERM}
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
		e.outcome(i, result.NotMeasured, e.clk.Mono(), e.clk.Wall().UnixNano(), 0)
		return
	}
	seq, ctr := e.seq, e.counter
	// the clock is read right before the send; building the 64 bytes in between takes well
	// under a microsecond (the payload carries the send wall time for diagnosis, brief 3.4.2)
	txMono, txWall := e.clk.Mono(), e.clk.Wall()
	ai := e.accFor(i, txWall.UnixMilli()/minuteMs, txMono)
	acc := &t.acc[ai]
	if acc.Full() {
		// never send what the minute cannot hold: its reply would be foreign (a wall clock that
		// went back stretches a minute)
		acc.Drop()
		e.stats.add(&e.stats.overCapacity, 1)
		e.outcome(i, result.NotMeasured, txMono, txWall.UnixNano(), 0)
		return
	}
	msg, err := echo.Build(e.buf[:], t.fam, seq, echo.Token{Nonce: e.nonce, Gen: f.gen, Counter: ctr}, txWall.UnixNano())
	if err != nil {
		acc.NotSent()
		e.stats.addTarget(i, &e.stats.notMeasured)
		e.outcome(i, result.NotMeasured, txMono, txWall.UnixNano(), 0)
		return
	}
	sendErr := f.conn.Send(msg, t.addr)
	e.seq++
	e.counter++
	switch classify(sendErr) {
	case notMeasured:
		acc.NotSent()
		e.stats.addTarget(i, &e.stats.notMeasured)
		e.stats.sendError(sendErr)
		e.outcome(i, result.NotMeasured, txMono, txWall.UnixNano(), 0)
		return
	case unsendable:
		acc.AddUnsendable()
		e.stats.addTarget(i, &e.stats.sent)
		e.stats.addTarget(i, &e.stats.lostUnsendable)
		e.stats.sendError(sendErr)
		e.outcome(i, result.LostUnsendable, txMono, txWall.UnixNano(), 0)
		return
	}
	e.track(i, ai, pending{seq: seq, counter: ctr, gen: f.gen, fam: t.fam, target: i, acc: ai,
		minute: acc.Minute, index: acc.Add(), txMono: txMono, txWallNs: txWall.UnixNano()})
}

// track books a request that left the box and puts it into the pending table.
func (e *Engine) track(i, ai int, p pending) {
	e.stats.addTarget(i, &e.stats.sent)
	old := e.pend.put(p)
	if old.state == slotPending {
		// cannot happen within the table's size; the old request stays lost in its minute
		e.leaveMinute(old)
		e.stats.addTarget(old.target, &e.stats.lostTimeout)
		e.stats.add(&e.stats.pendingOverwritten, 1)
		e.outcome(old.target, result.LostTimeout, old.txMono, old.txWallNs, 0)
	}
	e.targets[i].inflight[ai]++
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
