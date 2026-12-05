//go:build !router

package store

import (
	"errors"
	"strconv"
	"strings"
)

// Rows that conflict with stored ones (brief S-13 5.3, revision 2; KF-0360): a speed row or
// event under a stored (box_uid, id) with other content, and the earlier version of a ping hour
// an upload replaces with other values, go into row_conflict, never dropped and never over the
// stored row. upload-remove moves a waiting conflict into place when the row that blocked it is
// gone; row-swap exchanges a stored row with its conflict.

// MaxConflictsPerBox is the side table's cap per box (brief 5.3 †): a body that would pass it
// is refused with 507 conflict_limit_box.
const MaxConflictsPerBox = 5000

// ErrNoConflict means the box holds no conflict of that kind and id (row-swap).
var ErrNoConflict = errors.New("store: no conflicting row of that kind and id")

// The conflict kinds (row_conflict.kind; data, never text for a person).
const (
	KindSpeedtest = "speedtest"
	KindEvent     = "event"
	KindPingHour  = "ping_hour"
)

// conflictTable is one table's columns: the key columns first (src_id, or hour and target).
type conflictTable struct {
	name string
	cols []string
	keys int
}

// tableOf gives the fixed column list of a kind; the names come from here only.
func tableOf(kind string) (conflictTable, bool) {
	switch kind {
	case KindSpeedtest:
		return conflictTable{KindSpeedtest, strings.Split(speedColumns, ", "), 1}, true
	case KindEvent:
		return conflictTable{KindEvent, []string{"src_id", "ts", "severity", "source", "kind", "detail"}, 1}, true
	case KindPingHour:
		return conflictTable{KindPingHour, []string{"hour", "target", "label", "sent", "lost", "rtt_min_us", "rtt_avg_us",
			"rtt_max_us", "jitter_us"}, 2}, true
	}
	return conflictTable{}, false
}

// where is "box_uid = ? AND <key> = ?..." of the table's key.
func (t conflictTable) where() string {
	w := "box_uid = ?"
	for _, c := range t.cols[:t.keys] {
		w += " AND " + c + " = ?"
	}
	return w
}

// same is the test that the stored row of the key equals the values member by member.
func (t conflictTable) same() string {
	parts := make([]string, 0, len(t.cols))
	for _, c := range t.cols[t.keys:] {
		parts = append(parts, c+" IS ?")
	}
	return "(" + strings.Join(parts, " AND ") + ")"
}

func (t conflictTable) target() string {
	if t.keys == 2 {
		return "target"
	}
	return "NULL"
}

// sqlSame: 1 when the stored row equals the values.
func (t conflictTable) sqlSame() string {
	return "SELECT 1 FROM " + t.name + " WHERE " + t.where() + " AND " + t.same()
}

// sqlKeepIncoming stores a row as it came: box, key, received, upload, the values.
func (t conflictTable) sqlKeepIncoming() string {
	return "INSERT INTO row_conflict (box_uid, kind, src_id, target, received, upload_id, row) VALUES (?, '" + t.name +
		"', ?, ?, ?, ?, json_array(" + strings.TrimSuffix(strings.Repeat("?, ", len(t.cols)), ", ") + "))"
}

// sqlKeepStored copies the stored row of the key into row_conflict when it differs from the
// values (a ping hour about to be replaced).
func (t conflictTable) sqlKeepStored() string {
	return "INSERT INTO row_conflict (box_uid, kind, src_id, target, received, upload_id, row) SELECT box_uid, '" + t.name +
		"', " + t.cols[0] + ", " + t.target() + ", received, upload_id, json_array(" + strings.Join(t.cols, ", ") + ") FROM " +
		t.name + " WHERE " + t.where() + " AND NOT " + t.same()
}

// sqlRestore puts one conflict into the main table.
func (t conflictTable) sqlRestore() string {
	sel := make([]string, len(t.cols))
	for i := range t.cols {
		sel[i] = "json_extract(row, '$[" + strconv.Itoa(i) + "]')"
	}
	return "INSERT INTO " + t.name + " (box_uid, " + strings.Join(t.cols, ", ") + ", received, upload_id) SELECT box_uid, " +
		strings.Join(sel, ", ") + ", received, upload_id FROM row_conflict WHERE id = ?"
}

