package sqlite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	sq "github.com/ncruces/go-sqlite3"
	"golang.org/x/sys/unix"

	"nmb/internal/store"
	"nmb/internal/store/header"
)

// RefusedFile is one file the open order moved aside (brief 2.1, 2.13 `refused`).
type RefusedFile struct {
	File   string // db_file: live or persistent
	Name   string // the name it now has
	Reason string // db_error code
}

// lifeState is what the open order and the snapshots found, for Health() (brief 2.13).
type lifeState struct {
	mu             sync.Mutex
	refused        []RefusedFile
	replaced       []string
	restoreFailed  string // db_error code of a valid persistent file whose copy failed
	replacePending bool   // the first snapshot moves the persistent file aside first
	refusedInRAM   bool
	refusedBytes   int64
	snapLastOK     time.Time
	snapLastTry    time.Time
	snapResult     string // "ok" or a db_error code
	snapPersist    int64
	snapRestarts   int
	runNotRAM      bool
}

func (l *lifeState) addRefused(r RefusedFile) {
	l.mu.Lock()
	l.refused = append(l.refused, r)
	l.mu.Unlock()
}

// openDirChecked opens a folder of Layout() without following a link, checks it is a real
// directory with no group or other access (brief 2.1) and returns its handle.
func openDirChecked(dir string) (*os.File, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, store.Refused("io_error", err)
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return nil, store.Refused("io_error", fmt.Errorf("folder mode %v", fi.Mode()))
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- a folder of Layout(), no link followed, mode checked
	if err != nil {
		return nil, store.Refused("io_error", err)
	}
	return f, nil
}

// bootOrder runs F-04b 3.9 "Boot" steps 1-3 before the writer opens the live file (brief 2.8):
// stale temporary copy removed, an existing live file checked and refused when bad, a missing
// one restored from the persistent copy. It never deletes a database file.
func (s *Store) bootOrder(o Options) error {
	if s.pdir != nil {
		if err := removeStaleTmp(s.pdir.Name()); err != nil {
			return err
		}
	}
	now := o.Clock.Wall()
	if err := s.checkLive(o, now); err != nil {
		return err
	}
	if _, err := os.Lstat(s.path); err == nil || s.pdir == nil {
		return nil
	}
	if err := moveOrphans(s.path, now); err != nil {
		return err
	}
	return s.restore(o, now)
}

// checkLive is step 2: header, then a read-only quick_check with its WAL; a bad, foreign or
// newer file is renamed live.db.refused.<UTC> with its side files.
func (s *Store) checkLive(o Options, now time.Time) error {
	fi, err := os.Lstat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return store.Refused("io_error", err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() || linkCount(fi) != 1 {
		return store.Refused("io_error", fmt.Errorf("live.db is not a plain file: %v", fi.Mode())) // T-SEC-3: never renamed or followed
	}
	if fi.Size() == 0 {
		return nil
	}
	reason := checkFile(s.path, o.Profile, true)
	if reason == "" {
		return nil
	}
	name, err := refuseSet(s.path, ".refused.", now)
	if err != nil {
		return err
	}
	s.life.addRefused(RefusedFile{File: "live", Name: filepath.Base(name), Reason: reason})
	return nil
}

// checkFile gives "" for a native file of a known version whose quick_check passes, else the
// db_error code. older=true accepts an older native version (repaired by checkOld).
func checkFile(path string, p Profile, older bool) string {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0) // #nosec G304 -- a fixed name in the store's own folder, no link followed
	if err != nil {
		return "io_error"
	}
	b, err := header.Read(f)
	_ = f.Close()
	if err == nil {
		_, err = header.CheckNative(b)
	}
	var re *header.RefusedError
	if errors.As(err, &re) && !(older && re.Reason == header.ReasonOlder) {
		return re.Reason
	} else if err != nil && !errors.As(err, &re) {
		return "io_error"
	}
	c, err := openConn(path, kindReader, p)
	if err != nil {
		return "check_failed"
	}
	defer c.Close()
	if ok, err := quickCheckConn(c); err != nil || !ok {
		return "check_failed"
	}
	return ""
}

func quickCheckConn(c *sq.Conn) (bool, error) {
	st, _, err := c.Prepare("PRAGMA quick_check")
	if err != nil {
		return false, err
	}
	defer st.Close()
	ok := st.Step() && st.ColumnText(0) == "ok"
	return ok, st.Err()
}

