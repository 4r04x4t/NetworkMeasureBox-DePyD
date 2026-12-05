//go:build !router

// Package store is the collector's own SQLite database (brief S-13 5.3, 6.3): one writer
// connection, one write transaction per request, bound parameters only, column names only from
// fixed lists. It links none of the box's store code: the collector has its own tables (the
// Python server's), and the box's store is a box's.
package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	sq "github.com/ncruces/go-sqlite3"
)

// FileName is the database inside the data folder (the Python name).
const FileName = "collector.db"

// busyMs is how long a statement waits for another process's lock (a CLI command).
const busyMs = 30_000

// Store is the open database. Its methods are safe for concurrent use; writes are serialised.
type Store struct {
	mu sync.Mutex
	c  *sq.Conn
	st map[string]*sq.Stmt
	// Limits are the per-box row caps (brief 5.3).
	Limits Limits
}

// Limits of what one box may keep. A body that would pass one is refused with 507.
type Limits struct {
	SpeedPerBox int64
	PingPerBox  int64
	EventPerBox int64
	// Imported is the storage of all boxes of a token without a box limit together.
	Imported struct{ SpeedPerBox, PingPerBox, EventPerBox int64 }
}

// forToken is the storage quota of a token: the per-box caps times its box limit, or the
// Imported figures for a token without one (made by a Python server).
func (l Limits) forToken(maxBoxes int64) Limits {
	if maxBoxes <= 0 {
		return Limits{SpeedPerBox: l.Imported.SpeedPerBox, PingPerBox: l.Imported.PingPerBox, EventPerBox: l.Imported.EventPerBox}
	}
	return Limits{SpeedPerBox: l.SpeedPerBox * maxBoxes, PingPerBox: l.PingPerBox * maxBoxes, EventPerBox: l.EventPerBox * maxBoxes}
}

// DefaultLimits are the brief's defaults.
func DefaultLimits() Limits {
	l := Limits{SpeedPerBox: 500_000, PingPerBox: 2_000_000, EventPerBox: 200_000}
	l.Imported.SpeedPerBox, l.Imported.PingPerBox, l.Imported.EventPerBox = 10_000_000, 40_000_000, 4_000_000
	return l
}

// Open opens or makes dir/collector.db, file mode 0600, with the defensive settings for a file
// that may come from a Python collector that faced the internet.
func Open(dir string) (*Store, error) {
	path := filepath.Join(dir, FileName)
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return nil, errors.New("store: collector.db is not a regular file")
	}
	c, err := sq.OpenFlags(path, sq.OPEN_READWRITE|sq.OPEN_CREATE|sq.OPEN_NOFOLLOW)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	s := &Store{c: c, st: map[string]*sq.Stmt{}, Limits: DefaultLimits()}
	if err := s.setup(path); err != nil {
		_ = c.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) setup(path string) error {
	for _, d := range []struct {
		op sq.DBConfig
		on bool
	}{{sq.DBCONFIG_DEFENSIVE, true}, {sq.DBCONFIG_ENABLE_TRIGGER, false}, {sq.DBCONFIG_ENABLE_VIEW, false}, {sq.DBCONFIG_TRUSTED_SCHEMA, false}} {
		if got, err := s.c.Config(d.op, d.on); err != nil || got != d.on {
			return fmt.Errorf("store: db_config %d: %v", d.op, err)
		}
	}
	if err := s.c.BusyTimeout(busyMs * 1e6); err != nil {
		return fmt.Errorf("store: busy timeout: %w", err)
	}
	for _, p := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA secure_delete=ON",
		"PRAGMA trusted_schema=OFF", "PRAGMA foreign_keys=OFF"} {
		if err := s.c.Exec(p); err != nil {
			return fmt.Errorf("store: %s: %w", p, err)
		}
	}
	if err := s.c.Exec(schema); err != nil {
		return fmt.Errorf("store: schema: %w", err)
	}
	if err := s.addColumns(); err != nil {
		return err
	}
	return tighten(path)
}

// tighten makes the database files the owner's alone (a Python folder is often 0644).
func tighten(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("store: chmod: %w", err)
		}
	}
	return nil
}

func (s *Store) addColumns() error {
	for _, a := range addedColumns {
		has, err := s.hasColumn(a.table, a.column)
		if err != nil {
			return err
		}
		if !has {
			if err := s.c.Exec("ALTER TABLE " + a.table + " ADD COLUMN " + a.column + " " + a.typ); err != nil {
				return fmt.Errorf("store: add column: %w", err)
			}
		}
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	st, _, err := s.c.Prepare("SELECT 1 FROM pragma_table_info(?) WHERE name = ?")
	if err != nil {
		return false, fmt.Errorf("store: table info: %w", err)
	}
	defer func() { _ = st.Close() }()
	_ = st.BindText(1, table)
	_ = st.BindText(2, column)
	has := st.Step()
	return has, st.Err()
}

// Close closes the statements and the connection.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, st := range s.st {
		_ = st.Close()
		delete(s.st, k)
	}
	return s.c.Close()
}
