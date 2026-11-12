package clock

import (
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
)

type fuzzTimer struct {
	tm      nmbclock.Timer
	due     time.Duration // on the Monotonic scale
	stopped bool
	fired   bool
}

// probe is an engine entry that logs when it fired: its id (creation order) and the elapsed
// count while it fired.
type probe struct {
	id      int
	due     int64
	elapsed int64
}

// fuzzState runs one script against a clock and checks the invariants after every step.
type fuzzState struct {
	t      *testing.T
	c      *FakeClock
	timers []*fuzzTimer
	lastM  time.Duration
	fired  []probe // probes fired during the current step, in firing order
}

// addProbe schedules a logging entry beside each timer, so the firing order is observable.
func (s *fuzzState) addProbe(d time.Duration) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	p := probe{id: len(s.timers), due: s.c.elapsed + int64(max(d, 0))}
	s.c.addLocked(&entry{fire: func(time.Time) {
		p.elapsed = s.c.elapsed
		s.fired = append(s.fired, p)
	}}, d)
}

func (s *fuzzState) step(op, arg byte) {
	switch op % 5 {
	case 0:
		s.c.Advance(time.Duration(arg) * time.Millisecond * 7)
	case 1:
		s.c.StepWall(time.Duration(int(arg)-128) * time.Second)
	case 2:
		m, _ := s.c.Monotonic()
		d := time.Duration(arg) * time.Millisecond * 5
		s.addProbe(d)
		s.timers = append(s.timers, &fuzzTimer{tm: s.c.NewTimer(d), due: m + d})
	case 3:
		if len(s.timers) > 0 {
			ft := s.timers[int(arg)%len(s.timers)]
			if !ft.fired {
				ft.stopped = true
			}
			ft.tm.Stop()
		}
	case 4:
		s.c.Suspend(time.Duration(arg) * time.Second)
	}
	s.check()
	s.checkOrder()
	s.fired = s.fired[:0]
}

// checkOrder: the probes of one step fired in due order, ties in creation order, each while the
// elapsed count was its due time.
func (s *fuzzState) checkOrder() {
	for i, p := range s.fired {
		if p.elapsed != p.due {
			s.t.Fatalf("probe %d due at %d fired at %d", p.id, p.due, p.elapsed)
		}
		if i > 0 {
			q := s.fired[i-1]
			if p.due < q.due || (p.due == q.due && p.id < q.id) {
				s.t.Fatalf("probe %d (due %d) fired after probe %d (due %d)", p.id, p.due, q.id, q.due)
			}
		}
	}
}

func (s *fuzzState) check() {
	m, _ := s.c.Monotonic()
	bt, _ := s.c.Boottime()
	if m < s.lastM || bt < m {
		s.t.Fatalf("monotonic %v after %v, boottime %v", m, s.lastM, bt)
	}
	s.lastM = m
	for _, ft := range s.timers {
		if ft.stopped || ft.fired {
			continue
		}
		v, got := received(ft.tm.C())
		if got {
			ft.fired = true
			// The wall moves with Monotonic during a step, so at the due time it was this.
			if want := s.c.Wall().Add(ft.due - m); !v.Equal(want) {
				s.t.Fatalf("timer due %v delivered wall %v, want %v", ft.due, v, want)
			}
		}
		if got != (m >= ft.due) {
			s.t.Fatalf("timer due %v at monotonic %v: fired %v", ft.due, m, got)
		}
	}
}

// FuzzClockScript runs random Advance, StepWall, NewTimer, Stop and Suspend steps and checks that
// time never runs backwards on the monotonic scales, that a timer fires exactly when due with the
// wall time of its due instant, and that entries fire in due order, ties in creation order.
func FuzzClockScript(f *testing.F) {
	f.Add([]byte{2, 10, 0, 20, 1, 0, 3, 0, 0, 255})
	f.Add([]byte{4, 3, 2, 1, 0, 1, 2, 200, 0, 143})
	f.Add([]byte{2, 10, 2, 5, 2, 5, 0, 30, 3, 1, 0, 9}) // three timers, two tied, fired in one step
	f.Fuzz(func(t *testing.T, script []byte) {
		if len(script) > 512 {
			return
		}
		s := &fuzzState{t: t, c: New(start(), nil)}
		s.lastM, _ = s.c.Monotonic()
		for i := 0; i+1 < len(script); i += 2 {
			s.step(script[i], script[i+1])
		}
	})
}