// restore is step 3: the persistent copy, checked, copied into RUN/db/live.db with the backup
// API. A bad persistent file is renamed nmb.db.refused.<UTC>; a valid one whose copy fails stays
// and is moved aside as nmb.db.replaced.<UTC> by the first snapshot (O-F04-222).
func (s *Store) restore(o Options, now time.Time) error {
	src := filepath.Join(s.pdir.Name(), PersistName)
	fi, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !fi.Mode().IsRegular() || linkCount(fi) != 1 {
		return store.Refused("io_error", fmt.Errorf("nmb.db is not a plain file: %v", err))
	}
	if reason := checkFile(src, o.Profile, true); reason != "" {
		name, err := refuseSet(src, ".refused.", now)
		if err != nil {
			return err
		}
		s.life.addRefused(RefusedFile{File: "persistent", Name: filepath.Base(name), Reason: reason})
		return nil
	}
	if err := copyInto(src, s.path, o.Profile); err != nil {
		removeOwnPartial(s.path)
		code := "io_error"
		if errors.Is(err, unix.ENOSPC) || errors.Is(err, sq.FULL) {
			code = "no_space"
		}
		s.life.mu.Lock()
		s.life.restoreFailed, s.life.replacePending = code, true
		s.life.mu.Unlock()
	}
	return nil
}

// copyInto copies the database at src into dst (created 0640 here, O_EXCL) through the backup
// API from a read-only connection; dst ends in journal mode DELETE until the writer sets WAL.
func copyInto(src, dst string, p Profile) error {
	if err := precreate(dst); err != nil {
		return err
	}
	c, err := openConn(src, kindReader, p)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Backup("main", dst) // a plain name in the 0700 folder; the file was made O_EXCL above
}

// removeOwnPartial removes a live file the failed restore itself created (it was never a
// database anyone used), with its side files.
func removeOwnPartial(path string) {
	for _, suf := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suf)
	}
}

// removeStaleTmp removes a stale nmb.db.tmp and its side files (a snapshot that crashed).
func removeStaleTmp(dir string) error {
	for _, suf := range []string{"", "-wal", "-shm", "-journal"} {
		p := filepath.Join(dir, TmpName+suf)
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return store.Refused("io_error", err)
		}
	}
	return nil
}

// refuseSet renames a main file with its side files under <name><infix><UTC>[-n] (brief 2.1,
// O-F04-220); nothing is deleted. It returns the new main name.
func refuseSet(path, infix string, now time.Time) (string, error) {
	dst, err := freeName(path + infix + now.UTC().Format(stampLayout))
	if err != nil {
		return "", err
	}
	if err := os.Rename(path, dst); err != nil {
		return "", store.Refused("io_error", err)
	}
	for _, suf := range sideSuffixes {
		if _, err := os.Lstat(path + suf); err == nil {
			if err := os.Rename(path+suf, dst+suf); err != nil {
				return "", store.Refused("io_error", err)
			}
		}
	}
	return dst, nil
}

// moveRefusedOut copies each refused live set from RUN/db to PERSIST/db byte for byte (O_EXCL,
// fsync, compared by size and SHA-256) and only then removes it from RUN (O-F04-224). Without
// room it stays and its bytes lower the cap.
func (s *Store) moveRefusedOut() {
	s.life.mu.Lock()
	defer s.life.mu.Unlock()
	for _, r := range s.life.refused {
		if r.File != "live" {
			continue
		}
		for _, suf := range append([]string{""}, sideSuffixes...) {
			s.moveRefusedFile(r.Name + suf)
		}
	}
}

// moveRefusedFile moves one refused file to the persistent folder; when it cannot, the file
// stays and is counted as kept in RAM. The caller holds s.life.mu.
func (s *Store) moveRefusedFile(name string) {
	src := filepath.Join(filepath.Dir(s.path), name)
	if _, err := os.Lstat(src); err != nil {
		return
	}
	if s.pdir == nil || copyVerified(src, filepath.Join(s.pdir.Name(), name)) != nil {
		if fi, err := os.Lstat(src); err == nil {
			s.life.refusedBytes += fi.Size()
		}
		s.life.refusedInRAM = true
		return
	}
	_ = os.Remove(src)
}
