package sqlite

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	sq "github.com/ncruces/go-sqlite3"
	"golang.org/x/sys/unix"

	"nmb/internal/clock"
	"nmb/internal/store"
)

// pruneState holds, per table, the last horizon and the Mono of that prune (O-F04-024), the
// newest ts of the rows that existed at Open, and since when the clock has been synchronised.
type pruneState struct {
	mu          sync.Mutex
	h0          map[string]int64
	m0          map[string]clock.Mono
	openNewest  map[string]int64
	syncedSince clock.Mono
	skipEvent   clock.Mono
	skipped     int64
	capEvent    bool
	capExceeded bool
	capSource   string
	capBytes    int64
}

func newPruneState() *pruneState {
	return &pruneState{h0: map[string]int64{}, m0: map[string]clock.Mono{}, openNewest: map[string]int64{}}
}

// PruneResult counts the rows deleted per table.
type PruneResult map[string]int64

// Prune deletes rows past their retention (F-04b 3.8, 3.14 Prune(now, clockSynced)), then holds
// the size cap. It never reads the wall clock: the caller passes now and whether the clock is
// synchronised. Without synchronisation nothing is deleted by age.
func (s *Store) Prune(ctx context.Context, now time.Time, clockSynced bool) (PruneResult, error) {
	return s.pruneBy(ctx, now, clockSynced, false)
}

// CleanupNow is the owner's "clean up now" (package HEAL-STORE, Python /api/storage/cleanup):
// Prune with the owner's days even when auto_cleanup is off. The clock rule still holds: without
// a synchronised clock nothing is deleted by age, only the size cap is held. It deletes rows of
// this database only, never a file.
func (s *Store) CleanupNow(ctx context.Context, now time.Time, clockSynced bool) (PruneResult, error) {
	return s.pruneBy(ctx, now, clockSynced, true)
}

func (s *Store) pruneBy(ctx context.Context, now time.Time, clockSynced, asked bool) (PruneResult, error) {
	out := PruneResult{}
	if s.readOnly {
		return out, store.Refused("readonly", nil)
	}
	own := s.owner()
	if (asked || !own.NoCleanup) && s.pruneAllowed(clockSynced) {
		for _, r := range own.apply(retentions()) {
			n, err := s.pruneTable(ctx, r, now)
			out[r.table] += n
			if err != nil {
				return out, err
			}
		}
	} else {
		s.skipNote(ctx)
	}
	n, err := s.holdCap(ctx)
	out["ping_sample"] += n
	return out, err
}

// pruneAllowed: the clock must have been synchronised for one full prune interval.
func (s *Store) pruneAllowed(synced bool) bool {
	p := s.prune
	p.mu.Lock()
	defer p.mu.Unlock()
	now := s.clk.Mono()
	if !synced {
		p.syncedSince = clock.Mono{}
		return false
	}
	if p.syncedSince.IsZero() {
		p.syncedSince = now
	}
	return now.Sub(p.syncedSince) >= PruneEvery
}

func (s *Store) skipNote(ctx context.Context) {
	p := s.prune
	p.mu.Lock()
	p.skipped++
	due := p.skipEvent.IsZero() || s.clk.Mono().Sub(p.skipEvent) >= SkipEventEvery
	if due {
		p.skipEvent = s.clk.Mono()
	}
	p.mu.Unlock()
	if due {
		s.eventCtx(ctx, "db_retention_skipped_clock", "warn", nil)
	}
}

// horizon is min(min(now, newest) − days, h0 + elapsed Mono) in ms (brief 2.6).
func (s *Store) horizon(st *stmts, r retention, now time.Time) (int64, error) {
	p := s.prune
	p.mu.Lock()
	h0, had := p.h0[r.table]
	m0 := p.m0[r.table]
	newest, known := p.openNewest[r.table]
	p.mu.Unlock()
	if had {
		var err error
		if newest, err = maxTS(st, r); err != nil {
			return 0, err
		}
		known = true
	}
	base := store.MS(now)
	if known && newest != emptyTS && newest < base {
		base = newest
	}
	h := base - int64(r.days)*day.Milliseconds()
	if had {
		h = min(h, h0+s.clk.Mono().Sub(m0).Milliseconds())
	}
	p.mu.Lock()
	p.h0[r.table], p.m0[r.table] = h, s.clk.Mono()
	p.mu.Unlock()
	return h, nil
}

