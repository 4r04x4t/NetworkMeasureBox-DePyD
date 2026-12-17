package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	sq "github.com/ncruces/go-sqlite3"
	"golang.org/x/sys/unix"

	"nmb/internal/store"
	"nmb/internal/store/header"
)

// errBusy ends an attempt whose backup SQLite restarted more than SnapshotMaxRestart times.
var errBusy = errors.New("backup restarted too often")

// Snapshot writes the persistent copy PERSIST/db/nmb.db now (brief 2.7): on request before an
// update, a reinstall or after a purge; it never waits for a measurement. One snapshot at a
// time: a second caller waits for the running one and then takes its own.
func (s *Store) Snapshot(ctx context.Context) error {
	if s.readOnly || s.mode == ModeVerify || s.pdir == nil {
		return store.Refused("readonly", nil)
	}
	if s.isClosed() {
		return store.Unavailable("closed", nil)
	}
	return s.snapshot(ctx)
}

func (s *Store) snapshot(ctx context.Context) error {
	select {
	case s.snapMu <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.snapMu }()
	now := s.clk.Wall()
	size, err := s.snapshotOnce(ctx)
	s.life.mu.Lock()
	s.life.snapLastTry = now
	if err == nil {
		s.life.snapLastOK, s.life.snapResult, s.life.snapPersist = now, "ok", size
	} else {
		s.life.snapResult = codeOf(err)
	}
	s.life.mu.Unlock()
	if err != nil {
		s.event("snapshot_failed", "crit", map[string]any{"reason": codeOf(err)})
	}
	return err
}

func codeOf(err error) string {
	var e *store.Error
	if errors.As(err, &e) && e.Code != "" {
		return e.Code
	}
	if errors.Is(err, errBusy) {
		return "busy"
	}
	if errors.Is(err, unix.ENOSPC) || errors.Is(err, sq.FULL) {
		return "no_space"
	}
	return "io_error"
}

// snapshotOnce is one attempt: source guard, free space, temporary file made O_EXCL, backup from
// a read-only connection, DELETE mode, quick_check, fsync, descriptor check, destination guard,
// rename, folder fsync. On any failure the old copy stays and nmb.db.tmp is removed.
func (s *Store) snapshotOnce(ctx context.Context) (int64, error) {
	if err := sourceGuard(s.path); err != nil {
		return 0, err
	}
	dir := s.pdir.Name()
	if err := removeStaleTmp(dir); err != nil {
		return 0, err
	}
	if err := s.spaceFor(); err != nil {
		return 0, err
	}
	tmp := filepath.Join(dir, TmpName)
	size, err := s.copyTo(ctx, tmp)
	if err != nil {
		_ = removeStaleTmp(dir)
		return 0, err
	}
	if err := s.publish(dir, tmp); err != nil {
		_ = removeStaleTmp(dir)
		return 0, err
	}
	return size, nil
}

// sourceGuard: the live file is native and of a version this build knows, else no snapshot
// starts (O-F04-221), so no path can put a foreign or newer file into PERSIST.
func sourceGuard(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0) // #nosec G304 -- live.db in the store's own folder
	if err != nil {
		return store.Refused("io_error", err)
	}
	defer f.Close()
	b, err := header.Read(f)
	if err == nil {
		_, err = header.CheckNative(b)
	}
	var re *header.RefusedError
	if errors.As(err, &re) {
		return store.Refused(re.Reason, err)
	}
	if err != nil {
		return store.Refused("io_error", err)
	}
	return nil
}

// spaceFor checks PERSIST holds the live content plus the live file's journal limit as margin.
func (s *Store) spaceFor() error {
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(s.pdir.Fd()), &st); err != nil { // #nosec G115 -- a descriptor fits an int; the folder handle, never its name
		return store.Refused("io_error", err)
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		return store.Refused("io_error", err)
	}
	need := uint64(fi.Size()) + uint64(s.prof.JournalSizeLimit) + CapMargin // #nosec G115 -- sizes are not negative
	if st.Bavail*uint64(st.Bsize) < need {                                  // #nosec G115 -- block size is positive
		return store.Refused("no_space", fmt.Errorf("need %d bytes", need))
	}
	return nil
}

// copyTo makes the file at tmp (O_EXCL|O_NOFOLLOW, 0640, descriptor kept), copies the live
// database into it with the backup API in steps of SnapshotStepPages from a read-only
// connection, sets DELETE mode, runs quick_check and fsyncs. The kept descriptor must still name
// the file afterwards (O-F04-225).
func (s *Store) copyTo(ctx context.Context, tmp string) (int64, error) {
	fd, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL|noFollow|syscall.O_CLOEXEC, fileMode) // #nosec G304 G302 -- fixed name in the store's 0700 folder; 0640 per F-04b 7
	if err != nil {
		return 0, store.Refused(codeOf(err), err)
	}
	defer fd.Close()
	if err := s.backupSteps(ctx, tmp); err != nil {
		return 0, err
	}
	if err := finishCopy(tmp, s.prof); err != nil {
		return 0, err
	}
	if err := fd.Sync(); err != nil {
		return 0, store.Refused(codeOf(err), err)
	}
	return sameFile(fd, tmp)
}

