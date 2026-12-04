package sqlite

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"nmb/internal/store"
	"nmb/internal/store/header"
)

// Open opens the live database in mode live or verify, or the persistent copy in mode readonly
// (F-04b 3.14 lifecycle; brief 2.8, 2.16). Mode live runs the boot order of F-04b 3.9 steps
// 1-4 with PersistDir: stale temporary copy removed, a bad live file refused and kept, a missing
// one restored from the persistent copy, else an empty seeded file. The migration of a Python
// file (step 4's first branch) and the bridge decision (step 0) are C-02c's.
func Open(o Options) (*Store, error) {
	if o.Clock == nil || o.Dir == "" || o.Profile.Name == "" {
		return nil, store.Invalid("options")
	}
	switch o.Mode {
	case ModeReadonly:
		return openReadonly(o)
	case ModeVerify:
		if err := verifyPaths(o); err != nil {
			return nil, err
		}
	case ModeLive:
	default:
		return nil, store.Invalid("mode")
	}
	dir, err := lockDir(o.Dir)
	if err != nil {
		return nil, err
	}
	s := newStore(o, dir)
	if err := s.openAll(o); err != nil {
		if s.pdir != nil {
			_ = s.pdir.Close()
		}
		_ = dir.Close()
		return nil, err
	}
	return s, nil
}

func newStore(o Options, dir *os.File) *Store {
	return &Store{clk: o.Clock, dir: dir, path: filepath.Join(o.Dir, LiveName), prof: o.Profile,
		done: make(chan struct{}), mode: o.Mode, roll: newRollupState(), prune: newPruneState(),
		snapMu: make(chan struct{}, 1)}
}

func (s *Store) openAll(o Options) error {
	if o.PersistDir != "" && o.Mode == ModeLive {
		p, err := openDirChecked(o.PersistDir)
		if err != nil {
			return err
		}
		s.pdir = p
	}
	if err := s.bootOrder(o); err != nil {
		return err
	}
	if err := s.openFiles(o); err != nil {
		return err
	}
	s.reqs = make(chan *wreq, WriterQueue)
	s.writerDone = make(chan struct{})
	go s.run()
	s.life.runNotRAM = !runIsRAM(s.dir)
	ctx := context.Background()
	for _, r := range s.life.refused {
		s.event("db_refused", "crit", map[string]any{"file": r.File, "reason": r.Reason, "renamed_to": r.Name})
	}
	if c := s.life.restoreFailed; c != "" {
		s.event("db_refused", "crit", map[string]any{"file": "persistent", "reason": c})
	}
	s.moveRefusedOut()
	if err := s.loadRollup(ctx, o.Clock.Wall()); err != nil {
		return s.abort(err)
	}
	if err := s.loadNewest(ctx); err != nil {
		return s.abort(err)
	}
	s.own = o.Owner
	s.startMaint(o.Synced)
	return nil
}

// abort stops a store whose start failed after the writer began.
func (s *Store) abort(err error) error {
	s.mu.Lock()
	s.closed = true
	close(s.reqs)
	close(s.done)
	s.mu.Unlock()
	<-s.writerDone
	s.closeConns()
	return store.Refused("io_error", err)
}

// runIsRAM: RUN should be tmpfs or ramfs (REQ-RE-0103); the store only reports it.
func runIsRAM(dir *os.File) bool {
	var st unix.Statfs_t
	if unix.Fstatfs(int(dir.Fd()), &st) != nil { // #nosec G115 -- a descriptor fits an int
		return false
	}
	t := uint32(st.Type) // #nosec G115 -- f_type is a 32-bit magic on every architecture
	return t == uint32(unix.TMPFS_MAGIC) || t == uint32(unix.RAMFS_MAGIC)
}

