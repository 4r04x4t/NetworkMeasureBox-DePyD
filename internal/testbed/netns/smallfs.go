package netns

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// SmallFS limits: at least a page, at most the bed's whole scratch space.
const (
	minSmallFS = 4096
	maxSmallFS = 32 << 20
)

// SmallFS mounts a tmpfs of size bytes in the bed's mount namespace and returns its folder
// (F-04b T-PRUNE-2: a file system that is full at a known size). It is unmounted when the test
// ends and never visible outside the bed. Brief F-06 names it host.SmallFS; it needs the bed's
// mount namespace, so it is the bed's (see docs/briefs/F-06b-notes.md).
func (b *Bed) SmallFS(size int64) string {
	b.t.Helper()
	if size < minSmallFS || size > maxSmallFS {
		b.t.Fatalf("netns: SmallFS(%d): size must be %d to %d bytes", size, minSmallFS, maxSmallFS)
		return ""
	}
	b.mu.Lock()
	b.scratch++
	dir := filepath.Join(scratchDir, fmt.Sprintf("nmb-smallfs-%d", b.scratch))
	b.mu.Unlock()
	if err := os.Mkdir(dir, 0o700); err != nil {
		b.t.Fatalf("netns: %v", err)
		return ""
	}
	opts := "mode=0700,size=" + strconv.FormatInt(size, 10)
	if err := unix.Mount("nmb-smallfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, opts); err != nil {
		b.t.Fatalf("netns: mounting a %d-byte tmpfs: %v", size, err)
		return ""
	}
	b.t.Cleanup(func() {
		if err := unix.Unmount(dir, 0); err != nil {
			b.t.Errorf("netns: unmounting %s: %v", dir, err)
		}
		_ = os.Remove(dir)
	})
	return dir
}
