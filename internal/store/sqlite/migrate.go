package sqlite

import (
	"fmt"

	"nmb/internal/store"
)

// step is one additive schema version: the DDL that brings version to-1 to version to.
type step struct {
	to  int64
	ddl string
}

// steps are the native versions after 2, in order (3: brief N-07a, 4: package GAPS-LAST).
func steps() []step { return []step{{3, wifiSampleDDL}, {4, ooniMeasurementDDL}} }

// migrate brings a native file of version 2 or later to SchemaVersion in one transaction: each
// step's tables and its schema_history row. It is idempotent: a file that has them (or that an
// older build set back to an older user_version) gets nothing twice. A file without a native
// history row is left to checkOld, which refuses it.
func (s *Store) migrate(uv int64, version store.Opt[string]) error {
	if uv == SchemaVersion {
		return nil
	}
	native, err := s.count("SELECT count(*) FROM schema_history WHERE to_version BETWEEN 2 AND ?", int64(SchemaVersion))
	if err != nil || native == 0 {
		return nil
	}
	if err := s.w.c.Exec("BEGIN IMMEDIATE"); err != nil {
		return store.Refused("io_error", err)
	}
	for _, st := range steps() {
		if err := s.applyStep(st, version); err != nil {
			_ = s.w.c.Exec("ROLLBACK")
			return store.Refused("migration_failed", fmt.Errorf("version %d: %w", st.to, err))
		}
	}
	if err := s.w.c.Exec("COMMIT"); err != nil {
		return store.Refused("migration_failed", err)
	}
	return nil
}

func (s *Store) applyStep(st step, version store.Opt[string]) error {
	done, err := s.count("SELECT count(*) FROM schema_history WHERE to_version = ?", st.to)
	if err != nil {
		return err
	}
	if err := s.w.c.Exec(st.ddl); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	_, err = s.w.exec("INSERT INTO schema_history(ts, from_version, to_version, from_app, nmb_version, detail) "+
		"VALUES(?, ?, ?, 'native', ?, NULL)", store.MS(s.clk.Wall()), st.to-1, st.to, version.Arg())
	return err
}
