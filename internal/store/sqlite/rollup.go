package sqlite

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const minuteMS = int64(60_000)

type minuteKey struct{ target, ts int64 }

// rollupState is the dirty set, the floor and the frozen windows of brief 2.5, in memory.
type rollupState struct {
	mu      sync.Mutex
	dirty   map[minuteKey]struct{}
	floor   int64 // minutes below it are never recomputed (ms)
	frozen  map[minuteKey]struct{}
	windows [][2]int64 // backward-step windows [g, f) in ms, for samples of minutes that had nothing
	late    int64      // late_below_floor
	held    int64      // held_back_step
}

func newRollupState() *rollupState {
	return &rollupState{dirty: map[minuteKey]struct{}{}, frozen: map[minuteKey]struct{}{}}
}

// mark records the minutes of stored samples (brief 2.5 watermark).
func (r *rollupState) mark(samples []store.Sample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range samples {
		ms := store.MS(x.TS)
		k := minuteKey{x.TargetID, ms - ms%minuteMS}
		switch {
		case k.ts < r.floor:
			r.late++
		case r.isFrozen(k):
			r.held++
		default:
			r.dirty[k] = struct{}{}
		}
	}
}

func (r *rollupState) isFrozen(k minuteKey) bool {
	_, ok := r.frozen[k]
	return ok
}

// raiseFloor moves the floor up (a deletion of raw samples up to ts); never down.
func (r *rollupState) raiseFloor(ts int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ts = (ts + minuteMS - 1) / minuteMS * minuteMS
	if ts <= r.floor {
		return
	}
	r.floor = ts
	for k := range r.dirty {
		if k.ts < ts {
			delete(r.dirty, k)
		}
	}
}

// due takes the dirty minutes settled at now (end + RollupSettle passed), in order.
func (r *rollupState) due(now time.Time) []minuteKey {
	r.mu.Lock()
	defer r.mu.Unlock()
	lim := store.MS(now.Add(-RollupSettle)) - minuteMS
	var out []minuteKey
	for k := range r.dirty {
		if k.ts <= lim {
			out = append(out, k)
			delete(r.dirty, k)
		}
	}
	slices.SortFunc(out, func(a, b minuteKey) int {
		if a.ts != b.ts {
			return int(a.ts - b.ts)
		}
		return int(a.target - b.target)
	})
	return out
}

// Rollup computes every settled dirty minute at now (F-04b 3.14 Rollup(now)); it never reads
// the clock itself. It returns the number of minutes written.
func (s *Store) Rollup(ctx context.Context, now time.Time) (int, error) {
	keys := s.roll.due(now)
	n := 0
	for len(keys) > 0 {
		part := keys[:min(len(keys), TxMaxRows/10)]
		keys = keys[len(part):]
		err := s.mwrite(ctx, len(part), func(w *wtx) error { return rollAll(w, part) })
		if err != nil {
			s.roll.markDirty(append(part, keys...))
			return n, err
		}
		n += len(part)
	}
	return n, nil
}

// rollAll computes the given minutes in one transaction.
func rollAll(w *wtx, keys []minuteKey) error {
	for _, k := range keys {
		if err := rollOne(w.s, k); err != nil {
			return err
		}
	}
	return nil
}

// markDirty puts minutes back in the dirty set (a rollup that failed).
func (r *rollupState) markDirty(keys []minuteKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range keys {
		r.dirty[k] = struct{}{}
	}
}

const (
	selMinuteSamples = "SELECT rtt_us FROM ping_sample WHERE target_id = ? AND ts >= ? AND ts < ? ORDER BY ts"
	upsMinute        = "INSERT INTO ping_minute(ts, target_id, sent, lost, rtt_min, rtt_avg, rtt_max, rtt_p95, jitter_us) " +
		"VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(target_id, ts) DO UPDATE SET sent = excluded.sent, " +
		"lost = excluded.lost, rtt_min = excluded.rtt_min, rtt_avg = excluded.rtt_avg, rtt_max = excluded.rtt_max, " +
		"rtt_p95 = excluded.rtt_p95, jitter_us = excluded.jitter_us"
)

