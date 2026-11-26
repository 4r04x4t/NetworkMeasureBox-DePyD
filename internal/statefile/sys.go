package statefile

import (
	"errors"
	"os"
	"syscall"

	"nmb/internal/statefile/kernrand"
)

// Ops are the system calls of this package: thin, documented wrappers, so that a fake can fail
// or record a chosen call (F-04d 4.9.2: "thin, documented wrappers so the fakes can fail a chosen
// call"; F-06's fakesys.FailFS and fakesys.Recorder wrap them, 5.2.4, 5.2.7). The product uses
// SystemOps; OpenRootWith gives a root, and every folder opened below it, other Ops.
//
// The descriptor calls take descriptors this package opened. The name calls (Lstat to Connect)
// run on the folder thread (Dir.inFolder), whose working folder is the checked descriptor, so a
// relative name is one name in that folder; they never see a path. Making the socket itself
// (socket(2), listen(2)) and moving the thread into the folder are not wrapped: they touch no
// name.
type Ops interface {
	Open(path string, flags int) (int, error)                           // a root of the path table
	Openat(dirfd int, name string, flags int, mode uint32) (int, error) // one name in a folder
	Fstat(fd int, st *syscall.Stat_t) error
	Read(fd int, p []byte) (int, error)
	Write(fd int, p []byte) (int, error)
	Ftruncate(fd int, size int64) error
	Fchmod(fd int, mode uint32) error
	Fchown(fd int, uid, gid int) error
	Fsync(fd int) error
	Renameat(dirfd int, from, to string) error // both names in the folder dirfd
	Unlinkat(dirfd int, name string) error
	Close(fd int) error
	ReadDirent(fd int, buf []byte) (int, error)
	SeekStart(fd int) error
	Flock(fd int, how int) error
	Lstat(name string, st *syscall.Stat_t) error // folder thread
	Lchown(name string, uid, gid int) error      // folder thread
	Chmod(name string, mode uint32) error        // folder thread
	Rename(from, to string) error                // folder thread
	Unlink(name string) error                    // folder thread
	Bind(fd int, name string) error              // folder thread: a Unix socket's name
	Connect(fd int, name string) error           // folder thread: a Unix socket's name
	Pid() int                                    // for the temporary name
	Random(p []byte) error                       // for the temporary name
}

// SystemOps are the real system calls (an interrupted call is repeated).
func SystemOps() Ops { return systemOps{} }

type systemOps struct{}

func (systemOps) Open(path string, flags int) (int, error) {
	return retry(func() (int, error) { return syscall.Open(path, flags, 0) })
}

func (systemOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	return retry(func() (int, error) { return syscall.Openat(dirfd, name, flags, mode) })
}

func (systemOps) Fstat(fd int, st *syscall.Stat_t) error { return syscall.Fstat(fd, st) }

func (systemOps) Read(fd int, p []byte) (int, error) {
	return retry(func() (int, error) { return syscall.Read(fd, p) })
}

func (systemOps) Write(fd int, p []byte) (int, error) {
	return retry(func() (int, error) { return syscall.Write(fd, p) })
}

func (systemOps) Ftruncate(fd int, size int64) error    { return syscall.Ftruncate(fd, size) }
func (systemOps) Fchmod(fd int, mode uint32) error      { return syscall.Fchmod(fd, mode) }
func (systemOps) Fchown(fd int, uid, gid int) error     { return syscall.Fchown(fd, uid, gid) }
func (systemOps) Fsync(fd int) error                    { return syscall.Fsync(fd) }
func (systemOps) Unlinkat(dirfd int, name string) error { return syscall.Unlinkat(dirfd, name) }
func (systemOps) Close(fd int) error                    { return syscall.Close(fd) }
func (systemOps) Flock(fd int, how int) error           { return syscall.Flock(fd, how) }
func (systemOps) Pid() int                              { return os.Getpid() }

func (systemOps) Renameat(dirfd int, from, to string) error {
	return syscall.Renameat(dirfd, from, dirfd, to)
}

func (systemOps) ReadDirent(fd int, buf []byte) (int, error) {
	return retry(func() (int, error) { return syscall.ReadDirent(fd, buf) })
}

func (systemOps) SeekStart(fd int) error {
	_, err := syscall.Seek(fd, 0, 0)
	return err
}

func (systemOps) Lstat(name string, st *syscall.Stat_t) error { return syscall.Lstat(name, st) }
func (systemOps) Lchown(name string, uid, gid int) error      { return syscall.Lchown(name, uid, gid) }
func (systemOps) Chmod(name string, mode uint32) error        { return syscall.Chmod(name, mode) }
func (systemOps) Rename(from, to string) error                { return syscall.Rename(from, to) }
func (systemOps) Unlink(name string) error                    { return syscall.Unlink(name) }

func (systemOps) Bind(fd int, name string) error {
	return syscall.Bind(fd, &syscall.SockaddrUnix{Name: name})
}

func (systemOps) Connect(fd int, name string) error {
	return syscall.Connect(fd, &syscall.SockaddrUnix{Name: name})
}

// Random is getrandom(2) itself (kernrand), not crypto/rand: that package links the toolchain's
// 32 MiB DRBG memory, with which the router's nmbd did not start on its 32 MiB board
// (RT-1043b2a). No other source is tried; an error is returned and nothing is written.
func (systemOps) Random(p []byte) error { return kernrand.Read(p) }

// retry repeats a call that an interrupt stopped.
func retry(call func() (int, error)) (int, error) {
	for {
		n, err := call()
		if !errors.Is(err, syscall.EINTR) {
			return n, err
		}
	}
}
