//go:build !router

package fulld

import (
	"os"
	"path/filepath"
)

// helperLibDirs are where install.sh puts the root helpers: /usr/lib/nmbd, or /usr/local/lib/nmbd
// on a system whose /usr is read-only (ostree).
func helperLibDirs() []string { return []string{"/usr/lib/nmbd", "/usr/local/lib/nmbd"} }

// helperAt is a page's "the root helper is installed" check. The helper's state folder alone is
// not enough: systemd makes it (StateDirectory=) only when the helper has run once, and the
// helper runs only when nmbd asks it, so a fresh install would never count as installed. The
// helper's program in one of the fixed folders counts too.
func helperAt(stateDir, prog string) func() bool {
	return func() bool { return helperInstalled(stateDir, prog, helperLibDirs()) }
}

// helperInstalled: the state folder exists, or a regular, executable program named prog is in
// one of libs.
func helperInstalled(stateDir, prog string, libs []string) bool {
	if fi, err := os.Stat(stateDir); err == nil && fi.IsDir() {
		return true
	}
	for _, d := range libs {
		fi, err := os.Stat(filepath.Join(d, prog))
		if err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return true
		}
	}
	return false
}
