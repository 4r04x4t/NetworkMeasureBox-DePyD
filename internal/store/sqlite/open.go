package sqlite

import (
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

// Open opens or creates RUN/db/live.db in mode live (F-04b 3.14 lifecycle). A file that is not
// a native database of this schema is refused with its code and left as it is; the migration
// of a Python file and the open order with the persistent copy are C-02c's and C-02b's.
func Open(o Options) (*Store, error) {
	if o.Clock == nil || o.Dir == "" || o.Profile.Name == "" {
		return nil, store.Invalid("options")
	}
	dir, err := lockDir(o.Dir)
	if err != nil {
		return nil, err
	}
	s := &Store{clk: o.Clock, dir: dir, path: filepath.Join(o.Dir, LiveName), prof: o.Profile, done: make(chan struct{})}
	if err := s.openFiles(o); err != nil {
		_ = dir.Close()
		return nil, err
	}
	s.reqs = make(chan *wreq, WriterQueue)
	s.writerDone = make(chan struct{})
	go s.run()
	return s, nil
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
		if err := os.Chmod(p, fileMode); err != nil { // #nosec G302 -- 0640 is the contract's mode of the database files (F-04b 7)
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
