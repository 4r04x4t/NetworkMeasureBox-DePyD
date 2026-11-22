package routerd

import (
	"io"
	"os"
	"syscall"
)

// keepFDFrom is the lowest descriptor the kept stderr may get: above 0, 1 and 2.
const keepFDFrom = 3

// RedirectStderr is the machine's Redirector (B4-R4): it keeps a copy of descriptor 2 (the
// pipe procd reads) with fcntl(F_DUPFD_CLOEXEC), then puts fd on descriptor 2 with dup3, which
// the seccomp filter allows with the new descriptor 2 only. dup3 replaces descriptor 2 in one
// step, so no other open can take the number in between. The copy is returned as the writer of
// the daemon's own stderr lines; when dup3 fails it is closed again and descriptor 2 is as it was.
func RedirectStderr(fd int) (io.Writer, error) {
	kept, _, errno := syscall.Syscall(syscall.SYS_FCNTL, stderrFD, syscall.F_DUPFD_CLOEXEC, keepFDFrom)
	if errno != 0 {
		return nil, errno
	}
	if err := syscall.Dup3(fd, stderrFD, 0); err != nil {
		_ = syscall.Close(int(kept))
		return nil, err
	}
	return os.NewFile(kept, "stderr"), nil
}
