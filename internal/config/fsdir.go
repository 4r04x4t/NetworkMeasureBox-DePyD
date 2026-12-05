package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
)

// The two folder operations statefile does not offer: the lock file that Python's saver takes
// too (created when missing, F-04b 3.15 point 11; brief 3.2) and the listing of the kept
// versions. Both work on a folder descriptor opened with O_DIRECTORY|O_NOFOLLOW and checked with
// fstat; every name is one component below it, never a path (C01-R06).

const (
	dirFlags  = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	lockFlags = syscall.O_RDWR | syscall.O_CREAT | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK |
		syscall.O_NOCTTY
	othersWrite = 0o002
)

// errLockBusy: another writer holds the lock.
var errLockBusy = errors.New("config: lock held by another writer")

// folder is a checked folder descriptor.
type folder struct{ fd int }

// openFolder opens path (from the path table) and checks it: a folder of owner, not writable
// by others.
func openFolder(path string, owner uint32) (*folder, error) {
	fd, err := syscall.Open(path, dirFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("config: open folder: %w", err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("config: fstat folder: %w", err)
	}
	if st.Uid != owner || st.Mode&othersWrite != 0 {
		_ = syscall.Close(fd)
		return nil, errors.New("config: folder of another owner or writable by others")
	}
	return &folder{fd: fd}, nil
}

func (f *folder) close() error { return syscall.Close(f.fd) }

// lockFile is the open lock file of nmb.conf.
type lockFile struct{ fd int }

// openLock opens or creates name with mode (0660 or 0640 by the state, brief 3.2), never
// following a link; the file must be regular, have one link and an owner in owners. A lock file
// of self (the store's user) gets mode by fchmod.
func (f *folder) openLock(name string, mode, self uint32, owners []uint32) (*lockFile, error) {
	fd, err := syscall.Openat(f.fd, name, lockFlags, mode)
	if err != nil {
		return nil, fmt.Errorf("config: open lock: %w", err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("config: fstat lock: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || !slices.Contains(owners, st.Uid) {
		_ = syscall.Close(fd)
		return nil, errors.New("config: lock file is not a regular file of the expected owner")
	}
	if st.Uid == self && st.Mode&0o777 != mode {
		if err := syscall.Fchmod(fd, mode); err != nil {
			_ = syscall.Close(fd)
			return nil, fmt.Errorf("config: fchmod lock: %w", err)
		}
	}
	return &lockFile{fd: fd}, nil
}

// tryLock takes flock(LOCK_EX|LOCK_NB); errLockBusy when another holds it.
func (l *lockFile) tryLock() error {
	err := syscall.Flock(l.fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errLockBusy
	}
	return err
}

// lockWait takes flock(LOCK_EX), blocking until it is granted (an interrupted call is repeated).
func (l *lockFile) lockWait() error {
	for {
		err := syscall.Flock(l.fd, syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// release unlocks and closes.
func (l *lockFile) release() {
	_ = syscall.Flock(l.fd, syscall.LOCK_UN)
	_ = syscall.Close(l.fd)
}

// names lists the entries of the folder.
func (f *folder) names() ([]string, error) {
	fd, err := syscall.Openat(f.fd, ".", dirFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("config: list folder: %w", err)
	}
	dir := os.NewFile(uintptr(fd), "versions") // #nosec G115 -- a descriptor fits uintptr
	defer func() { _ = dir.Close() }()
	return dir.Readdirnames(-1)
}
