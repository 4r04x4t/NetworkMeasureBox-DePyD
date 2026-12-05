package sqlite

import (
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// schemaSQL is the committed copy of spec/db/schema.sql (T-SPEC-2 keeps them equal; go:embed
// cannot reach spec/ from here, brief 4.1).
//
//go:embed schema.sql
var schemaSQL string

// markerKeys are Python's once-only markers; a new native file carries them with 0 so Python's
// passes never run on native rows (F-04b 3.7, 3.15 point 3).
var markerKeys = []string{
	"data_correction_2026_11_10",
	"data_correction_2026_11_10b",
	"data_correction_2026_11_10c",
	"setup_backfill_2026_11_10",
}

// File settings set before the first table (F-04b 3.2). page_size and auto_vacuum only take
// effect on an empty file.
var newFilePragmas = []string{
	"PRAGMA page_size=" + strconv.Itoa(PageSize),
	"PRAGMA auto_vacuum=INCREMENTAL",
	"PRAGMA application_id=" + strconv.Itoa(AppID),
}

const kvUpsert = "INSERT INTO kv(k, v, ts) VALUES(?, ?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v, ts = excluded.ts"

func (s *Store) prepareFile(fresh bool, o Options) error {
	if fresh {
		if err := s.initNew(o); err != nil {
			return store.Refused("io_error", fmt.Errorf("create: %w", err))
		}
	} else if err := s.checkOld(o); err != nil {
		return err
	}
	mode, err := s.journalWAL()
	if err != nil || mode != "wal" {
		return store.Refused("io_error", fmt.Errorf("journal_mode %q: %v", mode, err))
	}
	return nil
}

func (s *Store) initNew(o Options) error {
	for _, p := range newFilePragmas {
		if err := s.w.c.Exec(p); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	id, err := newDBID(randReader(o.Rand))
	if err != nil {
		return err
	}
	now := store.MS(o.Clock.Wall())
	if err := s.w.c.Exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	err = s.fillNew(now, id, o.Version)
	if err != nil {
		_ = s.w.c.Exec("ROLLBACK")
		return err
	}
	return s.w.c.Exec("COMMIT")
}

func (s *Store) fillNew(now int64, dbID string, version store.Opt[string]) error {
	if err := s.w.c.Exec(schemaSQL); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	if err := s.w.c.Exec("PRAGMA user_version=" + strconv.Itoa(SchemaVersion)); err != nil {
		return err
	}
	for _, k := range markerKeys {
		if _, err := s.w.exec(kvUpsert, k, "0", now); err != nil {
			return err
		}
	}
	if _, err := s.w.exec(kvUpsert, "db_id", dbID, now); err != nil {
		return err
	}
	_, err := s.w.exec("INSERT INTO schema_history(ts, from_version, to_version, from_app, nmb_version, detail) "+
		"VALUES(?, NULL, ?, 'native', ?, NULL)", now, int64(SchemaVersion), version.Arg())
	return err
}

func newDBID(r io.Reader) (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("db_id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// checkOld checks an existing native file: quick_check (brief 2.2, only at open), the tables of
// the schema, and user_version, which Python's init() sets to 1 on a native file it restored;
// it is repaired from schema_history (F-04b 3.1), else the file is refused.
func (s *Store) checkOld(o Options) error {
	if ok, err := s.quickCheck(); err != nil || !ok {
		return store.Refused("check_failed", err)
	}
	for _, t := range tables {
		n, err := s.count("SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?", t)
		if err != nil || n != 1 {
			return store.Refused("unknown_schema", fmt.Errorf("table %s: %v", t, err))
		}
	}
	uv, err := pragmaInt(s.w.c, "user_version")
	if err != nil {
		return store.Refused("io_error", err)
	}
	if err := s.migrateV3(uv, o.Version); err != nil {
		return err
	}
	if uv == SchemaVersion {
		return nil
	}
	n, err := s.count("SELECT count(*) FROM schema_history WHERE to_version = ?", int64(SchemaVersion))
	if err != nil || n == 0 {
		return store.Refused("native_without_history", err)
	}
	if err := s.w.c.Exec("PRAGMA user_version=" + strconv.Itoa(SchemaVersion)); err != nil {
		return store.Refused("io_error", err)
	}
	return nil
}

func (s *Store) quickCheck() (bool, error) {
	ok := false
	err := s.w.query("PRAGMA quick_check", func(st *sq.Stmt) error {
		ok = st.ColumnText(0) == "ok"
		return nil
	})
	return ok, err
}

func (s *Store) count(sql string, args ...any) (int64, error) {
	var n int64
	_, err := s.w.one(sql, func(st *sq.Stmt) error { n = st.ColumnInt64(0); return nil }, args...)
	return n, err
}

func (s *Store) journalWAL() (string, error) {
	var mode string
	_, err := s.w.one("PRAGMA journal_mode=WAL", func(st *sq.Stmt) error { mode = st.ColumnText(0); return nil })
	return mode, err
}

// tables are the tables of schema version 2 (F-04b 3.5), checked before migrateV3 adds
// version 3's wifi_sample; the names come from here only, never
// from input (F-04b 3.3 point 8).
var tables = []string{
	"kv", "target", "ping_sample", "ping_minute", "speedtest", "port_check", "event", "outage",
	"iface_stat", "alert", "own_action", "network_state", "speedtest_correction",
	"time_zone_history", "schema_history",
}
