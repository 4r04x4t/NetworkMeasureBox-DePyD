package clock

import (
	"sync"
	"time"
)

// schedule is the state shared by the real Timer and Ticker (O-F04-432): a one-slot channel fed
// by runtime timer callbacks only while their generation is current. Stop and Reset advance the
// generation and empty the slot under the lock, so no value of an earlier schedule arrives.
type schedule struct {
	c       *realClock
	mu      sync.Mutex
	ch      chan time.Time
	rt      *time.Timer
	gen     uint64
	pending bool
	period  time.Duration // 0 for a one-shot timer
	next    time.Duration // the ticker's next firing, as an offset from c.start
}

func newSchedule(c *realClock, period time.Duration) *schedule {
	return &schedule{c: c, ch: make(chan time.Time, 1), period: period}
}

// cancelLocked ends the current schedule and empties the slot; it reports whether it was pending.
func (s *schedule) cancelLocked() bool {
	was := s.pending
	if s.rt != nil {
		s.rt.Stop()
		s.rt = nil
	}
	s.gen++
	s.pending = false
	select {
	case <-s.ch:
	default:
	}
	return was
}

// armLocked starts a schedule that first fires after d.
func (s *schedule) armLocked(d time.Duration) {
	s.pending = true
	if s.period == 0 && d <= 0 {
		s.deliverLocked()
		s.pending = false
		return
	}
	s.next = time.Duration(s.c.Mono().ns) + d
	g := s.gen
	s.rt = time.AfterFunc(d, func() { s.fire(g) })
}

// deliverLocked puts the clock's wall time into the slot, dropping it when the slot is full.
func (s *schedule) deliverLocked() {
	select {
	case s.ch <- s.c.Wall():
	default:
	}
}

// fire is the runtime timer's callback for generation g.
func (s *schedule) fire(g uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g != s.gen || !s.pending {
		return
	}
	s.deliverLocked()
	if s.period == 0 {
		s.pending = false
		s.rt = nil
		return
	}
	now := time.Duration(s.c.Mono().ns)
	for s.next <= now {
		s.next += s.period // missed ticks are dropped, not queued
	}
	s.rt = time.AfterFunc(s.next-now, func() { s.fire(g) })
}

type realTimer struct{ s *schedule }

func (c *realClock) NewTimer(d time.Duration) Timer {
	s := newSchedule(c, 0)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armLocked(d)
	return realTimer{s}
}

func (t realTimer) C() <-chan time.Time { return t.s.ch }

func (t realTimer) Stop() bool {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	return t.s.cancelLocked()
}

func (t realTimer) Reset(d time.Duration) bool {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	was := t.s.cancelLocked()
	t.s.armLocked(d)
	return was
}

type realTicker struct{ s *schedule }

// tickerPanic is the text of the panic for a period of zero or less, as in the time package.
const tickerPanic = "clock: non-positive interval for NewTicker"

func (c *realClock) NewTicker(d time.Duration) Ticker {
	if d <= 0 {
		panic(tickerPanic)
	}
	s := newSchedule(c, d)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armLocked(d)
	return realTicker{s}
}

func (t realTicker) C() <-chan time.Time { return t.s.ch }

func (t realTicker) Stop() {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.s.cancelLocked()
}

func (t realTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("clock: non-positive interval for Ticker.Reset")
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.s.cancelLocked()
	t.s.period = d
	t.s.armLocked(d)
}
