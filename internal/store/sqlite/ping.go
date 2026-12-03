package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// MaxSampleRange is the widest Samples read (brief 2.4: raw retention, 3 days).
const MaxSampleRange = 72 * time.Hour

const insSample = "INSERT INTO ping_sample(ts, target_id, rtt_us) VALUES(?, ?, ?) ON CONFLICT(target_id, ts) DO NOTHING"

// AddSamples stores one probe batch in one transaction (REQ-AR-0024). A key that is already
// stored skips that row only: the stored sample stays, the row is counted as a duplicate and
// the batch is not failed (F-04b 3.5.3; brief 2.3).
func (s *Store) AddSamples(ctx context.Context, batch []store.Sample) (added, duplicates int, err error) {
	for _, x := range batch {
		if x.TargetID < 1 {
			return 0, 0, store.Invalid("target_id")
		}
		if v, ok := x.RTTus.Get(); ok && v < 1 {
			return 0, 0, store.Invalid("rtt_us")
		}
	}
	err = s.write(ctx, len(batch), func(w *wtx) error {
		added, duplicates = 0, 0
		for _, x := range batch {
			n, err := w.s.exec(insSample, store.MS(x.TS), x.TargetID, x.RTTus.Arg())
			if err != nil {
				return foreignKey(err, "target_id")
			}
			if n == 0 {
				duplicates++
			} else {
				added++
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	s.health.duplicates.Add(int64(duplicates))
	if added > 0 {
		s.roll.mark(batch)
	}
	return added, duplicates, nil
}

// foreignKey turns a constraint failure into ErrInvalid for the field that refers.
func foreignKey(err error, field string) error {
	if sqErr, ok := err.(*sq.Error); ok && sqErr.ExtendedCode() == sq.CONSTRAINT_FOREIGNKEY {
		return store.Invalid(field)
	}
	return err
}

const selSamples = "SELECT ts, target_id, rtt_us FROM ping_sample WHERE ts >= ?1 AND ts < ?2 " +
	"AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND target_id > ?5)) AND (?6 IS NULL OR target_id = ?6) " +
	"ORDER BY ts, target_id LIMIT ?7"

// Samples reads raw samples of [from, to), at most 3 days apart (brief 2.4).
func (s *Store) Samples(ctx context.Context, target store.Opt[int64], from, to time.Time, after store.Cursor, limit int) (store.Page[store.Sample], error) {
	var page store.Page[store.Sample]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	if to.Before(from) || to.Sub(from) > MaxSampleRange {
		return page, store.Invalid("range")
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.Sample
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selSamples, func(st *sq.Stmt) error {
			rows = append(rows, store.Sample{TS: store.FromMS(st.ColumnInt64(0)), TargetID: st.ColumnInt64(1), RTTus: optInt(st, 2)})
			return nil
		}, store.MS(from), store.MS(to), more, cur[0], cur[1], target.Arg(), int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Sample) store.Cursor { return encodeCursor(store.MS(x.TS), x.TargetID) }), err
}

const selMinutes = "SELECT ts, target_id, sent, lost, rtt_min, rtt_avg, rtt_max, rtt_p95, jitter_us FROM ping_minute " +
	"WHERE ts >= ?1 AND ts < ?2 AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND target_id > ?5)) " +
	"AND (?6 IS NULL OR target_id = ?6) ORDER BY ts, target_id LIMIT ?7"

// Minutes reads minute summaries of [from, to) as keyset pages (F-04b 3.14; brief 2.4).
func (s *Store) Minutes(ctx context.Context, from, to time.Time, target store.Opt[int64], after store.Cursor, limit int) (store.Page[store.Minute], error) {
	var page store.Page[store.Minute]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.Minute
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selMinutes, func(st *sq.Stmt) error {
			rows = append(rows, store.Minute{
				TS: store.FromMS(st.ColumnInt64(0)), TargetID: st.ColumnInt64(1),
				Sent: st.ColumnInt64(2), Lost: st.ColumnInt64(3),
				RTTMin: optInt(st, 4), RTTAvg: optInt(st, 5), RTTMax: optInt(st, 6), RTTP95: optInt(st, 7),
				JitterUs: optInt(st, 8),
			})
			return nil
		}, store.MS(from), store.MS(to), more, cur[0], cur[1], target.Arg(), int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Minute) store.Cursor { return encodeCursor(store.MS(x.TS), x.TargetID) }), err
}
