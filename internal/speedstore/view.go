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
// shared): the monotonic time always, the wall time only when the clock is synced.
func (s *Store) startMemory() {
	s.memSince, s.memMono = time.Time{}, s.o.Clock.Mono()
	s.noteSync(s.o.Clock.Wall())
}

// synced says whether the wall clock now counts into windows (round 3 B1): the kernel says it
// is synced (Options.Synced), and it is not before syncedFloor.
func (s *Store) synced(now time.Time) bool {
	if now.Before(syncedFloor()) {
		return false
	}
	if s.o.Synced == nil {
		return true
	}
	ok, known := s.o.Synced()
	return ok && known
}

// noteSync starts memSince at the first synced clock (s.mu held): the synced wall time less what
// the monotonic clock ran since the counters started, so the start is in synced time (a stale
// boot clock is never taken).
func (s *Store) noteSync(now time.Time) {
	if s.usageAt != PlaceMemory || !s.memSince.IsZero() || !s.synced(now) {
		return
	}
	s.memSince = now.Add(-max(s.o.Clock.Mono().Sub(s.memMono), 0))
}

// UsageView is the counters as they stand now (package M-04a): a copy in the windows of the
// wall clock (a window that has ended reads 0; nothing is written), for the data cap's
// admission, and which windows are whole. A window is not known when the stick's usage.json was
// refused, when the clock is not synced (or before syncedFloor), or when the counters live in memory and began
// after the window began: after a restart of nmbd or a detach of the stick, what was counted
// before is not here, and 0 would forget a reached cap (round 2, B1).
func (s *Store) UsageView() (Usage, UsageTrust) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usageViewLocked()
}

// usageViewLocked is UsageView with s.mu held.
func (s *Store) usageViewLocked() (Usage, UsageTrust) {
	u := s.usage
	u.Links = slices.Clone(s.usage.Links)
	now := s.o.Clock.Wall()
	switch {
	case s.errs[CodeStickUsage]:
		return u, UsageTrust{Reason: UntrustedStickRefused}
	case !s.synced(now):
		return u, UsageTrust{Reason: UntrustedClock}
	}
	u.roll(now, s.period())
	if s.usageAt != PlaceMemory {
		return u, UsageTrust{PeriodKnown: true, DayKnown: true}
	}
	s.noteSync(now)
	t := UsageTrust{PeriodKnown: !s.memSince.After(periodStart(now, s.period())), DayKnown: !s.memSince.After(dayStart(now))}
	if !t.PeriodKnown || !t.DayKnown {
		t.Reason = UntrustedSinceStart
	}
	return u, t
}
