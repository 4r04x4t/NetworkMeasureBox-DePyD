package speedstore

import (
	"context"
	"slices"
	"sort"

	"nmb/internal/ipc"
)

// VerbResults is the IPC verb of brief SPD-1 R18.
const VerbResults = "speed.results"

// Page bounds (brief SPD-1 R18): rows per answer, and the bytes of the rows in one answer, kept
// below ipc.MaxPayload with room for the rest of the answer.
const (
	MaxPageRows     = 50
	maxPageRowBytes = 48 << 10
)

// Args are the verb's arguments.
type Args struct {
	AfterID int64 `json:"after_id"`
	Limit   int   `json:"limit"`
}

// Page is the verb's answer: rows oldest first, whether more follow, where they came from, and
// the counters.
type Page struct {
	Store string `json:"store"`
	Rows  []Row  `json:"rows"`
	More  bool   `json:"more"`
	Usage Usage  `json:"usage"`
}

// Rows gives the rows after afterID from the stick while it is mounted (it holds more), else
// from memory. A limit outside 1..MaxPageRows is MaxPageRows.
func (s *Store) Rows(afterID int64, limit int) (Page, error) {
	if limit <= 0 || limit > MaxPageRows {
		limit = MaxPageRows
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	afterID = max(afterID, 0)
	place := PlaceMemory
	rows, more := s.mem.page(afterID, limit)
	if s.usb != nil && !s.sealed.Load() { // sealed: the newest rows are in memory only
		place = PlaceUSB
		var err error
		if rows, more, err = s.usb.rows(afterID, limit); err != nil {
			return Page{}, err
		}
	}
	rows, cut := fitBytes(rows)
	return Page{Store: place, Rows: rows, More: more || cut, Usage: s.usage}, nil
}

// LastID is the id of the newest row the store has given out (0: none yet). Ids grow by one.
func (s *Store) LastID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextID - 1
}

// fitBytes keeps the first rows whose lines fit maxPageRowBytes (at least one).
func fitBytes(rows []Row) ([]Row, bool) {
	total := 0
	for i, row := range rows {
		line, err := encodeLine(row)
		if err != nil {
			return rows[:i], true
		}
		if total += len(line); total > maxPageRowBytes && i > 0 {
			return rows[:i], true
		}
	}
	return rows, false
}

// Verb serves speed.results for the callers in callers (the root component only, D9).
func (s *Store) Verb(callers ipc.Callers) ipc.Verb {
	return ipc.Verb{Spec: ipc.Spec{Name: VerbResults, Callers: callers}, Handle: func(_ context.Context, req *ipc.Request) (any, error) {
		var a Args
		if len(req.Args) > 0 {
			if err := req.Decode(&a); err != nil {
				return nil, err
			}
		}
		if a.AfterID < 0 || a.Limit < 0 || a.Limit > MaxPageRows {
			return nil, ipc.NewError(ipc.CodeInvalid, "after_id or limit out of range")
		}
		p, err := s.Rows(a.AfterID, a.Limit)
		if err != nil {
			return nil, ipc.NewError(ipc.CodeUnavailable, "the rows cannot be read")
		}
		return p, nil
	}}
}

// Facts are what the status record shows of the store (codes and flags only).
type Facts struct {
	ResultsStore string
	UsageStore   string
	// UsageResetAtBoot: the counters are in memory only (no stick), so a boot or a restart of
	// nmbd starts them at 0 (the owner's rule: never on flash).
	UsageResetAtBoot bool
	// ResultsLostAtRestart: the rows are in memory only (no stick).
	ResultsLostAtRestart bool
	BadLines             int64
	Errors               []string
}

// Facts reports where the rows and the counters are and what failed.
func (s *Store) Facts() Facts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.factsLocked()
}

// snapshot is what Snapshot gave last.
type snapshot struct {
	facts Facts
	trust UsageTrust
}

// Snapshot is Facts and the trust of UsageView together, for a reader that must never wait on the
// store (the daemon's status record, also the one of its stop; DIAG-1 round 2): while another
// call holds the store (a write to the stick), it is the last snapshot taken, and ok is false
// when there is none yet.
func (s *Store) Snapshot() (f Facts, t UsageTrust, ok bool) {
	if !s.mu.TryLock() {
		if p := s.last.Load(); p != nil {
			return p.facts, p.trust, true
		}
		return Facts{}, UsageTrust{}, false
	}
	f = s.factsLocked()
	_, t = s.usageViewLocked()
	s.mu.Unlock()
	s.last.Store(&snapshot{facts: f, trust: t})
	return f, t, true
}

// factsLocked is Facts with s.mu held.
func (s *Store) factsLocked() Facts {
	f := Facts{ResultsStore: PlaceMemory, UsageStore: s.usageAt, UsageResetAtBoot: s.usageAt == PlaceMemory,
		ResultsLostAtRestart: s.usb == nil}
	if s.sealed.Load() {
		// the stop sealed the store: what comes now stays in memory, whatever the stick holds
		f.UsageStore, f.UsageResetAtBoot, f.ResultsLostAtRestart = PlaceMemory, true, true
	} else if s.usb != nil {
		f.ResultsStore = PlaceUSB
		f.BadLines = s.usb.bad
	}
	for code := range s.errs {
		f.Errors = append(f.Errors, code)
	}
	sort.Strings(f.Errors)
	f.Errors = slices.Compact(f.Errors)
	return f
}