// lockDir checks the folder (a real directory, no group or other access, brief 2.1) and holds
// an exclusive lock on it for the life of the store, so a second store on it is refused.
func lockDir(dir string) (*os.File, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, store.Refused("io_error", err)
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return nil, store.Refused("io_error", fmt.Errorf("folder mode %v", fi.Mode()))
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- the RUN/db folder of Layout(), no link followed, mode checked
	if err != nil {
		return nil, store.Refused("io_error", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, store.Refused("locked_by_other", err)
	}
	return f, nil
}

func (s *Store) openFiles(o Options) error {
	fresh, err := checkExisting(s.path)
	if err != nil {
		return err
	}
	if fresh {
		if err := s.prepareFresh(o); err != nil {
			return err
		}
	}
	wc, err := openConn(s.path, kindWriter, o.Profile)
	if err != nil {
		return store.Refused("io_error", err)
	}
	s.w = newStmts(wc)
	if err := s.prepareFile(fresh, o); err != nil {
		s.w.close()
		_ = wc.Close()
		return err
	}
	if err := s.openReaders(); err != nil {
		return err
	}
	// SQLite may make the WAL again when it changes the journal mode; the folder is 0700, so
	// the mode is set once every file exists.
	if err := s.restrictModes(); err != nil {
		s.closeConns()
		return err
	}
	return nil
}

// checkExisting refuses a link or a non-regular file at the live path and checks the header
// of an existing file; fresh is true when there is no file (or an empty one) to keep.
func checkExisting(path string) (fresh bool, err error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, store.Refused("io_error", err)
	}
	if !fi.Mode().IsRegular() || linkCount(fi) != 1 {
		return false, store.Refused("io_error", fmt.Errorf("not a plain file: %v", fi.Mode()))
	}
	if fi.Size() == 0 {
		return true, nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0) // #nosec G304 -- live.db in the store's own folder, no link followed, header read only
	if err != nil {
		return false, store.Refused("io_error", err)
	}
	defer f.Close()
	b, err := header.Read(f)
	if err == nil {
		_, err = header.CheckNative(b)
	}
	var re *header.RefusedError
	if errors.As(err, &re) && re.Reason == header.ReasonOlder {
		return false, nil // repaired from schema_history in prepareFile (F-04b 3.1)
	}
	if errors.As(err, &re) {
		return false, store.Refused(re.Reason, err)
	}
	if err != nil {
		return false, store.Refused("io_error", err)
	}
	return false, nil
}

// prepareFresh moves side files away when there is no main file or an empty one (they belong
// to no database the store keeps; nothing is deleted, brief 2.1) and creates the files with
// their mode.
func (s *Store) prepareFresh(o Options) error {
	if err := moveOrphans(s.path, o.Clock.Wall()); err != nil {
		return err
	}
	return precreate(s.path)
}

func linkCount(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink)
	}
	return 0
}

// restrictModes sets 0640 on the database and its side files (brief 2.1; T-SEC-4): the store
// never relies on the mode another process left.
func (s *Store) restrictModes() error {
	for _, suf := range []string{"", "-wal", "-shm"} {
		p := s.path + suf
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !fi.Mode().IsRegular() || linkCount(fi) != 1 {
			return store.Refused("io_error", fmt.Errorf("%s: not a plain file with one link", filepath.Base(p)))
		}
		if err := chmodNoFollow(p); err != nil {
			return store.Refused("io_error", err)
		}
	}
	return nil
}

func (s *Store) openReaders() error {
	s.pool = make(chan *reader, ReadPoolSize)
	for range ReadPoolSize {
		c, err := openConn(s.path, kindReader, s.prof)
		if err != nil {
			s.closeConns()
			return store.Refused("io_error", err)
		}
		r := &reader{s: newStmts(c)}
		s.readers = append(s.readers, r)
		s.pool <- r
	}
	return nil
}

func (s *Store) closeConns() {
	for _, r := range s.readers {
		c := r.s.c
		r.s.close()
		_ = c.Close()
	}
	s.readers = nil
	if s.w != nil {
		c := s.w.c
		s.w.close()
		_ = c.Close()
	}
}

// chmodNoFollow sets 0640 through a descriptor (fchmod; no path call, no link followed).
func chmodNoFollow(p string) error {
	f, err := os.OpenFile(p, os.O_RDONLY|noFollow, 0) // #nosec G304 -- the store's own file in its folder
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(fileMode) // #nosec G302 -- 0640 is the contract's mode of the database files (F-04b 7)
}
