package engine

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/result"
)

// pendingState is where a request of the table stands. A slot keeps a resolved request until
// it is reused, so a second reply is told as a duplicate and a reply after the timeout as late.
type pendingState uint8

const (
	slotFree pendingState = iota
	slotPending
	slotAnswered
	slotExpired
)

// pending is one request.
type pending struct {
	state    pendingState
	seq      uint16
	counter  uint32
	gen      uint32
	fam      echo.Family
	target   int
	acc      int   // which of the target's accumulators
	minute   int64 // the minute that accumulator held at the send
	index    int   // the sample's index in it
	txMono   clock.Mono
	txWallNs int64
}

// pendingTable is indexed by sequence number modulo its size, a power of two at least the most
// requests that can be pending at once (targets x (timeout / interval + 3)): a sequence number
// is never reused while its request is pending (brief 3.4.2), and lookup is O(1) with no map.
type pendingTable struct {
	slots []pending
	mask  uint16
	open  int // slots in state slotPending
}

// maxSlots is the 16-bit sequence space.
const maxSlots = 1 << 16

func newPendingTable(most int) pendingTable {
	n := 16
	for n < most && n < maxSlots {
		n <<= 1
	}
	return pendingTable{slots: make([]pending, n), mask: uint16(n - 1)} // #nosec G115 -- n <= 65536
}

// put stores p in its slot and returns what was there before.
func (pt *pendingTable) put(p pending) pending {
	s := &pt.slots[p.seq&pt.mask]
	old := *s
	if old.state != slotPending {
		pt.open++
	}
	p.state = slotPending
	*s = p
	return old
}

func (pt *pendingTable) at(seq uint16) *pending { return &pt.slots[seq&pt.mask] }

// resolve ends a pending request.
func (pt *pendingTable) resolve(s *pending, to pendingState) {
	if s.state == slotPending {
		pt.open--
	}
	s.state = to
}

// resolve ends a pending request and takes it off its minute's count of requests in flight.
func (e *Engine) resolve(s *pending, to pendingState) {
	if s.state == slotPending {
		e.leaveMinute(*s)
	}
	e.pend.resolve(s, to)
}

// leaveMinute: a request of the minute is no longer in flight.
func (e *Engine) leaveMinute(p pending) {
	t := &e.targets[p.target]
	if t.acc[p.acc].Used && t.acc[p.acc].Minute == p.minute && t.inflight[p.acc] > 0 {
		t.inflight[p.acc]--
	}
}

// untilExpiry is the time from now to the earliest deadline; false when nothing is pending.
func (pt *pendingTable) untilExpiry(now clock.Mono) (time.Duration, bool) {
	if pt.open == 0 {
		return 0, false
	}
	var best time.Duration
	found := false
	for i := range pt.slots {
		if s := &pt.slots[i]; s.state == slotPending {
			d := s.txMono.Add(Timeout).Sub(now)
			if !found || d < best {
				best, found = d, true
			}
		}
	}
	return best, found
}

// expire marks every request whose timeout has passed as lost (its sample stays without an
// answer: minute.Lost).
func (e *Engine) expire(now clock.Mono) {
	if e.pend.open == 0 {
		return
	}
	for i := range e.pend.slots {
		s := &e.pend.slots[i]
		if s.state == slotPending && now.Sub(s.txMono) >= Timeout {
			e.resolve(s, slotExpired)
			e.stats.addTarget(s.target, &e.stats.lostTimeout)
			e.outcome(s.target, result.LostTimeout, s.txMono, s.txWallNs, 0)
		}
	}
}
