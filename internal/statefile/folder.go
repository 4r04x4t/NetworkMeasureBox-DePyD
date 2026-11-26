package statefile

import (
	"errors"
	"net"
	"os"
	"runtime"
	"syscall"
)

// listenBacklog is the queue of a listening socket.
const listenBacklog = 64

// openPath is O_PATH: a descriptor that only names a folder. It needs no read permission on
// the folder itself, but the path lookup still needs search permission on the folders it
// passes ("." is looked up in the working folder), and fchdir to it needs search permission
// on the folder. The value is the same on every architecture this build has (asm-generic and
// mips, 0x200000); Go's syscall package does not name it on arm, and folder_test.go compares
// it with x/sys/unix.
const openPath = 0x200000

// keepFlags opens a folder the thread enters again after fn.
const keepFlags = openPath | syscall.O_DIRECTORY | syscall.O_CLOEXEC

// threadCalls are the folder thread's own system calls; nil fields are the real ones (tests
// replace them to drive the error paths).
type threadCalls struct {
	open   func(path string, flags int) (int, error)
	fchdir func(fd int) error
}

func (c threadCalls) openFn() func(string, int) (int, error) {
	if c.open != nil {
		return c.open
	}
	return func(path string, flags int) (int, error) { return syscall.Open(path, flags, 0) }
}

func (c threadCalls) fchdirFn() func(int) error {
	if c.fchdir != nil {
		return c.fchdir
	}
	return syscall.Fchdir
}

// inFolder runs fn on an OS thread of its own whose working folder is this folder's descriptor
// (unshare(CLONE_FS), then fchdir): inside fn, a relative name is resolved through the checked
// descriptor, exactly as an *at call would be. Linux has no connectat, bindat or (in Go's
// syscall package for every architecture) fstatat, so this is how a socket in a checked folder
// is made, reached and inspected by a single name, without a path and without the 108-byte limit
// of sun_path (O-F04-425: "fchdir plus a relative name"). The thread is never given back: it ends
// with the goroutine, so its working folder cannot leak into other code.
func (d *Dir) inFolder(fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // not unlocked: the thread ends with this goroutine
		done <- d.onFolderThread(fn)
	}()
	return <-done
}

// onFolderThread is inFolder's body on the locked thread. The thread leaves the folder again
// before it returns (FIX-statususers): a locked goroutine that ends on the process's main thread
// does not end that thread, the Go runtime parks it for the life of the process (runtime.mexit,
// "This is the main thread. Just wedge it."), and a parked thread whose working folder is the
// checked folder keeps that folder's file system in use for as long as the process lives.
// It goes back to its old working folder, or, where that cannot be opened or entered (a
// working folder without search permission for this user), to "/"; both are kept as O_PATH
// descriptors before it enters the folder (chdir by path stays out of the seccomp filter). If
// no way out can be opened, it does not enter the folder; if none can be entered, the call
// fails with op folder_thread, even when fn succeeded, so a pin is never silent.
func (d *Dir) onFolderThread(fn func() error) error {
	if err := syscall.Unshare(syscall.CLONE_FS); err != nil {
		return err
	}
	exits := d.openExits()
	defer func() {
		for _, fd := range exits {
			_ = syscall.Close(fd)
		}
	}()
	if len(exits) == 0 {
		return d.threadError(errors.New("no folder to leave to"))
	}
	if err := d.thread.fchdirFn()(d.fd); err != nil {
		return err
	}
	ferr := fn()
	if err := d.leave(exits); err != nil {
		return errors.Join(ferr, d.threadError(err))
	}
	return ferr
}

// openExits opens the old working folder and "/" as the ways out, in that order; one that
// cannot be opened is left out.
func (d *Dir) openExits() []int {
	var exits []int
	for _, path := range []string{".", "/"} {
		if fd, err := d.thread.openFn()(path, keepFlags); err == nil {
			exits = append(exits, fd)
		}
	}
	return exits
}

