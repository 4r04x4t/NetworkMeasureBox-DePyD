package drop

import (
	"io"
	"os"
	"syscall"
)

// statusPath is the kernel's status text of the calling process (proc(5)).
const statusPath = "/proc/self/status"

// maxStatusBytes bounds what is read of it (the text is about 1.5 KiB).
const maxStatusBytes = 16 << 10

// System is the real system. On Linux the syscall package applies setgroups, setgid and setuid
// to every thread of the process (the kernel's calls are per thread).
func System() Sys { return system{} }

type system struct{}

func (system) Setgroups(g []int) error   { return syscall.Setgroups(g) }
func (system) Setgid(g int) error        { return syscall.Setgid(g) }
func (system) Setuid(u int) error        { return syscall.Setuid(u) }
func (system) Getuid() int               { return syscall.Getuid() }
func (system) Geteuid() int              { return syscall.Geteuid() }
func (system) Getgid() int               { return syscall.Getgid() }
func (system) Getegid() int              { return syscall.Getegid() }
func (system) Getgroups() ([]int, error) { return syscall.Getgroups() }

func (system) Status() ([]byte, error) {
	f, err := os.Open(statusPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, maxStatusBytes))
}
