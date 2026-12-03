package engine

import (
	"nmb/internal/probe/echo"
	"nmb/internal/probe/result"
	"nmb/internal/probe/sock"
	"nmb/internal/probe/timing"
)

// onPacket takes one datagram of a family's socket; a closed channel is a socket that ended
// (its reader stopped): it is closed and tried again ReopenEvery later.
func (e *Engine) onPacket(f *family, p sock.Packet, ok bool) {
	if !ok {
		if f.conn != nil {
			_ = f.conn.Close()
		}
		e.voidFamily(f)
		f.conn, f.packets, f.reason = nil, nil, ReasonSocketFailed
		f.nextOpen = e.clk.Mono().Add(ReopenEvery)
		e.stats.setSocket(f.fam, false, f.reason, sock.StampsNone, 0)
		return
	}
	s, kind := e.match(f, p)
	switch kind {
	case replyMatched:
		e.answer(s, p)
	case replyDuplicate:
		e.stats.add(&e.stats.duplicate, 1)
	case replyLate:
		e.stats.add(&e.stats.late, 1)
	default:
		e.stats.add(&e.stats.foreign, 1)
	}
}

// What a datagram is to the probe (brief 3.4.3).
type replyKind uint8

const (
	replyForeign replyKind = iota
	replyMatched
	replyDuplicate
	replyLate
)

// match finds the request a datagram answers. It counts only when it is an echo reply of the
// family, not cut (MSG_TRUNC), from the request's target address, with the request's sequence
// number and the request's token (nonce, socket generation, counter); the first such reply
// resolves the request, a second one is a duplicate, one after the timeout is late; anything
// else is foreign. A reply is never booked to another target (Python books an unknown source
// to target id 1, engine.py@ad3758c:285).
func (e *Engine) match(f *family, p sock.Packet) (*pending, replyKind) {
	if p.Trunc {
		return nil, replyForeign
	}
	r, err := echo.Parse(p.Head[:min(p.N, len(p.Head))], f.fam)
	if err != nil || r.Token.Nonce != e.nonce || r.Token.Gen != f.gen {
		return nil, replyForeign
	}
	s := e.pend.at(r.Seq)
	if s.state == slotFree || s.seq != r.Seq || s.counter != r.Token.Counter || s.gen != f.gen || s.fam != f.fam ||
		e.targets[s.target].addr != p.From.Unmap() {
		return nil, replyForeign
	}
	switch s.state {
	case slotAnswered:
		return s, replyDuplicate
	case slotExpired:
		return s, replyLate
	}
	if p.Mono.Sub(s.txMono) >= Timeout {
		// the timeout passed before the reply was read, though the expiry had not run yet
		e.resolve(s, slotExpired)
		e.stats.addTarget(s.target, &e.stats.lostTimeout)
		e.outcome(s.target, result.LostTimeout, s.txMono, s.txWallNs)
		return s, replyLate
	}
	return s, replyMatched
}

// answer books the round trip of a matched reply into its minute.
func (e *Engine) answer(s *pending, p sock.Packet) {
	rtt, src := timing.Select(timing.Readings{RTTMono: p.Mono.Sub(s.txMono), WallTx: s.txWallNs, WallRx: p.WallNs,
		KernelRx: p.KernelNs, KernelOK: p.KernelOK})
	t := &e.targets[s.target]
	open := t.acc[s.acc].Used && t.acc[s.acc].Minute == s.minute
	e.resolve(s, slotAnswered)
	// the line answered in time, whatever became of the request's minute
	e.noteRTT(s, rtt)
	e.outcome(s.target, result.Answered, s.txMono, s.txWallNs)
	acc := &t.acc[s.acc]
	if !open {
		// its minute was finished already (the wall clock jumped ahead): it is lost there, and
		// counted so, so that sent is always the sum of the outcomes
		e.stats.addTarget(s.target, &e.stats.lostTimeout)
		e.stats.add(&e.stats.late, 1)
		return
	}
	acc.Answer(s.index, timing.Micros(rtt))
	e.stats.addTarget(s.target, &e.stats.answered)
	e.stats.lastRTT(s.target, rtt)
	if src == timing.Kernel {
		e.stats.add(&e.stats.rttKernel, 1)
	} else {
		e.stats.add(&e.stats.rttMono, 1)
	}
}

// voidFamily: the socket of f ended (its reader stopped); its requests in flight can have no
// answer read any more. They are not measured: taken out of their minutes and of sent, never
// booked as lost by timeout (the line did not lose them). One whose minute is finished already
// was lost there, and is counted so.
func (e *Engine) voidFamily(f *family) {
	for i := range e.pend.slots {
		s := &e.pend.slots[i]
		if s.state != slotPending || s.fam != f.fam || s.gen != f.gen {
			continue
		}
		t := &e.targets[s.target]
		if acc := &t.acc[s.acc]; acc.Used && acc.Minute == s.minute {
			acc.Void(s.index)
			e.stats.subTarget(s.target, &e.stats.sent)
			e.stats.addTarget(s.target, &e.stats.notMeasured)
		} else {
			e.stats.addTarget(s.target, &e.stats.lostTimeout)
		}
		e.resolve(s, slotExpired)
		// no answer could be read any more: the line is not known to have lost it
		e.outcome(s.target, result.NotMeasured, s.txMono, s.txWallNs)
	}
}
