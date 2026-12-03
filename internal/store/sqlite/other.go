package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const (
	insPort  = "INSERT INTO port_check(id, ts, proto, port, endpoint, bps, baseline_bps, ratio, verdict) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)"
	selPort  = "SELECT id, ts, proto, port, endpoint, bps, baseline_bps, verdict FROM port_check WHERE ts >= ?1 AND ts < ?2 AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND id > ?5)) ORDER BY ts, id LIMIT ?6"
	insIface = "INSERT INTO iface_stat(ts, iface, rx_bps, tx_bps) VALUES(?, ?, ?, ?) ON CONFLICT(iface, ts) DO NOTHING"
	selIface = "SELECT ts, iface, rx_bps, tx_bps FROM iface_stat WHERE ts >= ?1 AND ts < ?2 AND (?6 IS NULL OR iface = ?6) " +
		"AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND iface > ?7)) ORDER BY ts, iface LIMIT ?5"
	insAlert = "INSERT INTO alert(id, ts, rule, state, message) VALUES(?, ?, ?, ?, ?)"
	selAlert = "SELECT id, ts, rule, state, message FROM alert WHERE ts >= ?1 AND ts < ?2 AND (?6 IS NULL OR rule = ?6) " +
		"AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND id > ?5)) ORDER BY ts, id LIMIT ?7"
)

// AddPortCheck stores a port check; ratio is bps/baseline, NULL when either is unknown.
func (s *Store) AddPortCheck(ctx context.Context, p store.PortCheck) (int64, error) {
	p, err := store.NormalizePortCheck(p)
	if err != nil {
		return 0, err
	}
	var ratio any
	if b, ok := p.Bps.Get(); ok {
		if base, ok := p.BaselineBps.Get(); ok && base > 0 {
			ratio = float64(b) / float64(base)
		}
	}
	var id int64
	err = s.write(ctx, 1, func(w *wtx) error {
		if id, err = w.nextID("port_check"); err != nil {
			return err
		}
		_, err := w.s.exec(insPort, id, store.MS(p.TS), p.Proto, p.Port, p.Endpoint, p.Bps.Arg(), p.BaselineBps.Arg(), ratio, p.Verdict)
		return err
	})
	return id, err
}

// PortChecks reads port checks of [from, to) as keyset pages.
func (s *Store) PortChecks(ctx context.Context, from, to time.Time, after store.Cursor, limit int) (store.Page[store.PortCheck], error) {
	var page store.Page[store.PortCheck]
	cur, more, err := pageArgs(after, limit)
	if err != nil {
		return page, err
	}
	var rows []store.PortCheck
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selPort, func(st *sq.Stmt) error {
			rows = append(rows, store.PortCheck{ID: st.ColumnInt64(0), TS: store.FromMS(st.ColumnInt64(1)), Proto: st.ColumnText(2),
				Port: st.ColumnInt64(3), Endpoint: st.ColumnText(4), Bps: optInt(st, 5), BaselineBps: optInt(st, 6), Verdict: st.ColumnText(7)})
			return nil
		}, store.MS(from), store.MS(to), more, cur[0], cur[1], int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.PortCheck) store.Cursor { return encodeCursor(store.MS(x.TS), x.ID) }), err
}

func pageArgs(after store.Cursor, limit int) ([]int64, bool, error) {
	if err := checkLimit(limit); err != nil {
		return nil, false, err
	}
	return decodeCursor(after, 2)
}

// AddIfaceStats stores interface readings in one transaction; a reading already stored for the
// same interface and time is kept (no row is ever overwritten).
func (s *Store) AddIfaceStats(ctx context.Context, rows []store.IfaceStat) error {
	for _, x := range rows {
		if err := store.CheckIfaceStat(x); err != nil {
			return err
		}
	}
	return s.write(ctx, len(rows), func(w *wtx) error {
		for _, x := range rows {
			if _, err := w.s.exec(insIface, store.MS(x.TS), x.Iface, x.RxBps, x.TxBps); err != nil {
				return err
			}
		}
		return nil
	})
}

// IfaceStats reads readings of [from, to), optionally of one interface. The cursor holds the
// time; the interface name of the last row is carried as a second key in the cursor's text.
func (s *Store) IfaceStats(ctx context.Context, from, to time.Time, iface store.Opt[string], after store.Cursor, limit int) (store.Page[store.IfaceStat], error) {
	var page store.Page[store.IfaceStat]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	ts, name, more, err := decodeIfaceCursor(after)
	if err != nil {
		return page, err
	}
	var rows []store.IfaceStat
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selIface, func(st *sq.Stmt) error {
			rows = append(rows, store.IfaceStat{TS: store.FromMS(st.ColumnInt64(0)), Iface: st.ColumnText(1), RxBps: st.ColumnInt64(2), TxBps: st.ColumnInt64(3)})
			return nil
		}, store.MS(from), store.MS(to), more, ts, int64(limit+1), iface.Arg(), name)
	})
	return pageOf(rows, limit, func(x store.IfaceStat) store.Cursor {
		return store.Cursor(string(encodeCursor(store.MS(x.TS))) + ":" + x.Iface)
	}), err
}

// AddAlert stores an alert transition.
func (s *Store) AddAlert(ctx context.Context, a store.Alert) (int64, error) {
	a, err := store.NormalizeAlert(a)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.write(ctx, 1, func(w *wtx) error {
		if id, err = w.nextID("alert"); err != nil {
			return err
		}
		_, err := w.s.exec(insAlert, id, store.MS(a.TS), a.Rule, a.State, a.Message.Arg())
		return err
	})
	return id, err
}

// Alerts reads alerts of [from, to), optionally of one rule, as keyset pages.
func (s *Store) Alerts(ctx context.Context, from, to time.Time, rule store.Opt[string], after store.Cursor, limit int) (store.Page[store.Alert], error) {
	var page store.Page[store.Alert]
	cur, more, err := pageArgs(after, limit)
	if err != nil {
		return page, err
	}
	var rows []store.Alert
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selAlert, func(st *sq.Stmt) error {
			rows = append(rows, store.Alert{ID: st.ColumnInt64(0), TS: store.FromMS(st.ColumnInt64(1)), Rule: st.ColumnText(2),
				State: st.ColumnText(3), Message: optText(st, 4)})
			return nil
		}, store.MS(from), store.MS(to), more, cur[0], cur[1], rule.Arg(), int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Alert) store.Cursor { return encodeCursor(store.MS(x.TS), x.ID) }), err
}
