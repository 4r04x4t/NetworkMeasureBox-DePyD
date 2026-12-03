package sqlite

import (
	"context"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const (
	selTgtAddr = "SELECT id, role, retired_ts FROM target WHERE addr = ?"
	selTgtUsed = "SELECT EXISTS(SELECT 1 FROM ping_sample WHERE target_id = ?1) OR EXISTS(SELECT 1 FROM ping_minute WHERE target_id = ?1)"
	insTgt     = "INSERT INTO target(id, addr, label, enabled, role, created_ts, retired_ts) " +
		"VALUES((SELECT coalesce(max(id), 0) + 1 FROM target), ?, ?, 1, ?, ?, NULL)"
	updTgtBack = "UPDATE target SET retired_ts = NULL, enabled = 1 WHERE id = ?"
	updTgtRole = "UPDATE target SET role = ?, label = ? WHERE id = ?"
	updTgtOn   = "UPDATE target SET enabled = ? WHERE id = ?"
	updTgtRet  = "UPDATE target SET retired_ts = ?, enabled = 0 WHERE id = ? AND retired_ts IS NULL"
	selTgts    = "SELECT id, addr, label, enabled, role, created_ts, retired_ts FROM target " +
		"WHERE id > ?1 AND (?2 = 0 OR (enabled = 1 AND retired_ts IS NULL)) ORDER BY id LIMIT ?3"
)

// EnsureTarget gives the row of addr (brief 2.3; O-F04-216). The address is the row's identity
// and never changes (KF-0359): a new address gets a new row; a retired row of the same address
// is used again; a row referenced by a sample or minute keeps its role and label (RoleKept).
func (s *Store) EnsureTarget(ctx context.Context, addr, label, role string) (store.EnsureResult, error) {
	var res store.EnsureResult
	if err := store.CanonicalAddr(addr); err != nil {
		return res, err
	}
	if err := store.CheckTargetLabel(label); err != nil {
		return res, err
	}
	if err := store.TargetRole.Check(role); err != nil {
		return res, err
	}
	err := s.write(ctx, 1, func(w *wtx) error {
		res = store.EnsureResult{}
		return w.ensureTarget(addr, label, role, &res)
	})
	return res, err
}

func (w *wtx) ensureTarget(addr, label, role string, res *store.EnsureResult) error {
	var stored string
	var retired bool
	found, err := w.s.one(selTgtAddr, func(st *sq.Stmt) error {
		res.ID, stored, retired = st.ColumnInt64(0), st.ColumnText(1), !null(st, 2)
		return nil
	}, addr)
	if err != nil {
		return err
	}
	if !found {
		if _, err := w.s.exec(insTgt, addr, label, role, w.ms()); err != nil {
			return err
		}
		res.ID, res.Created, res.Role = w.s.c.LastInsertRowID(), true, role
		return nil
	}
	if retired {
		if _, err := w.s.exec(updTgtBack, res.ID); err != nil {
			return err
		}
	}
	res.Role = stored
	if stored == role {
		return nil
	}
	used := false
	if _, err := w.s.one(selTgtUsed, func(st *sq.Stmt) error { used = st.ColumnInt64(0) != 0; return nil }, res.ID); err != nil {
		return err
	}
	if used {
		res.RoleKept = true
		return nil
	}
	_, err = w.s.exec(updTgtRole, role, label, res.ID)
	res.Role = role
	return err
}

// SetTargetEnabled switches pinging of a target on or off.
func (s *Store) SetTargetEnabled(ctx context.Context, id int64, on bool) error {
	return s.write(ctx, 1, func(w *wtx) error {
		n, err := w.s.exec(updTgtOn, on, id)
		if err == nil && n != 1 {
			return store.Invalid("id")
		}
		return err
	})
}

// RetireTarget marks a target as no longer pinged; the row and its history stay (F-04b 3.5.2).
func (s *Store) RetireTarget(ctx context.Context, id int64) error {
	return s.write(ctx, 1, func(w *wtx) error {
		found, err := w.s.one("SELECT 1 FROM target WHERE id = ?", func(*sq.Stmt) error { return nil }, id)
		if err != nil {
			return err
		}
		if !found {
			return store.Invalid("id")
		}
		_, err = w.s.exec(updTgtRet, w.ms(), id)
		return err
	})
}

// Targets reads the targets in id order; enabledOnly leaves out disabled and retired ones.
func (s *Store) Targets(ctx context.Context, enabledOnly bool, after store.Cursor, limit int) (store.Page[store.Target], error) {
	var page store.Page[store.Target]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, _, err := decodeCursor(after, 1)
	if err != nil {
		return page, err
	}
	var rows []store.Target
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selTgts, func(st *sq.Stmt) error {
			rows = append(rows, store.Target{ID: st.ColumnInt64(0), Addr: st.ColumnText(1), Label: st.ColumnText(2),
				Enabled: st.ColumnInt64(3) != 0, Role: st.ColumnText(4), Created: optTime(st, 5), Retired: optTime(st, 6)})
			return nil
		}, cur[0], enabledOnly, int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Target) store.Cursor { return encodeCursor(x.ID) }), err
}
