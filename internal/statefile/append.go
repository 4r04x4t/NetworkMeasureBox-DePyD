package statefile

import (
	"errors"
	"sync"
	"syscall"
)

// Appender appends whole lines to one file (F-04c 3.9.1 "Append": O_APPEND|O_NOFOLLOW, one
// write per line or per flush of whole lines, one writer). The file never grows past the rule's
// max_bytes: a write that would pass it is refused, and rotation is the writer's job. A write
// that the disk cuts short is taken back, so the file always ends with a whole line.
type Appender struct {
	d    *Dir
	name string
	fd   int
	max  int64

	mu     sync.Mutex
	size   int64
	closed bool
	broken bool // a torn line could not be taken back: no more writes through this writer
}

// OpenAppend opens name for appending, creating it with the rule's owner, mode and group when it
// is missing. An existing file must be regular, have one link, the rule's owner and at most
// max_bytes (fstat on the open descriptor: a hard link, a FIFO that has a reader, a file of
// another owner or an oversized file is refused, never written); its owner, mode and group are
// set to the rule's on the descriptor and checked. A file this call created and then refused is
// removed again; an existing file that is refused is left as it is.
func (d *Dir) OpenAppend(name string, r FileRule) (*Appender, error) {
	var a *Appender
	err := d.use("append", name, func(dirfd int) error {
		if err := r.checkWrite(); err != nil {
			return &Error{Op: "append", File: d.file(name), Reason: ReasonBadRule, Err: err}
		}
		fd, created, err := d.openForAppend(dirfd, name)
		if err != nil {
			return &Error{Op: "append", File: d.file(name), Reason: openReason(err), Err: err}
		}
		size, reason, err := d.prepareAppend(fd, r, created)
		if reason != "" {
			_ = d.ops.Close(fd)
			if created {
				_ = d.ops.Unlinkat(dirfd, name)
			}
			return &Error{Op: "append", File: d.file(name), Reason: reason, Err: err}
		}
		a = &Appender{d: d, name: name, fd: fd, max: r.MaxBytes, size: size}
		return nil
	})
	return a, err
}

// openForAppend opens the existing file, or creates it (O_EXCL) when it is missing, and says
// which it did.
func (d *Dir) openForAppend(dirfd int, name string) (int, bool, error) {
	fd, err := d.ops.Openat(dirfd, name, appendFlags, 0)
	if !errors.Is(err, syscall.ENOENT) {
		return fd, false, err
	}
	fd, err = d.ops.Openat(dirfd, name, appendFlags|syscall.O_CREAT|syscall.O_EXCL, tempMode)
	return fd, err == nil, err
}

// prepareAppend checks the opened file and gives it the rule's owner, group and mode. An
// existing file must be regular, have one link, the rule's owner and at most max_bytes already
// (another user's file is never taken over); a file this call created (O_CREAT|O_EXCL, so a new
// empty regular file) is given the rule's owner as a written file is.
func (d *Dir) prepareAppend(fd int, r FileRule, created bool) (int64, Reason, error) {
	if !created {
		if reason, err := d.checkOpenFile(fd, r); reason != "" {
			return 0, reason, err
		}
	}
	return d.setModeAndGroup(fd, r)
}

// WriteLines appends p, which must be one or more whole lines (it ends with "\n"), with one
// write call. A write past max_bytes is ReasonOversized and writes nothing. A write the kernel
// cuts short (a full disk) is an error, and the part that was written is cut off again, so the
// next line does not join a torn one; when that fails too, the writer refuses every later write.
func (a *Appender) WriteLines(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	file := a.d.file(a.name)
	switch {
	case a.closed:
		return &Error{Op: "append", File: file, Reason: ReasonClosed}
	case a.broken:
		return &Error{Op: "append", File: file, Reason: ReasonIO, Err: errTorn}
	case p[len(p)-1] != '\n':
		return &Error{Op: "append", File: file, Reason: ReasonBadRule}
	case a.size+int64(len(p)) > a.max:
		return &Error{Op: "append", File: file, Reason: ReasonOversized}
	}
	n, err := a.d.ops.Write(a.fd, p)
	if err == nil && n == len(p) {
		a.size += int64(n)
		return nil
	}
	if err == nil {
		err = syscall.EIO
	}
	if n > 0 && a.d.ops.Ftruncate(a.fd, a.size) != nil {
		a.broken = true
	}
	return &Error{Op: "append", File: file, Reason: ReasonIO, Err: err}
}

// errTorn is the error of a writer whose file may end in a torn line.
var errTorn = errors.New("the file may end in a torn line")

// Size is the file's size as this writer knows it.
func (a *Appender) Size() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.size
}

// Sync flushes the file to its storage (a flush of the persistent tail).
func (a *Appender) Sync() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return &Error{Op: "append", File: a.d.file(a.name), Reason: ReasonClosed}
	}
	if err := a.d.ops.Fsync(a.fd); err != nil {
		return &Error{Op: "append", File: a.d.file(a.name), Reason: ReasonIO, Err: err}
	}
	return nil
}

// Close closes the file once.
func (a *Appender) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	return a.d.ops.Close(a.fd)
}
