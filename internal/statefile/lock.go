package statefile

import (
	"errors"
	"sync"
	"syscall"
)

// lockOpenFlags open a lock file without the right to change it, never creating it, never
// following a link and never waiting for a FIFO's writer.
const lockOpenFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_NOCTTY | syscall.O_CLOEXEC

// LockFile is an existing lock file held open for flock only: Python's measurement lock
// /run/nmb/speedtest.lock, which the native runner and the root action bridge-switch take in a
// mixed state (F-04c 3.9.1 exception (2), F-04b 3.15 point 11). The folder is the checked
// descriptor of Python's folder (its DirRule names Python's nmb as the owner); the file is opened
// O_RDONLY|O_NOFOLLOW|O_NONBLOCK, checked with fstat as a regular file with one link and the
// expected owner, never created and never read, and nothing in it is trusted (T-FILE-1).
type LockFile struct {
	d    *Dir
	name string
	fd   int

	mu     sync.Mutex
	closed bool
}

// OpenLock opens the existing lock file name, which owner must own. A missing file is
// ReasonMissing and is not created (Python's runner or bridge-switch's tmpfiles.d line makes it);
// a link, a FIFO, a folder or a file with two links is ReasonNotRegular; another owner is
// ReasonWrongOwner.
func (d *Dir) OpenLock(name string, owner uint32) (*LockFile, error) {
	var l *LockFile
	err := d.use("lock_file", name, func(dirfd int) error {
		fd, err := d.ops.Openat(dirfd, name, lockOpenFlags, 0)
		if err != nil {
			return &Error{Op: "lock_file", File: d.file(name), Reason: openReason(err), Err: err}
		}
		if reason, err := d.checkLockFile(fd, owner); reason != "" {
			_ = d.ops.Close(fd)
			return &Error{Op: "lock_file", File: d.file(name), Reason: reason, Err: err}
		}
		l = &LockFile{d: d, name: name, fd: fd}
		return nil
	})
	return l, err
}

// checkLockFile is the fstat check of an opened lock file: regular, one link, owner. Its size
// says nothing, since it is never read.
func (d *Dir) checkLockFile(fd int, owner uint32) (Reason, error) {
	var st syscall.Stat_t
	if err := d.ops.Fstat(fd, &st); err != nil {
		return ReasonIO, err
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG, uint64(st.Nlink) != 1:
		return ReasonNotRegular, nil
	case st.Uid != owner:
		return ReasonWrongOwner, nil
	}
	return "", nil
}

// TryLock takes the exclusive lock without waiting (flock LOCK_EX|LOCK_NB, the lock Python's
// runner takes); a lock another process holds is ReasonBusy. The caller decides how long it
// tries again, on its Clock.
func (l *LockFile) TryLock() error { return l.flock("lock", lockExclusive) }

// Unlock gives the lock back.
func (l *LockFile) Unlock() error { return l.flock("unlock", syscall.LOCK_UN) }

func (l *LockFile) flock(op string, how int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	file := l.d.file(l.name)
	if l.closed {
		return &Error{Op: op, File: file, Reason: ReasonClosed}
	}
	if err := l.d.ops.Flock(l.fd, how); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return &Error{Op: op, File: file, Reason: ReasonBusy, Err: err}
		}
		return &Error{Op: op, File: file, Reason: ReasonIO, Err: err}
	}
	return nil
}

// Close closes the descriptor once, which also gives the lock back.
func (l *LockFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	return l.d.ops.Close(l.fd)
}
