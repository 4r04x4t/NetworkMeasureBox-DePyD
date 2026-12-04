//go:build !router && linux

package update

import (
	"io/fs"
	"os"
	"syscall"
)

func sameOwner(f, dir fs.FileInfo) bool {
	a, ok1 := f.Sys().(*syscall.Stat_t)
	b, ok2 := dir.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && a.Uid == b.Uid
}

func chownLike(root *os.Root, name string, dir fs.FileInfo) {
	if st, ok := dir.Sys().(*syscall.Stat_t); ok {
		_ = root.Lchown(name, int(st.Uid), int(st.Gid))
	}
}
