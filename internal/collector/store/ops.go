//go:build !router

package store

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	sq "github.com/ncruces/go-sqlite3"
)

// Operations of slice 3 (brief S-13 5.3, 5.4, 6.4): retention, the delayed delete after a
// withdrawn consent, quiet boxes, and the admin commands' changes. Each runs in one short write
// transaction, so uploads meanwhile wait inside their bound.

// WithdrawDelay is how long reports and events stay after share_diagnostics went off (Q-4): one
// forged upload cannot destroy them, the box's next "true" keeps them.
const WithdrawDelay = 24 * 60 * 60 * 1000

// Errors of the admin commands; they name the rule, never a value.
var (
	ErrNoBox     = errors.New("store: no box of that id")
	ErrBoxLimit  = errors.New("store: the token's box limit would be passed")
	ErrNoUploads = errors.New("store: none of those uploads belongs to that box")
	errDryRun    = errors.New("store: dry run")
)

// Pruned counts what one pass removed.
type Pruned struct{ Speedtests, PingHours, Events, Commands, Reports, Conflicts int64 }

// prune statements: a row is as old as its ts, or its received time when ts is NULL.
var pruneSQL = []string{
	"DELETE FROM speedtest WHERE ifnull(ts, received) < ?",
	"DELETE FROM ping_hour WHERE ifnull(hour, received) < ?",
	"DELETE FROM event WHERE ifnull(ts, received) < ?",
	"DELETE FROM command WHERE created < ? AND state <> 'queued'",
	// a waiting conflict is as old as the row it shadows: the ts of a speed row or event
	// ($[1]), the hour of a ping hour ($[0]), else its received time.
	"DELETE FROM row_conflict WHERE ifnull(CASE kind WHEN 'ping_hour' THEN json_extract(row, '$[0]') " +
		"ELSE json_extract(row, '$[1]') END, received) < ?",
}

// Prune deletes measurements older than cutoff (ms UTC); serve runs it once a day with
// --keep-days (default 0: nothing is pruned).
func (s *Store) Prune(cutoff int64) (Pruned, error) {
	var p Pruned
	counts := []*int64{&p.Speedtests, &p.PingHours, &p.Events, &p.Commands, &p.Conflicts}
	err := s.write(func() error {
		for i, q := range pruneSQL {
			n, err := s.exec(q, cutoff)
			if err != nil {
				return err
			}
			*counts[i] = n
		}
		return nil
	})
	return p, err
}

const (
	sqlWithdrawnBoxes = "SELECT box_uid FROM box WHERE diagnostics_shared = 0 AND withdrawn_at IS NOT NULL AND withdrawn_at <= ?"
	sqlDropReports    = "DELETE FROM diagnostics WHERE box_uid = ?"
	sqlDropEvents     = "DELETE FROM event WHERE box_uid = ?"
	sqlWithdrawDone   = "UPDATE box SET withdrawn_at = NULL WHERE box_uid = ?"
)

// DeleteWithdrawn deletes the reports and events of each box whose consent was withdrawn at
// least WithdrawDelay before now and not given again.
func (s *Store) DeleteWithdrawn(now int64) (Pruned, error) {
	var p Pruned
	err := s.write(func() error {
		uids, err := s.texts(sqlWithdrawnBoxes, now-WithdrawDelay)
		if err != nil {
			return err
		}
		for _, uid := range uids {
			r, err1 := s.exec(sqlDropReports, uid)
			e, err2 := s.exec(sqlDropEvents, uid)
			_, err3 := s.exec(sqlWithdrawDone, uid)
			if err := errors.Join(err1, err2, err3); err != nil {
				return err
			}
			p.Reports, p.Events = p.Reports+r, p.Events+e
		}
		return nil
	})
	return p, err
}

const sqlQuiet = "SELECT box_uid FROM box WHERE last_seen < ? ORDER BY last_seen LIMIT 1000"

// QuietBoxes are the boxes whose last upload is before since (ms UTC), oldest first.
func (s *Store) QuietBoxes(since int64) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.texts(sqlQuiet, since)
}

// write runs fn in one write transaction under the store's lock.
func (s *Store) write(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tx(fn)
}

// texts reads the first column of every row as text. The caller holds s.mu.
func (s *Store) texts(sql string, args ...any) ([]string, error) {
	st, err := s.prep(sql)
	if err != nil {
		return nil, err
	}
	if err := bindAll(st, args); err != nil {
		return nil, err
	}
	defer func() { _ = st.Reset() }()
	var out []string
	for st.Step() {
		out = append(out, st.ColumnText(0))
	}
	return out, st.Err()
}

// Backup writes a consistent copy of the database to path with VACUUM INTO, then checks the
// copy. path must not exist: it is made empty first with O_EXCL and mode 0600 (never through a
// link), so the copy is the owner's alone. It runs beside a serving server: the copy is one
// read transaction.
func (s *Store) Backup(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- the operator's backup target, created new, no link followed
	if err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, _, err := s.c.Prepare("VACUUM INTO ?")
	if err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.BindText(1, path); err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	if err := st.Exec(); err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	return checkCopy(path)
}

func checkCopy(path string) error {
	c, err := sq.OpenFlags(path, sq.OPEN_READONLY|sq.OPEN_NOFOLLOW)
	if err != nil {
		return fmt.Errorf("store: backup check: %w", err)
	}
	defer func() { _ = c.Close() }()
	st, _, err := c.Prepare("PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("store: backup check: %w", err)
	}
	defer func() { _ = st.Close() }()
	if !st.Step() || st.ColumnText(0) != "ok" {
		return errors.New("store: the backup copy fails its integrity check")
	}
	return nil
}
