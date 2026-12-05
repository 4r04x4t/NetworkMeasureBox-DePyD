//go:build !router

package store

import (
	"errors"
	"strconv"
	"strings"

	sq "github.com/ncruces/go-sqlite3"
)

// Admin changes of the CLI (brief S-13 9.4). The CLI opens the database as a second connection
// while serve runs (WAL, a busy wait of 30 s).

const (
	sqlRebind = "UPDATE box SET token_name = ? WHERE box_uid = ?"

	sqlUploadsOf = "SELECT id FROM upload_log WHERE box_uid = ? AND id IN (SELECT value FROM json_each(?))"
	sqlUploadsBy = "SELECT id FROM upload_log WHERE box_uid = ? AND (? = '' OR source_ip = ?) AND received >= ? AND received < ? " +
		"AND (refusal IS NULL OR refusal != 'removed') ORDER BY id LIMIT 1001"
	sqlUploadMark = "UPDATE upload_log SET refusal = 'removed' WHERE box_uid = ? AND id IN (SELECT value FROM json_each(?))"
	sqlUploadDrop = "DELETE FROM %s WHERE box_uid = ? AND upload_id IN (SELECT value FROM json_each(?))"
)

// boxTables are every table that holds rows of one box, by box_uid (fixed names only).
var boxTables = []string{"speedtest", "ping_hour", "event", "diagnostics", "command", "box_case", "upload_log", "row_conflict",
	"audit", "audit_chain", "audit_conflict", "box"}

// uploadTables are the tables whose rows carry the upload that brought them.
var uploadTables = []string{"speedtest", "ping_hour", "event", "diagnostics"}

// Rebind binds a box to a current token (orphaned, unbound or another one). maxBoxes is the
// target's box limit (0: none); the box is refused when the target holds that many already.
func (s *Store) Rebind(uid, token string, maxBoxes int64) error {
	return s.write(func() error {
		if !s.boxExists(uid) {
			return ErrNoBox
		}
		owner, _, err := s.text(sqlBoxToken, uid)
		if err != nil || owner == token {
			return err
		}
		n, _, err := s.one(sqlTokenBoxes, token)
		if err != nil {
			return err
		}
		if maxBoxes > 0 && n >= maxBoxes {
			return ErrBoxLimit
		}
		_, err = s.exec(sqlRebind, token, uid)
		return err
	})
}

// Removed counts the rows of the chosen uploads, per table in the order of uploadTables, the
// conflicts they brought, and the waiting rows put into place.
type Removed struct {
	Uploads   []int64
	Rows      [4]int64
	Conflicts int64
	Restored  int64
}

// RemoveUploads deletes what the chosen uploads of one box stored (brief 5.3) and their
// conflicts, puts into place the rows that waited in row_conflict for the ids they held (and a
// ping hour's version before them), and marks the uploads removed; with dry it does the same in
// a transaction it rolls back, so the counts are exact. Corrections an upload made to earlier
// rows are not undone (this slice keeps no copy of the replaced values).
func (s *Store) RemoveUploads(uid string, ids []int64, dry bool) (Removed, error) {
	var r Removed
	list := idList(ids)
	err := s.write(func() error {
		found, err := s.ints(sqlUploadsOf, uid, list)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return ErrNoUploads
		}
		r.Uploads = found
		if r.Conflicts, err = s.exec(sqlConflictOfUp, uid, list); err != nil {
			return err
		}
		for i, t := range uploadTables {
			if r.Rows[i], err = s.exec(strings.Replace(sqlUploadDrop, "%s", t, 1), uid, list); err != nil {
				return err
			}
		}
		if r.Restored, err = s.restoreFree(uid); err != nil {
			return err
		}
		if dry {
			return errDryRun
		}
		_, err = s.exec(sqlUploadMark, uid, list)
		return err
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	return r, err
}

// UploadSelect chooses uploads of a box by where they came from and when they were received
// (brief S-13 9.4: --from-address, --since/--until): Address "" any, the times in Unix
// milliseconds, Since inclusive, Until exclusive.
type UploadSelect struct {
	Address      string
	Since, Until int64
}

// MaxSelected is the most uploads one selection may name (as --upload).
const MaxSelected = 1000

// ErrTooMany means the selection names more than MaxSelected uploads; narrow it.
var ErrTooMany = errors.New("more than 1000 uploads match: narrow the selection")

// UploadsMatching gives the ids of the uploads of uid that sel names, not yet removed.
func (s *Store) UploadsMatching(uid string, sel UploadSelect) ([]int64, error) {
	var ids []int64
	err := s.write(func() error {
		var err error
		ids, err = s.ints(sqlUploadsBy, uid, sel.Address, sel.Address, sel.Since, sel.Until)
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case len(ids) == 0:
		return nil, ErrNoUploads
	case len(ids) > MaxSelected:
		return nil, ErrTooMany
	}
	return ids, nil
}

// idList is the ids as a JSON array for json_each (a bound value, never SQL text).
func idList(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// ints reads the first column of every row as an integer. The caller holds s.mu.
func (s *Store) ints(sql string, args ...any) ([]int64, error) {
	st, err := s.prep(sql)
	if err != nil {
		return nil, err
	}
	if err := bindAll(st, args); err != nil {
		return nil, err
	}
	defer func() { _ = st.Reset() }()
	var out []int64
	for st.Step() {
		out = append(out, st.ColumnInt64(0))
	}
	return out, st.Err()
}

// DeleteBox deletes every row of one box in one transaction (by its id, or by the box table's
// row number for a stored id that breaks the id rule). The freed pages are overwritten
// (secure_delete); Compact then shrinks the file.
func (s *Store) DeleteBox(uid string) (int64, error) {
	var n int64
	err := s.write(func() error {
		if !s.boxExists(uid) {
			return ErrNoBox
		}
		for _, t := range boxTables {
			c, err := s.exec("DELETE FROM "+t+" WHERE box_uid = ?", uid)
			if err != nil {
				return err
			}
			n += c
		}
		return nil
	})
	return n, err
}

// BoxUIDAtRow is the stored id of the box table's row n (for an id no URL or argument can name).
func (s *Store) BoxUIDAtRow(n int64) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text("SELECT box_uid FROM box WHERE rowid = ?", n)
}

// Compact folds the WAL into the file (truncating it) and rebuilds the file, so deleted data is
// gone from both. It waits for other connections up to the busy timeout.
func (s *Store) Compact() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range []string{"PRAGMA wal_checkpoint(TRUNCATE)", "VACUUM", "PRAGMA wal_checkpoint(TRUNCATE)"} {
		if err := s.c.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// BoxEntry is one box as check sees it.
type BoxEntry struct {
	Row      int64
	UID      string
	Token    string
	LastSeen int64
}

// AllBoxes lists every box (at most limit), for check.
func (s *Store) AllBoxes(limit int64) ([]BoxEntry, error) {
	var out []BoxEntry
	err := s.query("SELECT rowid, box_uid, ifnull(token_name, ''), ifnull(last_seen, 0) FROM box ORDER BY rowid LIMIT ?",
		[]any{limit}, func(st *sq.Stmt) {
			out = append(out, BoxEntry{Row: st.ColumnInt64(0), UID: st.ColumnText(1), Token: st.ColumnText(2), LastSeen: st.ColumnInt64(3)})
		})
	return out, err
}
