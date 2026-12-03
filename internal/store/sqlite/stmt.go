package sqlite

import (
	"fmt"

	sq "github.com/ncruces/go-sqlite3"
)

// stmts is a cache of prepared statements of one connection. Statement texts are constants of
// this package; values are always bound, never put into the text (F-04b 3.3 point 8).
type stmts struct {
	c *sq.Conn
	m map[string]*sq.Stmt
}

func newStmts(c *sq.Conn) *stmts { return &stmts{c: c, m: map[string]*sq.Stmt{}} }

func (s *stmts) get(sql string) (*sq.Stmt, error) {
	if st, ok := s.m[sql]; ok {
		return st, nil
	}
	st, tail, err := s.c.Prepare(sql)
	if err != nil {
		return nil, fmt.Errorf("prepare: %w", err)
	}
	if tail != "" {
		_ = st.Close()
		return nil, fmt.Errorf("prepare: more than one statement")
	}
	s.m[sql] = st
	return st, nil
}

func (s *stmts) close() {
	for k, st := range s.m {
		_ = st.Close()
		delete(s.m, k)
	}
}

func bind(st *sq.Stmt, args []any) error {
	if err := st.ClearBindings(); err != nil {
		return err
	}
	for i, a := range args {
		if err := bindOne(st, i+1, a); err != nil {
			return fmt.Errorf("bind %d: %w", i+1, err)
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
	case int:
		return st.BindInt64(n, int64(v))
	case bool:
		return st.BindBool(n, v)
	case float64:
		return st.BindFloat(n, v)
	case string:
		return st.BindText(n, v)
	case []byte:
		if v == nil {
			return st.BindNull(n)
		}
		return st.BindRawText(n, v)
	}
	return fmt.Errorf("type %T", a)
}

// exec runs one statement that returns no rows and gives the number of changed rows.
func (s *stmts) exec(sql string, args ...any) (int64, error) {
	st, err := s.get(sql)
	if err != nil {
		return 0, err
	}
	defer func() { _ = st.Reset() }()
	if err := bind(st, args); err != nil {
		return 0, err
	}
	if err := st.Exec(); err != nil {
		return 0, err
	}
	return s.c.Changes(), nil
}

// query runs one statement and calls row for every result row.
func (s *stmts) query(sql string, row func(*sq.Stmt) error, args ...any) error {
	st, err := s.get(sql)
	if err != nil {
		return err
	}
	defer func() { _ = st.Reset() }()
	if err := bind(st, args); err != nil {
		return err
	}
	for st.Step() {
		if err := row(st); err != nil {
			return err
		}
	}
	return st.Err()
}

// one runs a query that returns at most one row; found is false without a row.
func (s *stmts) one(sql string, row func(*sq.Stmt) error, args ...any) (found bool, err error) {
	err = s.query(sql, func(st *sq.Stmt) error {
		if found {
			return nil
		}
		found = true
		return row(st)
	}, args...)
	return found, err
}
