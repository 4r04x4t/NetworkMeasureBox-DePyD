//go:build !router

package store

import (
	"bytes"
	"errors"

	"nmb/internal/collector/wire"
)

// The maintenance audit intake (brief S-13 7.1, 7.3; B-1): a gapless stream per box and chain,
// each appended record linked to the one before by the hash rule of F-04c 3.8.2, a repeat taken
// only when byte for byte the stored record, conflicting records kept beside the stream, and
// caps that refuse and never drop.

// Caps of the audit intake (brief 7.1, 7.3 †; spec/api/collector-logs.json).
const (
	MaxAuditChains    = 8
	MaxAuditConflicts = 1000
	MaxAuditRecords   = 100_000
)

// AuditResult is what an audit body did: Acked is the chain's last stored seq (0: none),
// Stored the records it added, NewChain that it opened a chain.
type AuditResult struct {
	Acked, Stored int64
	NewChain      bool
}

// chainRow is the current stream of one box and chain.
type chainRow struct {
	found    bool
	firstSeq int64
	lastSeq  int64
	lastHash string // "" unknown: a chain opened past seq 1
	closed   bool
	conflict bool
}

const (
	sqlChainGet = "SELECT first_seq, last_seq, coalesce(last_hash, ''), closed IS NOT NULL, conflict_at IS NOT NULL " +
		"FROM audit_chain WHERE box_uid = ? AND chain = ? AND rotated = 0"
	sqlChainCount = "SELECT count(*) FROM audit_chain WHERE box_uid = ? AND rotated = 0"
	sqlChainClose = "UPDATE audit_chain SET closed = ? WHERE box_uid = ? AND rotated = 0 AND closed IS NULL"
	sqlChainOpen  = "INSERT INTO audit_chain (box_uid, chain, rotated, opened, source_ip, first_seq, last_seq, last_hash) " +
		"VALUES (?, ?, 0, ?, ?, ?, ?, ?)"
	sqlChainMove     = "UPDATE audit_chain SET last_seq = ?, last_hash = ? WHERE box_uid = ? AND chain = ? AND rotated = 0"
	sqlChainConflict = "UPDATE audit_chain SET conflict_at = coalesce(conflict_at, ?) WHERE box_uid = ? AND chain = ? AND rotated = 0"
	sqlChainRefused  = "UPDATE audit_chain SET refused = refused + ? WHERE box_uid = ? AND chain = ? AND rotated = 0"
	sqlAuditCount    = "SELECT count(*) FROM audit WHERE box_uid = ?"
	sqlAuditLine     = "SELECT line FROM audit WHERE box_uid = ? AND chain = ? AND rotated = 0 AND seq = ?"
	sqlAuditInsert   = "INSERT INTO audit (box_uid, chain, rotated, seq, received, source_ip, line) VALUES (?, ?, 0, ?, ?, ?, ?)"
	sqlAuditConflN   = "SELECT count(*) FROM audit_conflict WHERE box_uid = ?"
	sqlAuditConflAdd = "INSERT INTO audit_conflict (box_uid, chain, seq, received, source_ip, line) VALUES (?, ?, ?, ?, ?, ?)"
	sqlLogBox        = "INSERT INTO box (box_uid, token_name, source_ip, first_seen, last_seen, diagnostics_shared) " +
		"VALUES (?, ?, ?, ?4, ?4, 1) ON CONFLICT (box_uid) DO UPDATE SET source_ip = excluded.source_ip, " +
		"last_seen = excluded.last_seen, diagnostics_shared = 1, withdrawn_at = NULL"
	sqlUploadLines = "UPDATE upload_log SET log_lines = ?, audit_records = ?, repeats = ? WHERE id = ?"
)

// Audit stores one decoded audit body in one transaction. The refusal is RefNone when every
// record was taken; RefSequenceGap and RefAuditConflict come with the result's Acked.
func (s *Store) Audit(w Who, l *wire.Logs) (AuditResult, wire.Refusal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res AuditResult
	ref := wire.RefNone
	err := s.tx(func() error {
		var err error
		res, ref, err = s.auditTx(w, l)
		return err
	})
	if err != nil && !errors.Is(err, errRefused) {
		return AuditResult{}, wire.RefInternal, err
	}
	return res, ref, nil
}