func (s *Store) borrowReader(ctx context.Context) (*reader, error) {
	select {
	case r := <-s.pool:
		return r, nil
	case <-s.done:
		return nil, store.Unavailable("closed", nil)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Store) backupSteps(ctx context.Context, tmp string) error {
	r, err := s.borrowReader(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = r.s.c.Exec("PRAGMA shrink_memory")
		s.pool <- r
	}()
	b, err := r.s.c.BackupInit("main", tmp)
	if err != nil {
		return store.Refused(codeOf(err), err)
	}
	restarts, prev := 0, -1
	for {
		done, err := b.Step(s.stepPages())
		if err != nil {
			_ = b.Close()
			return store.Refused(codeOf(err), err)
		}
		if done {
			break
		}
		rem := b.Remaining()
		if prev >= 0 && rem >= prev {
			restarts++
			if restarts > SnapshotMaxRestart {
				_ = b.Close()
				return store.Refused("busy", errBusy)
			}
		}
		prev = rem
		s.afterStep()
	}
	s.life.mu.Lock()
	s.life.snapRestarts = restarts
	s.life.mu.Unlock()
	if err := b.Close(); err != nil {
		return store.Refused(codeOf(err), err)
	}
	return nil
}

// finishCopy opens the copy alone: DELETE mode, FULL sync, quick_check.
func finishCopy(path string, p Profile) error {
	c, err := sq.OpenFlags(path, sq.OPEN_READWRITE|sq.OPEN_NOFOLLOW)
	if err != nil {
		return store.Refused("io_error", err)
	}
	defer c.Close()
	if err := configure(c, kindCopy, p); err != nil {
		return store.Refused(codeOf(err), err)
	}
	if err := c.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		return store.Refused(codeOf(err), err)
	}
	if ok, err := quickCheckConn(c); err != nil || !ok {
		return store.Refused("check_failed", err)
	}
	return nil
}

// sameFile: the name must still be a regular file with one link and the kept descriptor's
// device and inode, else the copy is discarded.
func sameFile(fd *os.File, path string) (int64, error) {
	var a, b unix.Stat_t
	if err := unix.Fstat(int(fd.Fd()), &a); err != nil { // #nosec G115 -- a descriptor fits an int
		return 0, store.Refused("io_error", err)
	}
	if err := unix.Fstatat(unix.AT_FDCWD, path, &b, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, store.Refused("io_error", err)
	}
	if b.Mode&unix.S_IFMT != unix.S_IFREG || b.Nlink != 1 || a.Dev != b.Dev || a.Ino != b.Ino {
		return 0, store.Refused("io_error", errors.New("temporary copy replaced"))
	}
	return b.Size, nil
}

// publish runs the destination guard (missing, or a native header read with O_NOFOLLOW), moves
// a valid file aside first when the restore of it failed (step 4's .replaced), renames the copy
// over nmb.db and fsyncs the folder.
func (s *Store) publish(dir, tmp string) error {
	dst := filepath.Join(dir, PersistName)
	s.life.mu.Lock()
	pending := s.life.replacePending
	s.life.mu.Unlock()
	if pending {
		if _, err := os.Lstat(dst); err == nil {
			name, err := refuseSet(dst, ".replaced.", s.clk.Wall())
			if err != nil {
				return err
			}
			s.life.mu.Lock()
			s.life.replaced = append(s.life.replaced, filepath.Base(name))
			s.life.mu.Unlock()
		}
		s.life.mu.Lock()
		s.life.replacePending = false
		s.life.mu.Unlock()
	}
	if err := destGuard(dst); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return store.Refused(codeOf(err), err)
	}
	return s.pdir.Sync()
}

// destGuard: what the rename replaces is missing or a native database (any known version).
func destGuard(dst string) error {
	f, err := os.OpenFile(dst, os.O_RDONLY|noFollow, 0) // #nosec G304 -- nmb.db in the store's own folder, no link followed
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return store.Refused("foreign_file", err)
	}
	defer f.Close()
	b, err := header.Read(f)
	if err != nil {
		return store.Refused("foreign_file", err)
	}
	in, err := header.Decode(b)
	if err != nil || in.AppID != header.AppIDNMB1 {
		return store.Refused("foreign_file", fmt.Errorf("persistent file is not native"))
	}
	if in.UserVersion > header.MaxKnownVersion {
		return store.Refused("newer_version", fmt.Errorf("persistent user_version %d", in.UserVersion))
	}
	return nil
}

// copyVerified copies src to a new dst (O_EXCL|O_NOFOLLOW), fsyncs it and compares size and
// SHA-256; on a mismatch the copy is removed and an error returned (O-F04-224).
func copyVerified(src, dst string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|noFollow, 0) // #nosec G304 -- a refused file in the store's own folder
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, fileMode) // #nosec G304 G302 -- generated name in PERSIST/db; 0640 per F-04b 7
	if err != nil {
		return err
	}
	h1, h2 := sha256.New(), sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h1), in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = hashFile(dst, h2)
	}
	if err == nil && !bytes.Equal(h1.Sum(nil), h2.Sum(nil)) {
		err = errors.New("copy differs")
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}

func hashFile(path string, h io.Writer) error {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0) // #nosec G304 -- the copy just written
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(h, f)
	return err
}

func (s *Store) stepPages() int {
	if s.stepPagesTest > 0 {
		return s.stepPagesTest
	}
	return SnapshotStepPages
}
