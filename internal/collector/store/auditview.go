//go:build !router

package store

import (
	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/collector/wire"
)

// What the box page, check and audit-rotate read and change of the audit intake, and the upload
// record of a log body (brief S-13 7.1, 7.3).

// AuditChain is one stream of a box. Rotated 0 is current; Closed, ConflictAt 0: not.
type AuditChain struct {
	Chain      string
	Rotated    int64
	Opened     int64
	Source     string
	FirstSeq   int64
	LastSeq    int64
	Closed     int64
	ConflictAt int64
	Refused    int64
}

// AuditConflict is one kept conflicting record beside the stored one of its seq (when there is
// one): the times and source addresses of both uploads.
type AuditConflict struct {
	Chain          string
	Seq            int64
	Received       int64
	Source         string
	StoredReceived Cell
	StoredSource   Cell
}

// MaxAuditShown is how many conflicting records the box page lists, oldest first.
const MaxAuditShown = 50

const (
	sqlChainList = "SELECT chain, rotated, opened, coalesce(source_ip, ''), first_seq, last_seq, coalesce(closed, 0), " +
		"coalesce(conflict_at, 0), refused FROM audit_chain WHERE box_uid = ? ORDER BY rotated = 0 DESC, opened DESC, rowid DESC LIMIT ?"
	sqlAuditConflList = "SELECT c.chain, c.seq, c.received, coalesce(c.source_ip, ''), a.received, a.source_ip " +
		"FROM audit_conflict c LEFT JOIN audit a ON a.box_uid = c.box_uid AND a.chain = c.chain AND a.rotated = 0 " +
		"AND a.seq = c.seq WHERE c.box_uid = ? ORDER BY c.id LIMIT ?"
	sqlAuditNotable = "SELECT box_uid, chain, opened, coalesce(conflict_at, 0) FROM audit_chain WHERE rotated = 0 " +
		"AND (opened >= ? OR conflict_at IS NOT NULL) ORDER BY opened DESC LIMIT ?"
	sqlUploadLogLines = "UPDATE upload_log SET log_lines = ?, log_dropped = ? WHERE id = ?"
	sqlRotateNext     = "SELECT coalesce(max(rotated), 0) + 1 FROM audit_chain WHERE box_uid = ?"
	sqlRotateAudit    = "UPDATE audit SET rotated = ? WHERE box_uid = ? AND rotated = 0"
	sqlRotateChains   = "UPDATE audit_chain SET rotated = ?, closed = coalesce(closed, ?) WHERE box_uid = ? AND rotated = 0"
)

// maxChainsShown bounds the chain list of one box (current ones and rotated ones).
const maxChainsShown = 64

// AuditChains are the box's streams, current ones first, newest first.
func (s *Store) AuditChains(uid string) ([]AuditChain, error) {
	var out []AuditChain
	err := s.query(sqlChainList, []any{uid, int64(maxChainsShown)}, func(st *sq.Stmt) {
		out = append(out, AuditChain{Chain: st.ColumnText(0), Rotated: st.ColumnInt64(1), Opened: st.ColumnInt64(2),
			Source: st.ColumnText(3), FirstSeq: st.ColumnInt64(4), LastSeq: st.ColumnInt64(5), Closed: st.ColumnInt64(6),
			ConflictAt: st.ColumnInt64(7), Refused: st.ColumnInt64(8)})
	})
	return out, err
}

// AuditConflicts are the box's kept conflicting records, at most MaxAuditShown.
func (s *Store) AuditConflicts(uid string) ([]AuditConflict, error) {
	var out []AuditConflict
	err := s.query(sqlAuditConflList, []any{uid, int64(MaxAuditShown)}, func(st *sq.Stmt) {
		out = append(out, AuditConflict{Chain: st.ColumnText(0), Seq: st.ColumnInt64(1), Received: st.ColumnInt64(2),
			Source: st.ColumnText(3), StoredReceived: cell(st, 4), StoredSource: cell(st, 5)})
	})
	return out, err
}

// AuditNotable is a current chain for check: opened since a time, or in conflict.
type AuditNotable struct {
	UID, Chain         string
	Opened, ConflictAt int64
}

// AuditNotables are the current chains opened since sinceMs and those in conflict, newest
// first, at most limit.
func (s *Store) AuditNotables(sinceMs, limit int64) ([]AuditNotable, error) {
	var out []AuditNotable
	err := s.query(sqlAuditNotable, []any{sinceMs, limit}, func(st *sq.Stmt) {
		out = append(out, AuditNotable{UID: st.ColumnText(0), Chain: st.ColumnText(1), Opened: st.ColumnInt64(2),
			ConflictAt: st.ColumnInt64(3)})
	})
	return out, err
}

// AuditRotate closes every current stream of the box (the operator's audit-rotate): records,
// conflicts and chains stay, numbered as rotated, and the box's next upload opens a new stream.
// It gives the number of streams closed.
func (s *Store) AuditRotate(uid string, nowMs int64) (int64, error) {
	var n int64
	err := s.write(func() error {
		if !s.boxExists(uid) {
			return ErrNoBox
		}
		next, _, err := s.one(sqlRotateNext, uid)
		if err != nil {
			return err
		}
		if _, err := s.exec(sqlRotateAudit, next, uid); err != nil {
			return err
		}
		n, err = s.exec(sqlRotateChains, next, nowMs, uid)
		return err
	})
	return n, err
}

// LogUpload checks a log body's box against its token, makes or refreshes the box row and
// records the upload with its line count; the caller stores the lines. A refused body leaves
// nothing.
func (s *Store) LogUpload(w Who, uid string, lines, dropped int64) (int64, wire.Refusal, error) {
	var id int64
	ref := wire.RefNone
	err := s.write(func() error {
		var err error
		if id, ref, err = s.logUpload(w, uid); ref != wire.RefNone || err != nil {
			return refusedOr(err)
		}
		_, err = s.exec(sqlUploadLogLines, lines, dropped, id)
		return err
	})
	if ref != wire.RefNone {
		return 0, ref, nil
	}
	return id, wire.RefNone, err
}

// LogRefused records the refusal of a log body whose lines were not stored.
func (s *Store) LogRefused(upload int64, code string) error {
	return s.write(func() error {
		_, err := s.exec(sqlUploadRefusal, code, upload)
		return err
	})
}

// TokenBoxes are the ids of the boxes bound to a token (the log quota of a token).
func (s *Store) TokenBoxes(token string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.texts("SELECT box_uid FROM box WHERE token_name = ? ORDER BY box_uid", token)
}