func (s *Store) auditTx(w Who, l *wire.Logs) (AuditResult, wire.Refusal, error) {
	upload, ref, err := s.logUpload(w, l.BoxUID)
	if ref != wire.RefNone || err != nil {
		return AuditResult{}, ref, refusedOr(err)
	}
	c, err := s.chain(l.BoxUID, l.Chain)
	if err != nil {
		return AuditResult{}, wire.RefNone, err
	}
	var res AuditResult
	if !c.found {
		if ref, err = s.openChain(w, l, &c); ref != wire.RefNone || err != nil {
			_, _ = s.exec(sqlUploadRefusal, ref.Code(), upload)
			return AuditResult{}, ref, err
		}
		res.NewChain = true
	}
	res, ref, err = s.appendRecords(w, l, &c, res)
	if err != nil {
		return AuditResult{}, wire.RefNone, err
	}
	if ref != wire.RefNone {
		_, _ = s.exec(sqlUploadRefusal, ref.Code(), upload)
	}
	_, err = s.exec(sqlUploadLines, int64(0), res.Stored, int64(l.Lines())-res.Stored, upload)
	return res, ref, err
}

// logUpload checks the binding of the box, makes or refreshes its row and starts the upload
// record of a logs body.
func (s *Store) logUpload(w Who, uid string) (int64, wire.Refusal, error) {
	if r, err := s.binding(uid, w); r != wire.RefNone || err != nil {
		return 0, r, err
	}
	if _, err := s.exec(sqlLogBox, uid, w.Token, w.Source, w.NowMs); err != nil {
		return 0, wire.RefNone, err
	}
	if _, err := s.exec(sqlUploadStart, w.NowMs, uid, w.Token, w.Source, wire.PathLogs); err != nil {
		return 0, wire.RefNone, err
	}
	return s.c.LastInsertRowID(), wire.RefNone, nil
}

func (s *Store) chain(uid, chain string) (chainRow, error) {
	st, err := s.prep(sqlChainGet)
	if err != nil {
		return chainRow{}, err
	}
	if err := bindAll(st, []any{uid, chain}); err != nil {
		return chainRow{}, err
	}
	defer func() { _ = st.Reset() }()
	if !st.Step() {
		return chainRow{}, st.Err()
	}
	return chainRow{found: true, firstSeq: st.ColumnInt64(0), lastSeq: st.ColumnInt64(1), lastHash: st.ColumnText(2),
		closed: st.ColumnBool(3), conflict: st.ColumnBool(4)}, nil
}

// openChain starts a new stream at the body's first_seq and closes the box's other current
// chains; a ninth current chain is refused.
func (s *Store) openChain(w Who, l *wire.Logs, c *chainRow) (wire.Refusal, error) {
	n, _, err := s.one(sqlChainCount, l.BoxUID)
	if err != nil {
		return wire.RefNone, err
	}
	if n >= MaxAuditChains {
		return wire.RefChainLimit, nil
	}
	if _, err := s.exec(sqlChainClose, w.NowMs, l.BoxUID); err != nil {
		return wire.RefNone, err
	}
	*c = chainRow{found: true, firstSeq: l.FirstSeq, lastSeq: l.FirstSeq - 1}
	var hash any // unknown before a chain opened past seq 1
	if l.FirstSeq == 1 {
		c.lastHash, hash = wire.ZeroHash, wire.ZeroHash
	}
	_, err = s.exec(sqlChainOpen, l.BoxUID, l.Chain, w.NowMs, w.Source, l.FirstSeq, c.lastSeq, hash)
	return wire.RefNone, err
}

