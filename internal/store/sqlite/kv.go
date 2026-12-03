package sqlite

import (
	"context"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

const selKV = "SELECT v, ts FROM kv WHERE k = ?"

// PutKV writes a registered key (F-04b 3.7). ts is the time the value is about (for
// active_mode the switch time). There is no free-form Put: the key carries its own check.
func (s *Store) PutKV(ctx context.Context, key store.KVKey, value string, ts time.Time) error {
	if key.Check == nil || store.ReadOnlyKey(key.Name) || len(key.Name) > 128 {
		return store.Invalid("key")
	}
	if len(value) > store.MaxKVValue {
		return store.Invalid("value")
	}
	if err := key.Check(value); err != nil {
		return err
	}
	return s.write(ctx, 1, func(w *wtx) error {
		_, err := w.s.exec(kvUpsert, key.Name, value, store.MS(ts))
		return err
	})
}

// GetKV reads a key; ok is false when it is not stored. A stored value that fails the key's
// check is returned with ErrInvalid, so a reader never takes it as a fact.
func (s *Store) GetKV(ctx context.Context, key store.KVKey) (value string, ts time.Time, ok bool, err error) {
	err = s.read(ctx, func(r *stmts) error {
		ok, err = r.one(selKV, func(st *sq.Stmt) error {
			value, ts = st.ColumnText(0), store.FromMS(st.ColumnInt64(1))
			return nil
		}, key.Name)
		return err
	})
	if err == nil && ok && key.Check != nil && !store.ReadOnlyKey(key.Name) {
		err = key.Check(value)
	}
	return value, ts, ok, err
}

// DBID gives the database's random id (F-04b 3.7).
func (s *Store) DBID(ctx context.Context) (string, error) {
	v, _, ok, err := s.GetKV(ctx, store.KVKey{Name: "db_id"})
	if err == nil && !ok {
		err = store.Unavailable("no_db_id", nil)
	}
	return v, err
}
