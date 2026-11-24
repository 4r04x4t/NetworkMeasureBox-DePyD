package speedstore

import "slices"

// UsageView is the counters as they stand now (package M-04a, brief M-04a D8): a copy in the
// windows of the wall clock (a window that has ended reads 0; nothing is written), for the data
// cap's admission. ok false: the counters cannot be trusted, so a cap must fail closed: the
// stick's usage.json was refused (it holds what was counted, and memory does not), or the wall
// clock lies before syncedFloor and counts into no window.
func (s *Store) UsageView() (Usage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.usage
	u.Links = slices.Clone(s.usage.Links)
	now := s.o.Clock.Wall()
	if s.errs[CodeStickUsage] || now.Before(syncedFloor()) {
		return u, false
	}
	u.roll(now, s.period())
	return u, true
}
