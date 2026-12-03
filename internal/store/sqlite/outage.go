package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const (
	insOutage = "INSERT INTO outage(id, start_ts, end_ts, cause, box_mode, uplink_kind, isp_path, setup_source, cause_code) " +
		"VALUES(?, ?, NULL, ?, ?, ?, ?, ?, ?)"
	updOutage = "UPDATE outage SET end_ts = ?, duration_ms = ?, duration_source = ? " +
		"WHERE id = ? AND start_ts = ? AND end_ts IS NULL AND cause_code IS ?"
	selOutageQ = "SELECT id, start_ts, end_ts, cause, cause_code, box_mode, uplink_kind, isp_path, setup_source, " +
		"duration_ms, duration_source FROM outage "
	selOutRange = selOutageQ + "WHERE start_ts >= ?1 AND start_ts < ?2 AND (?3 = 0 OR start_ts > ?4 OR (start_ts = ?4 AND id > ?5)) " +
		"ORDER BY start_ts, id LIMIT ?6"
	selOutOpen = selOutageQ + "WHERE end_ts IS NULL AND id > ? ORDER BY id LIMIT ?"
)

// OpenOutage stores the start of an outage with its code; the Python column cause gets the
// code's Python text (F-04b 3.14, 3.4 outage_cause).
func (s *Store) OpenOutage(ctx context.Context, start time.Time, causeCode string, setup store.Setup) (int64, error) {
	if err := store.OutageCause.Check(causeCode); err != nil {
		return 0, err
	}
	if err := store.CheckSetup(setup); err != nil {
		return 0, err
	}
	var id int64
	err := s.write(ctx, 1, func(w *wtx) error {
		var err error
		if id, err = w.nextID("outage"); err != nil {
			return err
		}
		_, err = w.s.exec(insOutage, id, store.MS(start), store.OutageCauseText[causeCode], setup.BoxMode.Arg(),
			setup.UplinkKind.Arg(), setup.ISPPath.Arg(), setup.SetupSource.Arg(), causeCode)
		return err
	})
	return id, err
}

// CloseOutage ends an open outage. The ownership values (id, start, code) travel with the call
// (O-F04-021); a row that is not open with these values is ErrRefused (not_open). The duration
// is measured by the caller (F-04b 3.3 point 1) with its source.
func (s *Store) CloseOutage(ctx context.Context, id int64, start time.Time, causeCode store.Opt[string], end time.Time, durationMS int64, source string) error {
	if err := store.DurationSource.Check(source); err != nil {
		return err
	}
	if durationMS < 0 || end.Before(start) {
		return store.Invalid("duration")
	}
	return s.write(ctx, 1, func(w *wtx) error {
		n, err := w.s.exec(updOutage, store.MS(end), durationMS, source, id, store.MS(start), causeCode.Arg())
		if err == nil && n != 1 {
			return store.Refused("not_open", nil)
		}
		return err
	})
}

func scanOutage(st *sq.Stmt) store.Outage {
	return store.Outage{ID: st.ColumnInt64(0), Start: store.FromMS(st.ColumnInt64(1)), End: optTime(st, 2),
		Cause: optText(st, 3), CauseCode: optText(st, 4),
		Setup:      store.Setup{BoxMode: optText(st, 5), UplinkKind: optText(st, 6), ISPPath: optText(st, 7), SetupSource: optText(st, 8)},
		DurationMS: optInt(st, 9), DurationSource: optText(st, 10)}
}

// Outages reads outages that started in [from, to) as keyset pages.
func (s *Store) Outages(ctx context.Context, from, to time.Time, after store.Cursor, limit int) (store.Page[store.Outage], error) {
	var page store.Page[store.Outage]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.Outage
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selOutRange, func(st *sq.Stmt) error { rows = append(rows, scanOutage(st)); return nil },
			store.MS(from), store.MS(to), more, cur[0], cur[1], int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Outage) store.Cursor { return encodeCursor(store.MS(x.Start), x.ID) }), err
}

// OpenOutages reads the outages without an end, in id order (brief 2.4: paged).
func (s *Store) OpenOutages(ctx context.Context, after store.Cursor, limit int) (store.Page[store.Outage], error) {
	var page store.Page[store.Outage]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, _, err := decodeCursor(after, 1)
	if err != nil {
		return page, err
	}
	var rows []store.Outage
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selOutOpen, func(st *sq.Stmt) error { rows = append(rows, scanOutage(st)); return nil }, cur[0], int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Outage) store.Cursor { return encodeCursor(x.ID) }), err
}
