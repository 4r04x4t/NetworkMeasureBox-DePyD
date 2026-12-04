//go:build !router

package serve

import "sync/atomic"

// Outcome of one query (the query log's codes, brief N-12 4.7.2).
type Outcome int

// Outcomes counted.
const (
	OutQuery Outcome = iota
	OutBlocked
	OutCache
	OutForwarded
	OutFailed
	OutLocal
	OutBusy
)

// Stats are 64-bit atomic counters (safe on 32-bit targets).
type Stats struct {
	Queries, Blocked, Cached, Forwarded, Failed, Local, Busy, Dropped atomic.Uint64
	// SEC-FLOOD: over a client's rate, from outside the served segments, type ANY refused.
	Limited, Foreign, RefusedAny atomic.Uint64
}

func (s *Stats) count(o Outcome) {
	if s == nil {
		return
	}
	switch o {
	case OutQuery:
		s.Queries.Add(1)
	case OutBlocked:
		s.Blocked.Add(1)
	case OutCache:
		s.Cached.Add(1)
	case OutForwarded:
		s.Forwarded.Add(1)
	case OutFailed:
		s.Failed.Add(1)
	case OutLocal:
		s.Local.Add(1)
	case OutBusy:
		s.Busy.Add(1)
	}
}

// Counts is a copy for the status.
type Counts struct {
	Queries   uint64 `json:"queries"`
	Blocked   uint64 `json:"blocked"`
	Cached    uint64 `json:"cache"`
	Forwarded uint64 `json:"forwarded"`
	Failed    uint64 `json:"failed"`
	Local     uint64 `json:"local"`
	Dropped   uint64 `json:"dropped"`
	Limited   uint64 `json:"limited"`
	Foreign   uint64 `json:"foreign"`
	Refused   uint64 `json:"refused_any"`
}

// Snapshot reads the counters.
func (s *Stats) Snapshot() Counts {
	return Counts{Queries: s.Queries.Load(), Blocked: s.Blocked.Load(), Cached: s.Cached.Load(), Forwarded: s.Forwarded.Load(),
		Failed: s.Failed.Load(), Local: s.Local.Load(), Dropped: s.Dropped.Load() + s.Busy.Load(),
		Limited: s.Limited.Load(), Foreign: s.Foreign.Load(), Refused: s.RefusedAny.Load()}
}

// Restore sets the counters (the day's saved values after a restart).
func (s *Stats) Restore(c Counts) {
	s.Queries.Store(c.Queries)
	s.Blocked.Store(c.Blocked)
	s.Cached.Store(c.Cached)
	s.Forwarded.Store(c.Forwarded)
	s.Failed.Store(c.Failed)
	s.Local.Store(c.Local)
	s.Dropped.Store(c.Dropped)
	s.Busy.Store(0)
	s.Limited.Store(c.Limited)
	s.Foreign.Store(c.Foreign)
	s.RefusedAny.Store(c.Refused)
}