// leave enters the first way out that works; it returns every failure when none does.
func (d *Dir) leave(exits []int) error {
	var errs []error
	for _, fd := range exits {
		err := d.thread.fchdirFn()(fd)
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (d *Dir) threadError(err error) error {
	return &Error{Op: "folder_thread", File: d.label, Reason: ReasonIO, Err: err}
}

// EntryType is the kind of a folder entry.
type EntryType string

// The kinds.
const (
	TypeFile   EntryType = "file"
	TypeFolder EntryType = "folder"
	TypeLink   EntryType = "link"
	TypeSocket EntryType = "socket"
	TypeFIFO   EntryType = "fifo"
	TypeOther  EntryType = "other"
)

// Entry is what lstat tells about a name, without following a link.
type Entry struct {
	Type  EntryType
	UID   uint32
	GID   uint32
	Mode  uint32 // permission bits
	Nlink uint64
	Ino   uint64
}

func entryOf(st *syscall.Stat_t) Entry {
	t := TypeOther
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFREG:
		t = TypeFile
	case syscall.S_IFDIR:
		t = TypeFolder
	case syscall.S_IFLNK:
		t = TypeLink
	case syscall.S_IFSOCK:
		t = TypeSocket
	case syscall.S_IFIFO:
		t = TypeFIFO
	}
	return Entry{Type: t, UID: st.Uid, GID: st.Gid, Mode: st.Mode & permBits, Nlink: uint64(st.Nlink), Ino: uint64(st.Ino)}
}

// Lstat describes name in this folder without following a link (fstatat with
// AT_SYMLINK_NOFOLLOW, done on the folder thread).
func (d *Dir) Lstat(name string) (Entry, error) {
	var e Entry
	err := d.use("lstat", name, func(int) error {
		return d.inFolder(func() error {
			var st syscall.Stat_t
			if err := d.ops.Lstat(name, &st); err != nil {
				return &Error{Op: "lstat", File: d.file(name), Reason: openReason(err), Err: err}
			}
			e = entryOf(&st)
			return nil
		})
	})
	return e, err
}

// ListenUnix makes the listening socket name in this folder with the exact mode and group
// (F-04c 3.10.1: RUN/<comp>/ctl.sock, 0660, group the allowed client group): it binds a new
// temporary name, listens, sets mode and group, checks them, and renames the socket over name,
// so a client never finds the socket with another mode, and a stale socket of an earlier run is
// replaced in one step.
func (d *Dir) ListenUnix(name string, mode uint32, gid int64) (*net.UnixListener, Entry, error) {
	var fd int
	var e Entry
	err := d.use("listen", name, func(int) error {
		if mode == 0 || mode&^0o777 != 0 || mode&othersWrite != 0 {
			return &Error{Op: "listen", File: d.file(name), Reason: ReasonBadRule}
		}
		var rnd [tempRandBytes]byte
		if err := d.ops.Random(rnd[:]); err != nil {
			return &Error{Op: "listen", File: d.file(name), Reason: ReasonIO, Err: err}
		}
		tmp := tempName(name, d.ops.Pid(), rnd)
		d.hold(tmp) // a Sweep meanwhile leaves the socket's temporary name
		defer d.release(tmp)
		return d.inFolder(func() error {
			var reason Reason
			var err error
			fd, e, reason, err = bindSocket(d.ops, tmp, name, mode, gid)
			if reason != "" {
				return &Error{Op: "listen", File: d.file(name), Reason: reason, Err: err}
			}
			return nil
		})
	})
	if err != nil {
		return nil, Entry{}, err
	}
	ln, err := fileListener(fd)
	if err != nil {
		return nil, Entry{}, &Error{Op: "listen", File: d.file(name), Reason: ReasonIO, Err: err}
	}
	return ln, e, nil
}

// bindSocket runs on the folder thread: relative names are names in the checked folder. The
// socket is bound under tmp, given the group and the mode by name (a socket's descriptor does not
// reach its inode in the folder), checked by lstat, and renamed over name.
func bindSocket(ops Ops, tmp, name string, mode uint32, gid int64) (int, Entry, Reason, error) {
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, Entry{}, ReasonIO, err
	}
	fail := func(reason Reason, err error) (int, Entry, Reason, error) {
		_ = syscall.Close(fd)
		_ = ops.Unlink(tmp)
		return -1, Entry{}, reason, err
	}
	if err := ops.Bind(fd, tmp); err != nil {
		_ = syscall.Close(fd)
		return -1, Entry{}, openReason(err), err
	}
	if err := syscall.Listen(fd, listenBacklog); err != nil {
		return fail(ReasonIO, err)
	}
	if gid != AnyGroup {
		if err := ops.Lchown(tmp, -1, int(gid)); err != nil {
			return fail(ReasonBadMode, err)
		}
	}
	if err := ops.Chmod(tmp, mode); err != nil {
		return fail(ReasonBadMode, err)
	}
	var st syscall.Stat_t
	if err := ops.Lstat(tmp, &st); err != nil {
		return fail(ReasonIO, err)
	}
	e := entryOf(&st)
	if e.Type != TypeSocket || e.Mode != mode || gid != AnyGroup && int64(e.GID) != gid {
		return fail(ReasonBadMode, nil)
	}
	if err := ops.Rename(tmp, name); err != nil {
		return fail(openReason(err), err)
	}
	return fd, e, "", nil
}

