package sqlite

import (
	"context"
	"slices"
	"time"

	sq "github.com/ncruces/go-sqlite3"
)

// Health is the store's part of F-04b 3.14 Health() that C-02a can give: the file figures C-08
// reads and the writer's counts. Snapshot and migration fields come with C-02b and C-02c
// (fallback of B4: the fields as 3.14 lists them).
type Health struct {
	Profile       string
	PageSize      int64
	PageCount     int64
	FreelistCount int64
	AutoVacuum    int64
	LiveBytes     int64
	CapBytes      int64
	QueueFull     int64
	FailedWrites  int64
	Duplicates    int64

	// lifecycle (brief 2.13; C-02b)
	Mode           string
	CapSource      string
	CapExceeded    bool
	RunNotRAM      bool
	RefusedBytes   int64
	RefusedInRAM   bool
	Refused        []RefusedFile
	Replaced       []string
	RestoreFailed  string
	Snapshot       SnapshotStatus
	DirtyMinutes   int64
	LateBelowFloor int64
	HeldBackStep   int64
	RollupFloorMS  int64
	SkippedClock   int64
}

// SnapshotStatus is the `snapshot` object of brief 2.13.
type SnapshotStatus struct {
	LastOK, LastTry time.Time
	Result          string
	PersistBytes    int64
	Restarts        int
}

func modeName(m Mode) string {
	return [...]string{"live", "verify", "readonly"}[m]
}

func (s *Store) lifeHealth(h *Health) {
	h.Mode = modeName(s.mode)
	h.CapBytes, h.CapSource = s.effectiveCap()
	l := &s.life
	l.mu.Lock()
	h.RunNotRAM, h.RefusedBytes, h.RefusedInRAM = l.runNotRAM, l.refusedBytes, l.refusedInRAM
	h.Refused, h.Replaced, h.RestoreFailed = slices.Clone(l.refused), slices.Clone(l.replaced), l.restoreFailed
	h.Snapshot = SnapshotStatus{l.snapLastOK, l.snapLastTry, l.snapResult, l.snapPersist, l.snapRestarts}
	l.mu.Unlock()
	r := s.roll
	r.mu.Lock()
	h.DirtyMinutes, h.LateBelowFloor, h.HeldBackStep, h.RollupFloorMS = int64(len(r.dirty)), r.late, r.held, r.floor
	r.mu.Unlock()
	p := s.prune
	p.mu.Lock()
	h.CapExceeded, h.SkippedClock = p.capExceeded, p.skipped
	p.mu.Unlock()
}

// Health reads the file figures on a pooled connection and the counters.
func (s *Store) Health(ctx context.Context) (Health, error) {
	h := Health{Profile: s.prof.Name, CapBytes: s.prof.CapBytes,
		QueueFull: s.health.queueFull.Load(), FailedWrites: s.health.failedWrites.Load(), Duplicates: s.health.duplicates.Load()}
	err := s.read(ctx, func(r *stmts) error {
		for _, p := range []struct {
			q   string
			dst *int64
		}{{"PRAGMA page_size", &h.PageSize}, {"PRAGMA page_count", &h.PageCount},
			{"PRAGMA freelist_count", &h.FreelistCount}, {"PRAGMA auto_vacuum", &h.AutoVacuum}} {
			if err := readInt(r, p.q, p.dst); err != nil {
				return err
			}
		}
		return nil
	})
	h.LiveBytes = (h.PageCount - h.FreelistCount) * h.PageSize
	s.lifeHealth(&h)
	return h, err
}

func readInt(r *stmts, q string, dst *int64) error {
	_, err := r.one(q, func(st *sq.Stmt) error { *dst = st.ColumnInt64(0); return nil })
	return err
}
