package routerd

import (
	"syscall"

	"nmb/internal/ipc"
	"nmb/internal/statefile"
)

// How the control socket gets its mode without a chmod by path (brief RT-1043b 5.4, B-R15).
//
// statefile makes a socket in a checked folder on a thread of its own (unshare(CLONE_FS), then
// fchdir into the folder's descriptor): it binds a temporary name, sets the mode by that name
// (chmod, which Go issues as fchmodat), checks mode and type with lstat, and renames the
// socket into place. A socket's inode cannot be reached through a descriptor, so there is no
// fchmod for it. The brief keeps every path form of chmod out of the seccomp filter, and so
// does this build: these Ops give the socket its mode at birth instead. The umask belongs to
// the thread's file-system state, which that thread has unshared, so setting it there changes
// nothing for any other thread; bind(2) then makes the socket with exactly the wanted bits,
// the umask is put back, and Chmod has nothing left to do. statefile's own lstat check after
// it is unchanged: a socket with any other mode is refused there (bad_mode), so a umask call
// that did not work fails closed.
//
// The filter therefore allows umask (which can only narrow or widen the modes of files this
// process itself creates; fchmod already lets it set any mode on those) and not fchmodat.

// allPerms are the permission bits a umask can clear.
const allPerms = 0o777

// socketOps are a folder's system calls with the socket's mode set at bind.
type socketOps struct {
	statefile.Ops
	mode uint32 // the mode every socket of this folder gets
}

// withSocketMode wraps the folder's system calls for the control socket.
func withSocketMode(ops statefile.Ops) statefile.Ops {
	return socketOps{Ops: ops, mode: ipc.SocketMode}
}

// Bind runs on the folder thread: the socket is made with the mode, by the thread's own umask.
func (s socketOps) Bind(fd int, name string) error {
	old := syscall.Umask(int(allPerms &^ s.mode))
	err := s.Ops.Bind(fd, name)
	syscall.Umask(old)
	return err
}

// Chmod has nothing to do for the mode the socket was made with, and refuses any other: there
// is no chmod by path in this build.
func (s socketOps) Chmod(_ string, mode uint32) error {
	if mode != s.mode {
		return syscall.EPERM
	}
	return nil
}

// Lchown is refused: the socket keeps the group the kernel gave it (the daemon's own), and
// there is no chown by path in this build.
func (socketOps) Lchown(string, int, int) error { return syscall.EPERM }
