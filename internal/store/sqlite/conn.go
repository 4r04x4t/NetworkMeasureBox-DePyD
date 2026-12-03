package sqlite

import (
	"fmt"
	"os"
	"strconv"

	sq "github.com/ncruces/go-sqlite3"
)

// connKind tells the writer, a pooled reader and a connection to a file from outside apart.
type connKind int

const (
	kindWriter connKind = iota
	kindReader
	kindCopy // a copy being written alone (snapshot, export): FULL sync, mmap off
)

// dbConfigs are set on every connection the store opens (brief 2.2; O-F04-209): defensive mode
// on, triggers, views and a trusted schema off.
type dbConfig struct {
	op sq.DBConfig
	on bool
}

func dbConfigs() []dbConfig {
	return []dbConfig{
		{sq.DBCONFIG_DEFENSIVE, true},
		{sq.DBCONFIG_ENABLE_TRIGGER, false},
		{sq.DBCONFIG_ENABLE_VIEW, false},
		{sq.DBCONFIG_TRUSTED_SCHEMA, false},
	}
}

// openConn opens path with the fixed settings of its kind. Pragma text is built from constants
// and integers only (F-04b 7). The driver's file opens use O_NOFOLLOW.
func openConn(path string, kind connKind, p Profile) (*sq.Conn, error) {
	flags := sq.OPEN_READWRITE | sq.OPEN_CREATE | sq.OPEN_NOFOLLOW
	if kind == kindReader {
		flags = sq.OPEN_READONLY | sq.OPEN_NOFOLLOW
	}
	c, err := sq.OpenFlags(path, flags)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	if err := configure(c, kind, p); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func configure(c *sq.Conn, kind connKind, p Profile) error {
	for _, d := range dbConfigs() {
		got, err := c.Config(d.op, d.on)
		if err != nil || got != d.on {
			return fmt.Errorf("db_config %d: %v", d.op, err)
		}
	}
	if err := c.BusyTimeout(BusyTimeout); err != nil {
		return fmt.Errorf("busy_timeout: %w", err)
	}
	for _, s := range pragmas(kind, p) {
		if err := c.Exec(s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

func pragmas(kind connKind, p Profile) []string {
	cache := p.CacheKiB
	if kind == kindReader {
		cache = ReaderCacheKiB
	}
	temp := "FILE"
	if p.TempStoreMemory {
		temp = "MEMORY"
	}
	out := []string{
		"PRAGMA foreign_keys=ON",
		"PRAGMA trusted_schema=OFF",
		"PRAGMA cache_size=-" + strconv.FormatInt(cache, 10),
		"PRAGMA mmap_size=" + strconv.FormatInt(p.MmapBytes, 10),
		"PRAGMA temp_store=" + temp,
	}
	if kind == kindReader {
		return append(out, "PRAGMA query_only=ON")
	}
	if kind == kindCopy {
		out[3] = "PRAGMA mmap_size=0"
		return append(out, "PRAGMA synchronous=FULL", "PRAGMA cell_size_check=ON")
	}
	return append(out,
		"PRAGMA synchronous=NORMAL",
		"PRAGMA wal_autocheckpoint="+strconv.FormatInt(p.WALAutoCheckpoint, 10),
		"PRAGMA journal_size_limit="+strconv.FormatInt(p.JournalSizeLimit, 10),
	)
}

// pragmaInt reads one integer pragma.
func pragmaInt(c *sq.Conn, name string) (int64, error) {
	st, _, err := c.Prepare("PRAGMA " + name)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	if !st.Step() {
		if err := st.Err(); err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("pragma %s: no row", name)
	}
	return st.ColumnInt64(0), nil
}

// fileMode is the mode of the database files (F-04b 7; brief 2.1): 0640, never wider.
const fileMode os.FileMode = 0o640