func fileListener(fd int) (*net.UnixListener, error) {
	f := os.NewFile(uintptr(fd), "socket")
	defer func() { _ = f.Close() }()
	ln, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("not a unix listener")
	}
	return ul, nil
}

// DialUnix connects to the socket name in this folder (F-04d 4.9.2: through a handle of its
// root): lstat first (a socket, not a link, owned by owner), then a non-blocking connect by the
// relative name on the folder thread, so the name is resolved through the checked descriptor. A
// full listen queue is ReasonBusy. The caller still checks the peer's credentials before it sends
// anything (SO_PEERCRED; ipc.Dial does).
func (d *Dir) DialUnix(name string, owner uint32) (*net.UnixConn, error) {
	var fd int
	err := d.use("dial", name, func(int) error {
		return d.inFolder(func() error {
			var reason Reason
			var err error
			fd, reason, err = connectSocket(d.ops, name, owner)
			if reason != "" {
				return &Error{Op: "dial", File: d.file(name), Reason: reason, Err: err}
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return fileConn(fd, d.file(name))
}

// connectSocket runs on the folder thread.
func connectSocket(ops Ops, name string, owner uint32) (int, Reason, error) {
	var st syscall.Stat_t
	if err := ops.Lstat(name, &st); err != nil {
		return -1, openReason(err), err
	}
	if e := entryOf(&st); e.Type != TypeSocket {
		return -1, ReasonNotRegular, nil
	} else if e.UID != owner {
		return -1, ReasonWrongOwner, nil
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		return -1, ReasonIO, err
	}
	if err := ops.Connect(fd, name); err != nil {
		_ = syscall.Close(fd)
		return -1, connectReason(err), err
	}
	return fd, "", nil
}

func connectReason(err error) Reason {
	switch {
	case errors.Is(err, syscall.EAGAIN):
		return ReasonBusy
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ENOENT):
		return ReasonMissing
	}
	return ReasonIO
}

func fileConn(fd int, file string) (*net.UnixConn, error) {
	f := os.NewFile(uintptr(fd), "socket")
	defer func() { _ = f.Close() }()
	c, err := net.FileConn(f)
	if err != nil {
		return nil, &Error{Op: "dial", File: file, Reason: ReasonIO, Err: err}
	}
	uc, ok := c.(*net.UnixConn)
	if !ok {
		_ = c.Close()
		return nil, &Error{Op: "dial", File: file, Reason: ReasonIO}
	}
	return uc, nil
}