// emptyTS stands for "no row": the newest ts of an empty table is unknown, not a time.
const emptyTS = int64(-1 << 62)

func maxTS(st *stmts, r retention) (int64, error) {
	var v int64
	_, err := st.one("SELECT coalesce(max("+r.col+"), "+strconv.FormatInt(emptyTS, 10)+") FROM "+r.table,
		func(q *sq.Stmt) error { v = q.ColumnInt64(0); return nil })
	return v, err
}

// loadNewest records the newest ts per table of the rows that existed at Open.
func (s *Store) loadNewest(ctx context.Context) error {
	return s.read(ctx, func(st *stmts) error {
		for _, r := range retentions() {
			v, err := maxTS(st, r)
			if err != nil {
				return err
			}
			s.prune.mu.Lock()
			s.prune.openNewest[r.table] = v
			s.prune.mu.Unlock()
		}
		return nil
	})
}

// pruneTable deletes in slices (one hour of raw rows, or SliceRows) and checkpoints passively
// after each slice of a big deletion, then runs incremental_vacuum (KF-0146).
func (s *Store) pruneTable(ctx context.Context, r retention, now time.Time) (int64, error) {
	var h int64
	if err := s.mwrite(ctx, 1, func(w *wtx) (err error) { h, err = s.horizon(w.s, r, now); return err }); err != nil {
		return 0, err
	}
	var total int64
	for {
		var n int64
		err := s.mwrite(ctx, SliceRows, func(w *wtx) (err error) { n, err = deleteSlice(w.s, r, h); return err })
		if err != nil {
			return total, err
		}
		total += n
		if n == 0 {
			break
		}
		if err := s.checkpoint(ctx); err != nil {
			return total, err
		}
	}
	if r.table == "ping_sample" && total > 0 {
		s.roll.raiseFloor(h)
	}
	if total > 0 {
		return total, s.vacuum(ctx)
	}
	return total, nil
}

// deleteSlice deletes one slice of r below h. Evidence events keep 730 days and the newest row
// of each kind before that horizon; network_state and time_zone_history keep their newest row
// before h; a speed test takes its corrections in the same transaction; open outages and own
// actions stay.
func deleteSlice(st *stmts, r retention, h int64) (int64, error) {
	if r.withoutRow {
		return st.exec("DELETE FROM "+r.table+" WHERE "+r.col+" < ?1 AND "+r.col+
			" < (SELECT coalesce(min("+r.col+"), 0) FROM "+r.table+") + ?2", h, SliceRaw.Milliseconds())
	}
	where := r.col + " < ?1"
	switch r.table {
	case "event":
		where += " AND (kind NOT IN (" + evidenceList() + ") OR (ts < ?2 AND id NOT IN " +
			"(SELECT max(id) FROM event e WHERE e.kind IN (" + evidenceList() + ") AND e.ts < ?2 GROUP BY e.kind)))"
	case "outage", "own_action":
		where += " AND end_ts IS NOT NULL"
	}
	if r.keepLast {
		where += " AND id <> (SELECT id FROM " + r.table + " WHERE ts < ?1 ORDER BY ts DESC, id DESC LIMIT 1)"
	}
	sel := "SELECT id FROM " + r.table + " WHERE " + where + " LIMIT " + strconv.Itoa(SliceRows)
	args := []any{h}
	if r.table == "event" {
		args = append(args, h-int64(EvidenceDays-r.days)*day.Milliseconds())
	}
	if r.table == "speedtest" {
		if _, err := st.exec("DELETE FROM speedtest_correction WHERE speedtest_id IN ("+sel+")", args...); err != nil {
			return 0, err
		}
	}
	return st.exec("DELETE FROM "+r.table+" WHERE id IN ("+sel+")", args...)
}

