package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const (
	insOwn   = "INSERT INTO own_action(id, start_ts, end_ts, kind, source, detail, end_reason) VALUES(?, ?, NULL, ?, ?, ?, NULL)"
	updOwn   = "UPDATE own_action SET end_ts = ?, end_reason = ? WHERE id = ? AND source = ? AND start_ts = ? AND end_ts IS NULL"
	updStale = "UPDATE own_action SET end_ts = ?, end_reason = 'stale_restart' WHERE source = ? AND end_ts IS NULL AND start_ts <= ?"
	selOwn   = "SELECT id, start_ts, end_ts, kind, source, detail, end_reason FROM own_action " +
		"WHERE start_ts >= ?1 AND start_ts < ?2 AND (?3 = 0 OR start_ts > ?4 OR (start_ts = ?4 AND id > ?5)) ORDER BY start_ts, id LIMIT ?6"
)

// BeginOwnAction opens a window of the box's own disruption and returns its id (F-04b 3.14).
func (s *Store) BeginOwnAction(ctx context.Context, start time.Time, kind, source string, detail store.Opt[string]) (int64, error) {
	a, err := store.NormalizeOwnAction(store.OwnAction{Kind: kind, Source: source, Detail: detail})
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.write(ctx, 1, func(w *wtx) error {
		var err error
		if id, err = w.nextID("own_action"); err != nil {
			return err
		}
		_, err = w.s.exec(insOwn, id, store.MS(start), a.Kind, a.Source, a.Detail.Arg())
		return err
	})
	return id, err
}

// EndOwnAction closes an open window; the ownership values travel with the call (O-F04-021).
func (s *Store) EndOwnAction(ctx context.Context, id int64, source string, start, end time.Time, reason string) error {
	if err := store.EndReason.Check(reason); err != nil {
		return err
	}
	return s.write(ctx, 1, func(w *wtx) error {
		n, err := w.s.exec(updOwn, store.MS(end), reason, id, source, store.MS(start))
		if err == nil && n != 1 {
			return store.Refused("not_open", nil)
		}
		return err
	})
}

// CloseStaleOwnActions ends every window of source that is still open from before now with
// end_reason stale_restart (F-04c 3.5.3: a restart of the source left it open). The per-kind
// limit of the contract (max_open) is not in this part.
func (s *Store) CloseStaleOwnActions(ctx context.Context, source string, now time.Time) (int64, error) {
	if store.Token(source, 32) != nil {
		return 0, store.Invalid("source")
	}
	var n int64
	err := s.write(ctx, 1, func(w *wtx) error {
		var err error
		n, err = w.s.exec(updStale, store.MS(now), source, store.MS(now))
		return err
	})
	return n, err
}

// OwnActions reads the windows that started in [from, to) as keyset pages.
func (s *Store) OwnActions(ctx context.Context, from, to time.Time, after store.Cursor, limit int) (store.Page[store.OwnAction], error) {
	var page store.Page[store.OwnAction]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.OwnAction
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selOwn, func(st *sq.Stmt) error {
			rows = append(rows, store.OwnAction{ID: st.ColumnInt64(0), Start: store.FromMS(st.ColumnInt64(1)), End: optTime(st, 2),
				Kind: st.ColumnText(3), Source: st.ColumnText(4), Detail: optText(st, 5), EndReason: optText(st, 6)})
			return nil
		}, store.MS(from), store.MS(to), more, cur[0], cur[1], int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.OwnAction) store.Cursor { return encodeCursor(store.MS(x.Start), x.ID) }), err
}
