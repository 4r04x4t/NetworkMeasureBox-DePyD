//go:build !router

package store

// Retention of the audit records (brief S-13 6.4, Q-3: 365 days, the operator's
// serve --audit-keep-days): records and conflicting records received before the cutoff are
// deleted, in current and rotated streams alike; a rotated stream (audit-rotate) closed before
// the cutoff whose records are all gone is deleted with them. A current stream keeps its row:
// its last seq and hash still link the box's next record.

// AuditPruned counts what one pass removed.
type AuditPruned struct{ Records, Conflicts, Streams int64 }

const (
	sqlAuditPrune     = "DELETE FROM audit WHERE received < ?"
	sqlAuditConfPrune = "DELETE FROM audit_conflict WHERE received < ?"
	sqlAuditChainGone = "DELETE FROM audit_chain WHERE rotated > 0 AND closed < ? AND NOT EXISTS (SELECT 1 FROM audit a " +
		"WHERE a.box_uid = audit_chain.box_uid AND a.chain = audit_chain.chain AND a.rotated = audit_chain.rotated)"
)

// PruneAudit deletes audit records received before cutoff (ms UTC).
func (s *Store) PruneAudit(cutoff int64) (AuditPruned, error) {
	var p AuditPruned
	err := s.write(func() error {
		var err error
		if p.Records, err = s.exec(sqlAuditPrune, cutoff); err != nil {
			return err
		}
		if p.Conflicts, err = s.exec(sqlAuditConfPrune, cutoff); err != nil {
			return err
		}
		p.Streams, err = s.exec(sqlAuditChainGone, cutoff)
		return err
	})
	return p, err
}