func evidenceList() string {
	k := evidenceKinds()
	return "'" + strings.Join(k, "','") + "'"
}

func (s *Store) checkpoint(ctx context.Context) error {
	return s.mwriteRaw(ctx, func(w *wtx) error {
		if err := w.s.c.Exec("PRAGMA wal_checkpoint(PASSIVE)"); err != nil {
			return err
		}
		_ = w.s.c.Exec("PRAGMA shrink_memory")
		return nil
	})
}

func (s *Store) vacuum(ctx context.Context) error {
	return s.mwriteRaw(ctx, func(w *wtx) error { return w.s.c.Exec("PRAGMA incremental_vacuum") })
}

// effectiveCap is the smaller of the profile cap and what RUN can hold (brief 2.6).
func (s *Store) effectiveCap() (int64, string) {
	limit, src := s.prof.CapBytes, "profile"
	var st unix.Statfs_t
	if unix.Fstatfs(int(s.dir.Fd()), &st) == nil { // #nosec G115 -- a descriptor fits an int
		s.life.mu.Lock()
		ref := s.life.refusedBytes
		s.life.mu.Unlock()
		run := int64(st.Blocks)*int64(st.Bsize) - s.prof.JournalSizeLimit - ref - CapMargin // #nosec G115 -- file system sizes fit int64
		run -= s.owner().MinFreeBytes                                                       // the owner's room kept free on the file system
		if run < limit {
			limit, src = max(run, 0), "run_size"
		}
	}
	return limit, src
}

// holdCap deletes the oldest hour of ping_sample while the file is over the cap, never samples
// of a dirty minute and never another table (brief 2.6); event once per run.
func (s *Store) holdCap(ctx context.Context) (int64, error) {
	limit, src := s.effectiveCap()
	var total int64
	exceeded := false
	for {
		used, err := s.usedBytes(ctx)
		if err != nil || used <= limit {
			break
		}
		var n, upto int64
		stop := s.oldestDirty()
		err = s.mwrite(ctx, SliceRows, func(w *wtx) error {
			var e error
			n, upto, e = deleteOldestHour(w.s, stop)
			return e
		})
		if err != nil {
			return total, err
		}
		if n == 0 {
			exceeded = true
			break
		}
		total += n
		s.roll.raiseFloor(upto)
		if err := s.vacuum(ctx); err != nil {
			return total, err
		}
	}
	s.prune.mu.Lock()
	first := total > 0 && !s.prune.capEvent
	s.prune.capEvent = s.prune.capEvent || total > 0
	s.prune.capExceeded, s.prune.capSource, s.prune.capBytes = exceeded, src, limit
	s.prune.mu.Unlock()
	if first {
		s.eventCtx(ctx, "db_size_cap_pruned", "warn", map[string]any{"rows": total})
	}
	return total, nil
}

func (s *Store) usedBytes(ctx context.Context) (int64, error) {
	var pc, fl, ps int64
	err := s.mwrite(ctx, 1, func(w *wtx) error {
		for _, x := range []struct {
			q string
			d *int64
		}{{"PRAGMA page_count", &pc}, {"PRAGMA freelist_count", &fl}, {"PRAGMA page_size", &ps}} {
			if err := readInt(w.s, x.q, x.d); err != nil {
				return err
			}
		}
		return nil
	})
	return (pc - fl) * ps, err
}

func (s *Store) oldestDirty() int64 {
	s.roll.mu.Lock()
	defer s.roll.mu.Unlock()
	stop := int64(1<<63 - 1)
	for k := range s.roll.dirty {
		stop = min(stop, k.ts)
	}
	return stop
}

func deleteOldestHour(st *stmts, stop int64) (n, upto int64, err error) {
	var lo int64
	found, err := st.one("SELECT min(ts) FROM ping_sample", func(q *sq.Stmt) error { lo = q.ColumnInt64(0); return nil })
	if err != nil || !found {
		return 0, 0, err
	}
	upto = min(lo+SliceRaw.Milliseconds(), stop)
	n, err = st.exec("DELETE FROM ping_sample WHERE ts < ?", upto)
	return n, upto, err
}
