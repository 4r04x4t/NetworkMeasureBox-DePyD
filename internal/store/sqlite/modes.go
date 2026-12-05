package sqlite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"nmb/internal/store"
)

// verifyPaths refuses mode verify on the box's own folders (brief 2.16): the device and inode
// of RUN/db and PERSIST/db are compared with LiveLayout's before anything is opened.
func verifyPaths(o Options) error {
	if o.LiveLayout[0] == "" && o.LiveLayout[1] == "" {
		return store.Invalid("live_layout")
	}
	for _, mine := range []string{o.Dir, o.PersistDir} {
		for _, live := range o.LiveLayout {
			if mine != "" && live != "" && sameDir(mine, live) {
				return store.Refused("verify_live_path", fmt.Errorf("%s is the box's own folder", mine))
			}
		}
	}
	return nil
}

func sameDir(a, b string) bool {
	var x, y unix.Stat_t
	if unix.Stat(a, &x) != nil || unix.Stat(b, &y) != nil {
		return false
	}
	return x.Dev == y.Dev && x.Ino == y.Ino
}

// openReadonly opens only the persistent copy, read-only, while the store is stopped (brief
// 2.16): a shared lock on the RUN/db folder, refused with store_running while the store holds
// it; it never opens live.db, never creates a file, and every write call is refused.
func openReadonly(o Options) (*Store, error) {
	if o.PersistDir == "" {
		return nil, store.Invalid("persist_dir")
	}
	dir, err := openDirChecked(o.Dir)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil { // #nosec G115 -- a descriptor fits an int
		_ = dir.Close()
		return nil, store.Unavailable("store_running", err)
	}
	src := filepath.Join(o.PersistDir, PersistName)
	fi, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		_ = dir.Close()
		return nil, store.Unavailable("io_error", err)
	}
	if err != nil || !fi.Mode().IsRegular() {
		_ = dir.Close()
		return nil, store.Refused("io_error", fmt.Errorf("persistent file: %v", err))
	}
	s := &Store{clk: o.Clock, dir: dir, path: src, prof: o.Profile, done: make(chan struct{}),
		mode: ModeReadonly, readOnly: true, roll: newRollupState(), prune: newPruneState(),
		snapMu: make(chan struct{}, 1)}
	if err := s.openReaders(); err != nil {
		_ = dir.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) closeReadonly() error {
	s.mu.Lock()
	s.closed = true
	close(s.done)
	s.mu.Unlock()
	for range s.readers {
		r := <-s.pool
		c := r.s.c
		r.s.close()
		_ = c.Close()
	}
	return s.dir.Close()
}
