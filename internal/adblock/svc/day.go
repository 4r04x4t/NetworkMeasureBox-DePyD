//go:build !router

package svc

import (
	"time"

	"nmb/internal/adblock/serve"
)

// The day's counters (brief N-12 4.7.1): per calendar day in the box's zone, saved every 15
// minutes and at stop, so "today" survives a restart; counted_since_ts says from when.

func (s *Service) zone() *time.Location {
	if loc, ok := s.Clock.Location(); ok && loc != nil {
		return loc
	}
	return time.UTC
}

// restoreDay takes the saved counts of today (called with mu held).
func (s *Service) restoreDay() {
	now := s.Clock.Wall()
	s.since = now
	if s.st.Day == dayOf(now, s.zone()) && len(s.st.Counts) == 7 {
		c := s.st.Counts
		s.h.Stats.Restore(serve.Counts{Queries: c[0], Blocked: c[1], Cached: c[2], Forwarded: c[3], Failed: c[4], Local: c[5], Dropped: c[6]})
		if s.st.Since > 0 {
			s.since = time.Unix(s.st.Since, 0)
		}
	}
	s.st.Day = dayOf(now, s.zone())
}

// rollDay starts a new day at midnight.
func (s *Service) rollDay() {
	now := s.Clock.Wall()
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := dayOf(now, s.zone()); d != s.st.Day {
		s.h.Stats.Restore(serve.Counts{})
		s.h.Query.Reset()
		y, m, dd := now.In(s.zone()).Date()
		s.st.Day, s.since = d, time.Date(y, m, dd, 0, 0, 0, 0, s.zone())
	}
}

func (s *Service) saveDay() {
	c := s.h.Stats.Snapshot()
	s.mu.Lock()
	s.st.Counts = []uint64{c.Queries, c.Blocked, c.Cached, c.Forwarded, c.Failed, c.Local, c.Dropped}
	s.st.Since = s.since.Unix()
	st := s.st
	s.mu.Unlock()
	if err := s.Store.Save(st); err != nil {
		s.log("adblock_state_save_failed")
	}
}

func (s *Service) log(code string) {
	if s.Logf != nil {
		s.Logf(code)
	}
}