func rollOne(st *stmts, k minuteKey) error {
	var rtts []store.Opt[int64]
	err := st.query(selMinuteSamples, func(q *sq.Stmt) error { rtts = append(rtts, optInt(q, 0)); return nil },
		k.target, k.ts, k.ts+minuteMS)
	if err != nil || len(rtts) == 0 {
		return err // no samples: no row (unknown, never uptime)
	}
	m := Summarize(rtts)
	_, err = st.exec(upsMinute, k.ts, k.target, m.Sent, m.Lost, m.RTTMin.Arg(), m.RTTAvg.Arg(), m.RTTMax.Arg(),
		m.RTTP95.Arg(), m.JitterUs.Arg())
	return err
}

// Summarize is the minute formula of F-04b 3.5.4 over the samples of one minute in ts order:
// sent = all, lost = those without an RTT; min, max, floor of the mean; p95 by nearest rank at
// the 0-based index (95·n + 99)/100 − 1 (O-F04-031); jitter the floor of the mean absolute
// difference of consecutive RTTs (Python's rule, database.py@ad3758c rollup_minutes).
func Summarize(rtts []store.Opt[int64]) store.Minute {
	m := store.Minute{Sent: int64(len(rtts))}
	var ok []int64
	for _, r := range rtts {
		if v, has := r.Get(); has {
			ok = append(ok, v)
		}
	}
	m.Lost = m.Sent - int64(len(ok))
	n := int64(len(ok))
	if n == 0 {
		return m
	}
	if n > 1 {
		var j int64
		for i := 1; i < len(ok); i++ {
			j += abs64(ok[i] - ok[i-1])
		}
		m.JitterUs = store.Some(j / (n - 1))
	}
	s := slices.Clone(ok)
	slices.Sort(s)
	var sum int64
	for _, v := range s {
		sum += v
	}
	m.RTTMin, m.RTTMax, m.RTTAvg = store.Some(s[0]), store.Some(s[n-1]), store.Some(sum/n)
	m.RTTP95 = store.Some(s[(95*n+99)/100-1])
	return m
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// ClockStepped is told of a wall-clock step (F-04d 4.9.1 ClockSteps; C-05 or nmbd passes it):
// at is the wall time after the step, offset new minus old. A backward step freezes every minute
// of [at, at−offset) that already has a row or samples (brief 2.5, O-F04-023): its value from the
// samples stored before the step is computed now and kept.
func (s *Store) ClockStepped(ctx context.Context, at time.Time, offset time.Duration) error {
	if offset >= 0 {
		return nil
	}
	g := store.MS(at)
	f := g - offset.Milliseconds()
	return s.mwrite(ctx, 1, func(w *wtx) error { return s.freeze(w.s, g, f) })
}

const selWindowMinutes = "SELECT DISTINCT target_id, ts - ts % 60000 FROM ping_sample WHERE ts >= ?1 AND ts < ?2 " +
	"UNION SELECT target_id, ts FROM ping_minute WHERE ts >= ?1 - ?1 % 60000 AND ts < ?2"

func (s *Store) freeze(st *stmts, g, f int64) error {
	var keys []minuteKey
	err := st.query(selWindowMinutes, func(q *sq.Stmt) error {
		keys = append(keys, minuteKey{q.ColumnInt64(0), q.ColumnInt64(1)})
		return nil
	}, g, f)
	if err != nil {
		return err
	}
	s.roll.mu.Lock()
	defer s.roll.mu.Unlock()
	for _, k := range keys {
		if _, d := s.roll.dirty[k]; d && k.ts >= s.roll.floor {
			s.roll.mu.Unlock()
			err := rollOne(st, k)
			s.roll.mu.Lock()
			if err != nil {
				return err
			}
			delete(s.roll.dirty, k)
		}
		s.roll.frozen[k] = struct{}{}
	}
	s.roll.windows = append(s.roll.windows, [2]int64{g, f})
	return nil
}

// loadRollup rebuilds the floor, the dirty set and the frozen windows at open (brief 2.5).
func (s *Store) loadRollup(ctx context.Context, now time.Time) error {
	return s.mwrite(ctx, 1, func(w *wtx) error {
		if err := s.loadFloor(w.s); err != nil {
			return err
		}
		if err := s.loadSteps(w.s, now); err != nil {
			return err
		}
		return s.loadDirty(w.s)
	})
}

// loadFloor reads rollup_floor from the newest schema_history row that names one (the
// migration of C-02c writes it).
func (s *Store) loadFloor(st *stmts) error {
	var detail string
	found, err := st.one("SELECT detail FROM schema_history WHERE detail LIKE '%\"rollup_floor\"%' ORDER BY id DESC LIMIT 1",
		func(q *sq.Stmt) error { detail = q.ColumnText(0); return nil })
	if err != nil || !found {
		return err
	}
	var d struct {
		Floor *int64 `json:"rollup_floor"`
	}
	if json.Unmarshal([]byte(detail), &d) == nil && d.Floor != nil {
		s.roll.raiseFloor(*d.Floor)
	}
	return nil
}

func (s *Store) loadSteps(st *stmts, now time.Time) error {
	type step struct{ g, f int64 }
	var steps []step
	err := st.query("SELECT ts, params FROM event WHERE kind = 'clock_step' AND ts >= ?", func(q *sq.Stmt) error {
		var p struct {
			Offset *int64 `json:"offset_ms"`
		}
		if json.Unmarshal(rawBytes(q, 1), &p) == nil && p.Offset != nil && *p.Offset < 0 {
			steps = append(steps, step{q.ColumnInt64(0), q.ColumnInt64(0) - *p.Offset})
		}
		return nil
	}, store.MS(now.Add(-RawKeep)))
	if err != nil {
		return err
	}
	for _, x := range steps {
		if err := s.freezeRows(st, x.g, x.f); err != nil {
			return err
		}
	}
	return nil
}

// freezeRows freezes the minutes of a window that have a row (at open the samples stored
// before the step cannot be told apart, so only computed minutes are kept).
func (s *Store) freezeRows(st *stmts, g, f int64) error {
	var keys []minuteKey
	err := st.query("SELECT target_id, ts FROM ping_minute WHERE ts >= ? AND ts < ?", func(q *sq.Stmt) error {
		keys = append(keys, minuteKey{q.ColumnInt64(0), q.ColumnInt64(1)})
		return nil
	}, g-g%minuteMS, f)
	s.roll.mu.Lock()
	for _, k := range keys {
		s.roll.frozen[k] = struct{}{}
	}
	s.roll.windows = append(s.roll.windows, [2]int64{g, f})
	s.roll.mu.Unlock()
	return err
}

const selOpenDirty = "SELECT DISTINCT s.target_id, s.ts - s.ts % 60000 AS m FROM ping_sample s WHERE s.ts >= ?1 AND " +
	"(NOT EXISTS (SELECT 1 FROM ping_minute p WHERE p.target_id = s.target_id AND p.ts = s.ts - s.ts % 60000) " +
	"OR s.ts - s.ts % 60000 >= (SELECT coalesce(max(ts), 0) FROM ping_minute) - ?2)"

func (s *Store) loadDirty(st *stmts) error {
	s.roll.mu.Lock()
	floor := s.roll.floor
	s.roll.mu.Unlock()
	var keys []minuteKey
	err := st.query(selOpenDirty, func(q *sq.Stmt) error {
		keys = append(keys, minuteKey{q.ColumnInt64(0), q.ColumnInt64(1)})
		return nil
	}, floor, RollupReopenWin.Milliseconds())
	s.roll.mu.Lock()
	for _, k := range keys {
		if !s.roll.isFrozen(k) {
			s.roll.dirty[k] = struct{}{}
		}
	}
	s.roll.mu.Unlock()
	return err
}