// sqlFree are the conflicts of a box and kind whose key no stored row holds: the oldest of each
// key (a speed row, an event), or the newest (a ping hour's version before the removed one).
func (t conflictTable) sqlFree() string {
	pick := "min"
	if t.name == KindPingHour {
		pick = "max"
	}
	tgt := "c.target IS NULL"
	if t.keys == 2 {
		tgt = "m.target = c.target"
	}
	return "SELECT id FROM row_conflict c WHERE box_uid = ? AND kind = '" + t.name + "' AND id = (SELECT " + pick +
		"(id) FROM row_conflict d WHERE d.box_uid = c.box_uid AND d.kind = c.kind AND d.src_id = c.src_id AND " +
		"d.target IS c.target) AND NOT EXISTS (SELECT 1 FROM " + t.name + " m WHERE m.box_uid = c.box_uid AND m." +
		t.cols[0] + " = c.src_id AND " + tgt + ") ORDER BY id LIMIT " + strconv.Itoa(MaxConflictsPerBox)
}

const (
	sqlConflictCount = "SELECT count(*) FROM row_conflict WHERE box_uid = ?"
	sqlConflictDrop  = "DELETE FROM row_conflict WHERE id = ?"
	sqlConflictOfUp  = "DELETE FROM row_conflict WHERE box_uid = ? AND upload_id IN (SELECT value FROM json_each(?))"
	sqlConflictFirst = "SELECT min(id) FROM row_conflict WHERE box_uid = ? AND kind = ? AND src_id = ? AND target IS NULL"
)

// keepIfConflict stores vals (the row as it came, key first) in row_conflict when the stored
// row of its key differs; an equal row is a repeat. It reports whether it kept one.
func (s *Store) keepIfConflict(t conflictTable, uid string, vals []any, now, upload int64) (bool, error) {
	_, same, err := s.one(t.sqlSame(), append(append([]any{uid}, vals[:t.keys]...), vals[t.keys:]...)...)
	if err != nil || same {
		return false, err
	}
	args := append([]any{uid, vals[0], nil, now, upload}, vals...)
	_, err = s.exec(t.sqlKeepIncoming(), args...)
	return err == nil, err
}

// keepPingVersion copies the stored ping hour of the key into row_conflict when vals differ
// from it; true when the hour is replaced with other values.
func (s *Store) keepPingVersion(uid string, vals []any) (bool, error) {
	t, _ := tableOf(KindPingHour)
	n, err := s.exec(t.sqlKeepStored(), append(append([]any{uid}, vals[:t.keys]...), vals[t.keys:]...)...)
	return n > 0, err
}

// restoreFree moves into the main tables every waiting conflict whose key no stored row holds
// any more. The caller holds the write transaction.
func (s *Store) restoreFree(uid string) (int64, error) {
	var n int64
	for _, kind := range []string{KindSpeedtest, KindEvent, KindPingHour} {
		t, _ := tableOf(kind)
		ids, err := s.ints(t.sqlFree(), uid)
		if err != nil {
			return n, err
		}
		for _, id := range ids {
			if err := s.moveIn(t, id); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

func (s *Store) moveIn(t conflictTable, id int64) error {
	if _, err := s.exec(t.sqlRestore(), id); err != nil {
		return err
	}
	_, err := s.exec(sqlConflictDrop, id)
	return err
}

// SwapRow exchanges the stored speed row or event id of a box with its oldest conflict: the
// stored row becomes the conflict (with its time of receipt and upload), the conflict the row.
func (s *Store) SwapRow(uid, kind string, id int64) error {
	t, ok := tableOf(kind)
	if !ok || t.keys != 1 {
		return ErrNoConflict
	}
	return s.write(func() error {
		c, found, err := s.one(sqlConflictFirst, uid, kind, id)
		if err != nil {
			return err
		}
		if !found {
			return ErrNoConflict
		}
		if _, err := s.exec(t.sqlKeepStoredAll(), uid, id); err != nil {
			return err
		}
		if _, err := s.exec("DELETE FROM "+t.name+" WHERE "+t.where(), uid, id); err != nil {
			return err
		}
		return s.moveIn(t, c)
	})
}

// sqlKeepStoredAll copies the stored row of the key into row_conflict as it is.
func (t conflictTable) sqlKeepStoredAll() string {
	return "INSERT INTO row_conflict (box_uid, kind, src_id, target, received, upload_id, row) SELECT box_uid, '" + t.name +
		"', " + t.cols[0] + ", " + t.target() + ", received, upload_id, json_array(" + strings.Join(t.cols, ", ") + ") FROM " +
		t.name + " WHERE " + t.where()
}

// Conflicts is the number of rows a box has waiting in row_conflict (the box page's mark).
func (s *Store) Conflicts(uid string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, _, err := s.one(sqlConflictCount, uid)
	return n, err
}
