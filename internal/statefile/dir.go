package statefile

import (
	"errors"
	"path/filepath"
	"sync"
	"syscall"
)

// AnyGroup in a rule's GID means: the group is not checked (a folder) or not changed (a file).
const AnyGroup int64 = -1

// Permission bits (stat(2)).
const (
	permBits      uint32 = 0o7777
	setuidBit     uint32 = 0o4000
	setgidBit     uint32 = 0o2000
	stickyBit     uint32 = 0o1000
	groupWrite    uint32 = 0o020
	othersWrite   uint32 = 0o002
	folderFlags          = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	lockExclusive        = syscall.LOCK_EX | syscall.LOCK_NB
)

// DirRule is what a folder must be. A root of the path table is root-owned and not writable by
// group or others (F-04c 3.9.1, F-04d 4.9.2); a component folder is owned by the component's
// service user with mode 0750 (or the register's mode) and the group of its readers.
type DirRule struct {
	UID        uint32 // the owner
	GID        int64  // the group; AnyGroup: not checked
	Mode       uint32 // the exact permission bits, 0o2000 for a setgid folder; 0: any mode not writable by group or others
	Persistent bool   // the folder is on a persistent root: a rename is followed by fsync of the folder
}

func (r DirRule) check() error {
	if r.Mode&othersWrite != 0 || r.Mode&^permBits != 0 || r.Mode&(setuidBit|stickyBit) != 0 {
		return errors.New("a folder writable by others, or with setuid or sticky bits, is never accepted")
	}
	return nil
}

// Dir is a checked folder descriptor. Its methods may be called from several goroutines; Close
// waits for the calls in progress.
type Dir struct {
	fd     int
	label  string
	rule   DirRule
	ops    Ops
	thread threadCalls // the folder thread's own calls (tests)

	mu     sync.RWMutex
	closed bool
	sweep  sync.Mutex // one reader of the folder's entries at a time

	flight   sync.Mutex
	inflight map[string]struct{} // the temporary names this handle is writing: Sweep leaves them
}

// hold marks tmp as a temporary name this handle is about to make; release ends that.
func (d *Dir) hold(tmp string) {
	d.flight.Lock()
	defer d.flight.Unlock()
	if d.inflight == nil {
		d.inflight = map[string]struct{}{}
	}
	d.inflight[tmp] = struct{}{}
}

func (d *Dir) release(tmp string) {
	d.flight.Lock()
	defer d.flight.Unlock()
	delete(d.inflight, tmp)
}

func (d *Dir) held(name string) bool {
	d.flight.Lock()
	defer d.flight.Unlock()
	_, ok := d.inflight[name]
	return ok
}

// OpenRoot opens a root of the path table (F-04d 4.9.6) by its absolute, clean path and checks
// it. label is the root's name (RUN, STATE, PERSIST, CACHE, LOG, CONFIG), used in errors and
// "absent" lines instead of the path. A missing or unsafe root is an error; there is no fallback
// (KF-0290).
func OpenRoot(label, path string, rule DirRule) (*Dir, error) {
	return OpenRootWith(SystemOps(), label, path, rule)
}

// OpenRootWith is OpenRoot with other system calls (a fake that fails or records a chosen
// call); every folder opened below the root by Sub uses the same Ops.
func OpenRootWith(ops Ops, label, path string, rule DirRule) (*Dir, error) {
	if ops == nil {
		return nil, &Error{Op: "open_root", File: label, Reason: ReasonBadRule, Err: errors.New("no system calls")}
	}
	if err := rule.check(); err != nil {
		return nil, &Error{Op: "open_root", File: label, Reason: ReasonBadRule, Err: err}
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, &Error{Op: "open_root", File: label, Reason: ReasonBadName}
	}
	fd, err := ops.Open(path, folderFlags)
	if err != nil {
		return nil, &Error{Op: "open_root", File: label, Reason: folderReason(err), Err: err}
	}
	return checked(ops, fd, label, rule, "open_root")
}

// Sub opens the folder name inside d with openat(O_DIRECTORY|O_NOFOLLOW) and checks it.
func (d *Dir) Sub(name string, rule DirRule) (*Dir, error) {
	label := d.label + "/" + name
	if err := rule.check(); err != nil {
		return nil, &Error{Op: "open_dir", File: label, Reason: ReasonBadRule, Err: err}
	}
	if !ValidName(name) {
		return nil, &Error{Op: "open_dir", File: label, Reason: ReasonBadName}
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return nil, &Error{Op: "open_dir", File: label, Reason: ReasonClosed}
	}
	fd, err := d.ops.Openat(d.fd, name, folderFlags, 0)
	if err != nil {
		return nil, &Error{Op: "open_dir", File: label, Reason: folderReason(err), Err: err}
	}
	return checked(d.ops, fd, label, rule, "open_dir")
}

// folderReason maps the errno of a folder open: a link or a file in place of the folder is
// refused as not a folder.
func folderReason(err error) Reason {
	if errors.Is(err, syscall.ENOENT) {
		return ReasonMissing
	}
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
		return ReasonBadFolder
	}
	return ReasonIO
}

// checked keeps fd when fstat shows a folder that meets rule, and closes it otherwise.
func checked(ops Ops, fd int, label string, rule DirRule, op string) (*Dir, error) {
	var st syscall.Stat_t
	if err := ops.Fstat(fd, &st); err != nil {
		_ = ops.Close(fd)
		return nil, &Error{Op: op, File: label, Reason: ReasonIO, Err: err}
	}
	if reason := folderProblem(&st, rule); reason != "" {
		_ = ops.Close(fd)
		return nil, &Error{Op: op, File: label, Reason: reason}
	}
	return &Dir{fd: fd, label: label, rule: rule, ops: ops}, nil
}

func folderProblem(st *syscall.Stat_t, rule DirRule) Reason {
	perm := st.Mode & permBits
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFDIR:
		return ReasonBadFolder
	case st.Uid != rule.UID:
		return ReasonWrongOwner
	case rule.GID != AnyGroup && int64(st.Gid) != rule.GID:
		return ReasonBadFolder
	case perm&othersWrite != 0:
		return ReasonBadFolder
	case rule.Mode == 0 && perm&groupWrite != 0:
		return ReasonBadFolder
	case rule.Mode != 0 && perm != rule.Mode:
		return ReasonBadFolder
	}
	return ""
}

// Label is the folder's label: the root's name and the names below it.
func (d *Dir) Label() string { return d.label }

// Close closes the descriptor once; later calls of any method answer ReasonClosed.
func (d *Dir) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.ops.Close(d.fd)
}

// TryLock takes an exclusive lock on the folder descriptor itself (flock, LOCK_NB), held until
// Close: one writer per folder (KF-0254; the log writer of C-03b uses it). A held lock is
// ReasonBusy.
func (d *Dir) TryLock() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return &Error{Op: "lock", File: d.label, Reason: ReasonClosed}
	}
	if err := d.ops.Flock(d.fd, lockExclusive); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return &Error{Op: "lock", File: d.label, Reason: ReasonBusy, Err: err}
		}
		return &Error{Op: "lock", File: d.label, Reason: ReasonIO, Err: err}
	}
	return nil
}

// use runs fn with the descriptor while the folder is open.
func (d *Dir) use(op, name string, fn func(fd int) error) error {
	if !ValidName(name) {
		return &Error{Op: op, File: d.label + "/" + name, Reason: ReasonBadName}
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return &Error{Op: op, File: d.label + "/" + name, Reason: ReasonClosed}
	}
	return fn(d.fd)
}

func (d *Dir) file(name string) string { return d.label + "/" + name }