// appendRecords walks the records: repeats are compared, new records linked and stored, the
// first that does not fit ends the walk as a gap or a conflict.
func (s *Store) appendRecords(w Who, l *wire.Logs, c *chainRow, res AuditResult) (AuditResult, wire.Refusal, error) {
	if c.closed || c.conflict {
		return s.conflict(w, l, c, 0, res)
	}
	if full, err := s.auditFull(l, c); full || err != nil {
		return res, wire.RefAuditFull, err
	}
	for i := 0; i < l.Lines(); i++ {
		seq, line, m := l.FirstSeq+int64(i), l.Line(i), l.Meta(i)
		switch {
		case seq > c.lastSeq+1:
			res.Acked = c.lastSeq
			return res, wire.RefSequenceGap, nil
		case seq <= c.lastSeq:
			same, err := s.sameRecord(l, c, seq, line)
			if err != nil || !same {
				return s.conflictOr(w, l, c, i, res, err)
			}
		default:
			if c.lastHash != "" && m.Prev != c.lastHash || !wire.AuditHashOK(line, m.Hash) {
				return s.conflict(w, l, c, i, res)
			}
			if _, err := s.exec(sqlAuditInsert, l.BoxUID, l.Chain, seq, w.NowMs, w.Source, string(line)); err != nil {
				return res, wire.RefNone, err
			}
			c.lastSeq, c.lastHash = seq, m.Hash
			res.Stored++
		}
	}
	res.Acked = c.lastSeq
	_, err := s.exec(sqlChainMove, c.lastSeq, nullable(c.lastHash), l.BoxUID, l.Chain)
	return res, wire.RefNone, err
}

// auditFull: the records this body would add pass the box's cap (counted before any is stored,
// so a body is taken whole or refused).
func (s *Store) auditFull(l *wire.Logs, c *chainRow) (bool, error) {
	add := l.LastSeq() - max(c.lastSeq, l.FirstSeq-1)
	if add <= 0 {
		return false, nil
	}
	n, _, err := s.one(sqlAuditCount, l.BoxUID)
	return n+add > MaxAuditRecords, err
}

// sameRecord: a repeat is taken only when byte for byte the stored record. A seq below the
// chain's first was never stored here and cannot be a repeat.
func (s *Store) sameRecord(l *wire.Logs, c *chainRow, seq int64, line []byte) (bool, error) {
	if seq < c.firstSeq {
		return false, nil
	}
	stored, found, err := s.text(sqlAuditLine, l.BoxUID, l.Chain, seq)
	return found && bytes.Equal([]byte(stored), line), err
}

func (s *Store) conflictOr(w Who, l *wire.Logs, c *chainRow, i int, res AuditResult, err error) (AuditResult, wire.Refusal, error) {
	if err != nil {
		return res, wire.RefNone, err
	}
	return s.conflict(w, l, c, i, res)
}

// conflict keeps the records from i on in the side table (both versions stay), marks the chain
// and answers 409 with the stored end. Past the side table's cap nothing more is kept: 507,
// and the refused records are counted on the chain.
func (s *Store) conflict(w Who, l *wire.Logs, c *chainRow, i int, res AuditResult) (AuditResult, wire.Refusal, error) {
	res.Acked = c.lastSeq
	if _, err := s.exec(sqlChainMove, c.lastSeq, nullable(c.lastHash), l.BoxUID, l.Chain); err != nil {
		return res, wire.RefNone, err
	}
	if _, err := s.exec(sqlChainConflict, w.NowMs, l.BoxUID, l.Chain); err != nil {
		return res, wire.RefNone, err
	}
	n, _, err := s.one(sqlAuditConflN, l.BoxUID)
	if err != nil {
		return res, wire.RefNone, err
	}
	rest := int64(l.Lines() - i)
	if n+rest > MaxAuditConflicts {
		_, err := s.exec(sqlChainRefused, rest, l.BoxUID, l.Chain)
		return res, wire.RefAuditConflictLimit, err
	}
	for k := i; k < l.Lines(); k++ {
		if _, err := s.exec(sqlAuditConflAdd, l.BoxUID, l.Chain, l.FirstSeq+int64(k), w.NowMs, w.Source, string(l.Line(k))); err != nil {
			return res, wire.RefNone, err
		}
	}
	return res, wire.RefAuditConflict, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
