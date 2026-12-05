//go:build !router

package store

import sq "github.com/ncruces/go-sqlite3"

// The box page's list of waiting conflicts (brief S-13 5.3): each row in row_conflict beside
// the upload of the stored row that holds its key, so the owner can choose row-swap or
// upload-remove.

// MaxConflictShown is how many waiting rows the box page lists, oldest first.
const MaxConflictShown = 50

// ConflictRow is one waiting row and the stored row of its key.
type ConflictRow struct {
	Kind     string
	SrcID    int64
	Target   Cell // a ping hour's target; NULL for a speed row or event
	Received Cell
	Upload   Cell // the upload that brought the waiting row
	Stored   Cell // the upload of the stored row of the key; NULL when none holds it
}

const sqlConflictList = "SELECT kind, src_id, target, received, upload_id, CASE kind " +
	"WHEN 'speedtest' THEN (SELECT upload_id FROM speedtest m WHERE m.box_uid = c.box_uid AND m.src_id = c.src_id) " +
	"WHEN 'event' THEN (SELECT upload_id FROM event m WHERE m.box_uid = c.box_uid AND m.src_id = c.src_id) " +
	"ELSE (SELECT upload_id FROM ping_hour m WHERE m.box_uid = c.box_uid AND m.hour = c.src_id AND m.target = c.target) END " +
	"FROM row_conflict c WHERE box_uid = ? ORDER BY id LIMIT ?"

// ConflictRows are the box's waiting rows, at most MaxConflictShown.
func (s *Store) ConflictRows(uid string) ([]ConflictRow, error) {
	var out []ConflictRow
	err := s.query(sqlConflictList, []any{uid, int64(MaxConflictShown)}, func(st *sq.Stmt) {
		out = append(out, ConflictRow{Kind: st.ColumnText(0), SrcID: st.ColumnInt64(1), Target: cell(st, 2),
			Received: cell(st, 3), Upload: cell(st, 4), Stored: cell(st, 5)})
	})
	return out, err
}
