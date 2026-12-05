//go:build !router

package store

import (
	"fmt"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/collector/wire"
)

// prep gives the cached statement of a constant text. The caller holds s.mu.
func (s *Store) prep(sql string) (*sq.Stmt, error) {
	if st, ok := s.st[sql]; ok {
		return st, nil
	}
	st, tail, err := s.c.Prepare(sql)
	if err != nil {
		return nil, fmt.Errorf("store: prepare: %w", err)
	}
	if tail != "" {
		_ = st.Close()
		return nil, fmt.Errorf("store: prepare: more than one statement")
	}
	s.st[sql] = st
	return st, nil
}

func bindAll(st *sq.Stmt, args []any) error {
	if err := st.Reset(); err != nil {
		return err
	}
	if err := st.ClearBindings(); err != nil {
		return err
	}
	for i, a := range args {
		if err := bindOne(st, i+1, a); err != nil {
			return fmt.Errorf("store: bind %d: %w", i+1, err)
		}
	}
	return nil
}

func bindOne(st *sq.Stmt, n int, a any) error {
	switch v := a.(type) {
	case nil:
		return st.BindNull(n)
	case int64:
		return st.BindInt64(n, v)
	case bool:
		return st.BindBool(n, v)
	case float64:
		return st.BindFloat(n, v)
	case string:
		return st.BindText(n, v)
	case wire.Value:
		return bindValue(st, n, v)
	}
	return fmt.Errorf("type %T", a)
}

// bindValue binds a decoded member: absent or unusable is NULL.
func bindValue(st *sq.Stmt, n int, v wire.Value) error {
	switch v.Kind {
	case wire.Int:
		return st.BindInt64(n, v.I)
	case wire.Real:
		return st.BindFloat(n, v.F)
	case wire.Text:
		return st.BindText(n, string(v.B))
	}
	return st.BindNull(n)
}

// exec runs a statement without rows and gives the rows it changed.
func (s *Store) exec(sql string, args ...any) (int64, error) {
	st, err := s.prep(sql)
	if err != nil {
		return 0, err
	}
	if err := bindAll(st, args); err != nil {
		return 0, err
	}
	if err := st.Exec(); err != nil {
		return 0, fmt.Errorf("store: exec: %w", err)
	}
	return s.c.Changes(), nil
}

// one reads the first column of the first row as an integer; false: no row or NULL.
func (s *Store) one(sql string, args ...any) (int64, bool, error) {
	st, err := s.prep(sql)
	if err != nil {
		return 0, false, err
	}
	if err := bindAll(st, args); err != nil {
		return 0, false, err
	}
	defer func() { _ = st.Reset() }()
	if !st.Step() {
		return 0, false, st.Err()
	}
	if st.ColumnType(0) == sq.NULL {
		return 0, false, nil
	}
	return st.ColumnInt64(0), true, nil
}

// text reads the first column of the first row as text; false: no row or NULL.
func (s *Store) text(sql string, args ...any) (string, bool, error) {
	st, err := s.prep(sql)
	if err != nil {
		return "", false, err
	}
	if err := bindAll(st, args); err != nil {
		return "", false, err
	}
	defer func() { _ = st.Reset() }()
	if !st.Step() {
		return "", false, st.Err()
	}
	if st.ColumnType(0) == sq.NULL {
		return "", false, nil
	}
	return st.ColumnText(0), true, nil
}

// tx runs fn in one BEGIN IMMEDIATE transaction; fn's error or a panic rolls it back.
func (s *Store) tx(fn func() error) (err error) {
	if err := s.c.Exec("BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	done := false
	defer func() {
		if !done {
			_ = s.c.Exec("ROLLBACK")
		}
	}()
	if err := fn(); err != nil {
		return err
	}
	if err := s.c.Exec("COMMIT"); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	done = true
	return nil
}
