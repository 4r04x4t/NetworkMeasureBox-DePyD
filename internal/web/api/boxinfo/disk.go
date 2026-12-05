//go:build !router

package boxinfo

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// DiskOf is the file system of dir through fstatfs on the folder's descriptor (the call the
// history database already makes), and the folder's own size; nil when dir cannot be opened.
func DiskOf(dir string) *Disk {
	f, err := os.Open(dir) // #nosec G304 -- the daemon's own data folder
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var st unix.Statfs_t
	rc, err := f.SyscallConn() // not f.Fd(): that makes the descriptor blocking (fcntl, not allowed)
	if err != nil {
		return nil
	}
	var serr error
	if err := rc.Control(func(fd uintptr) { serr = unix.Fstatfs(int(fd), &st) }); err != nil || serr != nil || st.Bsize <= 0 {
		return nil
	}
	bs := uint64(st.Bsize)
	bytes := func(blocks uint64) int64 {
		if bs != 0 && blocks > math.MaxInt64/bs {
			return math.MaxInt64
		}
		return int64(blocks * bs) // #nosec G115 -- bounded above
	}
	d := &Disk{TotalBytes: bytes(st.Blocks), FreeBytes: bytes(st.Bavail)}
	if st.Bfree <= st.Blocks {
		d.UsedBytes = bytes(st.Blocks - st.Bfree)
	}
	d.FolderBytes = FolderSize(dir)
	return d
}
