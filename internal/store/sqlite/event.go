package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const (
	insEvent   = "INSERT INTO event(id, ts, severity, source, kind, detail, params) VALUES(?, ?, ?, ?, ?, ?, ?)"
	selEventQ  = "SELECT id, ts, severity, source, kind, detail, params FROM event "
	selEvRange = selEventQ + "WHERE ts >= ?1 AND ts < ?2 AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND id > ?5)) ORDER BY ts, id LIMIT ?6"
	selEvSince = selEventQ + "WHERE id > ? ORDER BY id LIMIT ?"
)

// AddEvent stores one event of the events part (F-04b 3.5.8) and returns its id. A severity
// outside the list is ErrInvalid, so no event is lost to the CHECK (KF-0123).
func (s *Store) AddEvent(ctx context.Context, e store.Event) (int64, error) {
	e, err := store.NormalizeEvent(e)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.write(ctx, 1, func(w *wtx) error {
		if id, err = w.nextID("event"); err != nil {
			return err
		}
		_, err := w.s.exec(insEvent, id, store.MS(e.TS), e.Severity, e.Source, e.Kind, e.Detail.Arg(), e.Params)
		return err
	})
	return id, err
}

func scanEvent(st *sq.Stmt) store.Event {
	return store.Event{ID: st.ColumnInt64(0), TS: store.FromMS(st.ColumnInt64(1)), Severity: st.ColumnText(2),
		Source: st.ColumnText(3), Kind: st.ColumnText(4), Detail: optText(st, 5), Params: rawBytes(st, 6)}
}

// Events reads the events of [from, to) as keyset pages.
func (s *Store) Events(ctx context.Context, from, to time.Time, after store.Cursor, limit int) (store.Page[store.Event], error) {
	var page store.Page[store.Event]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.Event
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selEvRange, func(st *sq.Stmt) error { rows = append(rows, scanEvent(st)); return nil },
			store.MS(from), store.MS(to), more, cur[0], cur[1], int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Event) store.Cursor { return encodeCursor(store.MS(x.TS), x.ID) }), err
}

// EventsSince reads events with an id above id (the collector's cursor).
func (s *Store) EventsSince(ctx context.Context, id int64, limit int) ([]store.Event, error) {
	if err := checkLimit(limit); err != nil {
		return nil, err
	}
	var rows []store.Event
	err := s.read(ctx, func(r *stmts) error {
		return r.query(selEvSince, func(st *sq.Stmt) error { rows = append(rows, scanEvent(st)); return nil }, id, int64(limit))
	})
	return rows, err
}
