package sqlite

import (
	"context"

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
	return h, err
}

func readInt(r *stmts, q string, dst *int64) error {
	_, err := r.one(q, func(st *sq.Stmt) error { *dst = st.ColumnInt64(0); return nil })
	return err
}
