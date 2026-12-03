package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const (
	selNSNewest = "SELECT box_mode, iface, uplink_kind, isp_path FROM network_state ORDER BY ts DESC, id DESC LIMIT 1"
	insNS       = "INSERT INTO network_state(id, ts, box_mode, iface, uplink_kind, isp_path, source, detail) VALUES(?, ?, ?, ?, ?, ?, ?, ?)"
	selNSQ      = "SELECT id, ts, box_mode, iface, uplink_kind, isp_path, source, detail FROM network_state "
	selNSBefore = selNSQ + "WHERE ts < ? ORDER BY ts DESC, id DESC LIMIT 1"
	selNSRange  = selNSQ + "WHERE ts >= ?1 AND ts <= ?2 AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND id > ?5)) ORDER BY ts, id LIMIT ?6"
)

// RecordNetworkState writes a setup row only when its facts differ from the newest row (DB-10,
// REQ-AR-0002); written tells whether a row was added.
func (s *Store) RecordNetworkState(ctx context.Context, n store.NetworkState) (written bool, err error) {
	n, err = store.NormalizeNetworkState(n)
	if err != nil {
		return false, err
	}
	err = s.write(ctx, 1, func(w *wtx) error {
		var cur [4]store.Opt[string]
		found, err := w.s.one(selNSNewest, func(st *sq.Stmt) error {
			cur = [4]store.Opt[string]{optText(st, 0), optText(st, 1), optText(st, 2), optText(st, 3)}
			return nil
		})
		if err != nil {
			return err
		}
		if found && cur == [4]store.Opt[string]{n.BoxMode, n.Iface, n.UplinkKind, n.ISPPath} {
			written = false
			return nil
		}
		id, err := w.nextID("network_state")
		if err != nil {
			return err
		}
		_, err = w.s.exec(insNS, id, store.MS(n.TS), n.BoxMode.Arg(), n.Iface.Arg(), n.UplinkKind.Arg(), n.ISPPath.Arg(), n.Source, n.Detail.Arg())
		written = err == nil
		return err
	})
	return written, err
}

func scanNS(st *sq.Stmt) store.NetworkState {
	return store.NetworkState{ID: st.ColumnInt64(0), TS: store.FromMS(st.ColumnInt64(1)), BoxMode: optText(st, 2),
		Iface: optText(st, 3), UplinkKind: optText(st, 4), ISPPath: optText(st, 5), Source: st.ColumnText(6), Detail: optText(st, 7)}
}

// Timeline gives the setup rows of [from, to], the first page preceded by the newest row before
// from (the setup in force at from; brief 2.4, B13). An empty answer means unknown.
func (s *Store) Timeline(ctx context.Context, from, to time.Time, after store.Cursor, limit int) (store.Page[store.NetworkState], error) {
	var page store.Page[store.NetworkState]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.NetworkState
	err = s.read(ctx, func(r *stmts) error {
		if err := nsBefore(r, more, from, &rows); err != nil {
			return err
		}
		return r.query(selNSRange, func(st *sq.Stmt) error { rows = append(rows, scanNS(st)); return nil },
			store.MS(from), store.MS(to), more, cur[0], cur[1], int64(limit+1))
	})
	if len(rows) > 0 && !more && rows[0].TS.Before(from) {
		// the row before from does not count against the limit of the range rows
		head := rows[0]
		p := pageOf(rows[1:], limit, nsKey)
		p.Rows = append([]store.NetworkState{head}, p.Rows...)
		return p, err
	}
	return pageOf(rows, limit, nsKey), err
}

// nsBefore adds the newest row before from on the first page (the setup in force at from).
func nsBefore(r *stmts, more bool, from time.Time, rows *[]store.NetworkState) error {
	if more {
		return nil
	}
	_, err := r.one(selNSBefore, func(st *sq.Stmt) error { *rows = append(*rows, scanNS(st)); return nil }, store.MS(from))
	return err
}

func nsKey(x store.NetworkState) store.Cursor { return encodeCursor(store.MS(x.TS), x.ID) }

const (
	insZone = "INSERT INTO time_zone_history(id, ts, zone, source) VALUES(?, ?, ?, ?)"
	selZone = "SELECT zone FROM time_zone_history WHERE ts <= ? ORDER BY ts DESC, id DESC LIMIT 1"
)

// RecordTimeZone records the box's zone from this moment on (F-04b 3.5.14).
func (s *Store) RecordTimeZone(ctx context.Context, z store.Zone) error {
	if err := store.CheckZone(z); err != nil {
		return err
	}
	return s.write(ctx, 1, func(w *wtx) error {
		id, err := w.nextID("time_zone_history")
		if err != nil {
			return err
		}
		_, err = w.s.exec(insZone, id, store.MS(z.TS), z.Zone, z.Source)
		return err
	})
}

// ZoneAt gives the zone in force at t; ok is false before the first row (the surface then says
// UTC, F-04b 3.6).
func (s *Store) ZoneAt(ctx context.Context, t time.Time) (zone string, ok bool, err error) {
	err = s.read(ctx, func(r *stmts) error {
		ok, err = r.one(selZone, func(st *sq.Stmt) error { zone = st.ColumnText(0); return nil }, store.MS(t))
		return err
	})
	return zone, ok, err
}
