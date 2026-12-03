package sqlite

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

func selInt(t *testing.T, c *sq.Conn, q string) int64 {
	t.Helper()
	v, err := strconv.ParseInt(queryText(t, c, q), 10, 64)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

// T-SPEC-1 (store half), F-04b 3.2 and 3.7: a new file has the header settings, the seed, the
// markers with 0, a db_id and its schema_history creation row.
func TestOpenNewFile(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	c := b.raw(t)
	for q, want := range map[string]int64{
		"application_id": AppID, "user_version": SchemaVersion, "page_size": PageSize, "auto_vacuum": 2,
	} {
		if got := queryInt(t, c, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	if m := queryText(t, c, "PRAGMA journal_mode"); m != "wal" {
		t.Errorf("journal_mode %q", m)
	}
	if n := selInt(t, c, "SELECT count(*) FROM target WHERE id BETWEEN 1 AND 4 AND created_ts IS NULL"); n != 4 {
		t.Errorf("seed targets %d", n)
	}
	for _, k := range markerKeys {
		if v := queryText(t, c, "SELECT v FROM kv WHERE k = '"+k+"'"); v != "0" {
			t.Errorf("marker %s = %q", k, v)
		}
	}
	id, err := s.DBID(t.Context())
	if err != nil || id != "abababababababababababababababab" {
		t.Errorf("db_id %q %v", id, err)
	}
	if v := queryText(t, c, "SELECT from_app || '/' || to_version || '/' || nmb_version || '/' || (from_version IS NULL) FROM schema_history"); v != "native/2/dev+0123456789ab/1" {
		t.Errorf("schema_history %q", v)
	}
}

// T-OPEN-1: every connection kind carries the settings of brief 2.2, read back.
func TestConnectionSettings(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	check := func(name string, c *sq.Conn, want map[string]int64) {
		for q, w := range want {
			if got := queryInt(t, c, q); got != w {
				t.Errorf("%s: %s = %d, want %d", name, q, got, w)
			}
		}
		for _, op := range []sq.DBConfig{sq.DBCONFIG_DEFENSIVE, sq.DBCONFIG_ENABLE_TRIGGER, sq.DBCONFIG_ENABLE_VIEW, sq.DBCONFIG_TRUSTED_SCHEMA} {
			got, err := c.Config(op)
			want := op == sq.DBCONFIG_DEFENSIVE
			if err != nil || got != want {
				t.Errorf("%s: db_config %d = %v (%v), want %v", name, op, got, err, want)
			}
		}
	}
	p := Profiles["standard"]
	check("writer", s.w.c, map[string]int64{"foreign_keys": 1, "trusted_schema": 0, "busy_timeout": 5000,
		"cache_size": -p.CacheKiB, "synchronous": 1, "wal_autocheckpoint": p.WALAutoCheckpoint,
		"journal_size_limit": p.JournalSizeLimit, "query_only": 0})
	for i, r := range s.readers {
		check("reader"+strconv.Itoa(i), r.s.c, map[string]int64{"foreign_keys": 1, "trusted_schema": 0,
			"busy_timeout": 5000, "cache_size": -ReaderCacheKiB, "query_only": 1})
	}
	t.Logf("mmap_size read back on the writer: %d (asked %d)", queryInt(t, s.w.c, "mmap_size"), p.MmapBytes)
}

// T-SEC-4: the files have no group-write or other access.
func TestFileModes(t *testing.T) {
	b := newBed(t)
	b.open(t)
	for _, n := range []string{"live.db", "live.db-wal", "live.db-shm"} {
		fi, err := os.Lstat(filepath.Join(b.dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o640 {
			t.Errorf("%s mode %v", n, fi.Mode())
		}
	}
}

// T-SNAP-8 (restart half): every committed row is there after Close and Open.
func TestReopenKeepsRows(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	id, err := s.AddEvent(t.Context(), store.Event{TS: t0, Severity: "info", Source: "db", Kind: "db_migrated"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddEvent(t.Context(), store.Event{TS: t0, Severity: "info", Source: "db", Kind: "x"}); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("write after Close: %v", err)
	}
	s2 := b.open(t)
	rows, err := s2.EventsSince(t.Context(), 0, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("after reopen: %v %v", rows, err)
	}
	if n, _ := s2.DBID(t.Context()); n != "abababababababababababababababab" {
		t.Errorf("db_id changed: %q", n)
	}
}

// One store per folder: a second Open is refused with locked_by_other.
func TestSecondOpenRefused(t *testing.T) {
	b := newBed(t)
	b.open(t)
	_, err := Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "locked_by_other")
}

// T-SEC-3: a symbolic link or a hard link at live.db is refused; the folder must be private.
func TestLinksRefused(t *testing.T) {
	b := newBed(t)
	other := filepath.Join(filepath.Dir(b.dir), "other.db")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(b.dir, LiveName)
	if err := os.Symlink(other, live); err != nil {
		t.Fatal(err)
	}
	_, err := Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "io_error")
	_ = os.Remove(live)
	if err := os.Link(other, live); err != nil {
		t.Fatal(err)
	}
	_, err = Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "io_error")
	_ = os.Remove(live)
	if err := os.Chmod(b.dir, 0o755); err != nil { // #nosec G302 -- the refused folder mode under test
		t.Fatal(err)
	}
	_, err = Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "io_error")
}

// A Python file (application_id 0), a newer native file and a file that is not SQLite are
// refused with their codes and left byte-identical (F-04b 3.10; the migration is C-02c's).
func TestForeignFilesRefused(t *testing.T) {
	for name, mk := range map[string]func(c *sq.Conn) error{
		"python": func(c *sq.Conn) error {
			return c.Exec("CREATE TABLE kv(k TEXT PRIMARY KEY, v TEXT NOT NULL, ts INTEGER NOT NULL) WITHOUT ROWID")
		},
		"newer": func(c *sq.Conn) error {
			return c.Exec("PRAGMA application_id=" + strconv.Itoa(AppID) + "; PRAGMA user_version=3; CREATE TABLE x(a)")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBed(t)
			c, err := sq.Open(filepath.Join(b.dir, LiveName))
			if err != nil {
				t.Fatal(err)
			}
			if err := mk(c); err != nil {
				t.Fatal(err)
			}
			_ = c.Close()
			before, _ := os.ReadFile(filepath.Join(b.dir, LiveName))
			_, err = Open(b.opts())
			want := map[string]string{"python": "foreign_file", "newer": "newer_version"}[name]
			mustErrCode(t, err, store.ErrRefused, want)
			after, _ := os.ReadFile(filepath.Join(b.dir, LiveName))
			if !bytes.Equal(before, after) {
				t.Error("refused file changed")
			}
		})
	}
	b := newBed(t)
	if err := os.WriteFile(filepath.Join(b.dir, LiveName), bytes.Repeat([]byte("x"), 200), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "foreign_file")
}

// F-04b 3.1: Python's init() sets user_version 1 on a native file it restored; the store
// repairs it from schema_history. Without the history row the file is refused.
func TestPythonTouchedNativeFileRepaired(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	_ = s.Close()
	c := b.raw(t)
	if err := c.Exec("PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	s = b.open(t)
	if v := queryInt(t, s.w.c, "user_version"); v != SchemaVersion {
		t.Fatalf("user_version %d", v)
	}
	_ = s.Close()
	if err := c.Exec("PRAGMA user_version=1; DELETE FROM schema_history"); err != nil {
		t.Fatal(err)
	}
	_, err := Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "native_without_history")
}

// T-SPEC-2: the embedded DDL equals spec/db/schema.sql byte for byte.
func TestSchemaCopyEqualsSpec(t *testing.T) {
	spec, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "db", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if string(spec) != schemaSQL {
		t.Fatal("internal/store/sqlite/schema.sql differs from spec/db/schema.sql: copy it")
	}
}
