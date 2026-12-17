//go:build !router

package fulld

import (
	"context"
	"path/filepath"
	"strconv"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/web/api/boxinfo"
	"nmb/internal/web/api/storage"
	"nmb/internal/web/server"
)

// storageArea registers the storage page's routes (package HEAL-STORE): the state folder's
// disk, the size of the daemon's two stores, the stored [storage] keys and the cleanup now of
// the history database. Nothing outside StateRoot is read or deleted.
func (p Places) storageArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		d := storage.Deps{
			Disk:     func() *boxinfo.Disk { return boxinfo.DiskOf(p.StateRoot) },
			Stores:   p.storeSizes,
			Settings: func() storage.Settings { return storageSettings(boxConf{p}.stored()) },
			Clock:    clk, Audit: gp.Audit,
		}
		if st := historyOf(gp); st != nil {
			d.Cleanup = func(ctx context.Context) (storage.Cleaned, error) {
				synced := syncedNow()
				res, err := st.CleanupNow(ctx, clk.Wall(), synced)
				return storage.Cleaned{Deleted: res, Synced: synced}, err
			}
			d.Purge = func(ctx context.Context, days int) (storage.Cleaned, error) {
				synced := syncedNow()
				res, err := st.Purge(ctx, clk.Wall(), synced, days)
				return storage.Cleaned{Deleted: res, Synced: synced}, err
			}
		}
		a, err := storage.New(d)
		if err != nil {
			return err
		}
		if err := a.Register(srv); err != nil {
			return err
		}
		go p.runGuard(clk, historyOf(gp), gp.Warn) // package GAPS-4: the automatic guard, for the daemon's life
		return nil
	}
}

// storeSizes are the daemon's stores under StateRoot: the history database's persistent copy
// and the state folder (speed results, settings, request files).
func (p Places) storeSizes() []storage.Store {
	return []storage.Store{
		{Name: "history", Bytes: boxinfo.FolderSize(filepath.Join(p.StateRoot, historyFolder))},
		{Name: "state", Bytes: boxinfo.FolderSize(filepath.Join(p.StateRoot, folderName))},
	}
}

// storageSettings are the [storage] keys of the box settings file; a key not set or not a
// number in range is absent (the spec's value holds, as in boxConf.retention).
func storageSettings(m map[string]string) storage.Settings {
	var s storage.Settings
	if n, err := strconv.ParseInt(m["storage.keep_days"], 10, 64); err == nil && n >= 1 && n <= 3650 {
		s.KeepDays = &n
	}
	if n, err := strconv.ParseInt(m["storage.min_free_mb"], 10, 64); err == nil && n >= 0 && n <= 100000 {
		s.MinFreeMB = &n
	}
	if v, ok := m["storage.auto_cleanup"]; ok && (v == "true" || v == "false") {
		b := v == "true"
		s.AutoCleanup = &b
	}
	return s
}
