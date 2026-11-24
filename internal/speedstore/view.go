package speedstore

import (
	"slices"
	"time"
)

// Why the counters cannot be trusted (status codes; package M-04a, brief M-04a D8 and round 2 B1).
const (
	UntrustedStickRefused = "stick_usage_refused" // the stick's usage.json was refused: it holds what memory lacks
	UntrustedClock        = "clock_unsynced"      // the wall clock counts into no window yet
	UntrustedSinceStart   = "counted_since_start" // memory only, begun after the window began (a restart, a detach)
)

// UsageTrust says which windows of UsageView are whole.
type UsageTrust struct {
	PeriodKnown bool   // the [data_cap] period was counted from its start
	DayKnown    bool   // the UTC day was counted from its start
	Reason      string // why a window is not known ("" when both are)
}

// startMemory notes that the counters start in memory now (s.mu held, or before the store is
// shared).
func (s *Store) startMemory() {
	s.memSince = time.Time{}
	if now := s.o.Clock.Wall(); !now.Before(syncedFloor()) {
		s.memSince = now
	}
}

// UsageView is the counters as they stand now (package M-04a): a copy in the windows of the
// wall clock (a window that has ended reads 0; nothing is written), for the data cap's
// admission, and which windows are whole. A window is not known when the stick's usage.json was
// refused, when the clock is before syncedFloor, or when the counters live in memory and began
// after the window began: after a restart of nmbd or a detach of the stick, what was counted
// before is not here, and 0 would forget a reached cap (round 2, B1).
func (s *Store) UsageView() (Usage, UsageTrust) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.usage
	u.Links = slices.Clone(s.usage.Links)
	now := s.o.Clock.Wall()
	switch {
	case s.errs[CodeStickUsage]:
		return u, UsageTrust{Reason: UntrustedStickRefused}
	case now.Before(syncedFloor()):
		return u, UsageTrust{Reason: UntrustedClock}
	}
	u.roll(now, s.period())
	if s.usageAt != PlaceMemory {
		return u, UsageTrust{PeriodKnown: true, DayKnown: true}
	}
	if s.memSince.IsZero() {
		s.memSince = now // the first set clock: counting into windows begins here
	}
	t := UsageTrust{PeriodKnown: !s.memSince.After(periodStart(now, s.period())), DayKnown: !s.memSince.After(dayStart(now))}
	if !t.PeriodKnown || !t.DayKnown {
		t.Reason = UntrustedSinceStart
	}
	return u, t
}
