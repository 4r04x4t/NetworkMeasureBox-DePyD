//go:build !router

package maint

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// errBootFile is a boot file that is not a regular file or is too large.
var errBootFile = errors.New("maint: the boot settings file is not a regular file of the allowed size")

// ReadBootConf reads a regular file of at most max bytes without following a link.
func (Machine) ReadBootConf(path string, max int) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > int64(max) {
		return nil, errBootFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- one of BootConfPaths
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err == nil && len(b) > max {
		return nil, errBootFile
	}
	return b, err
}

// Rename renames a boot file next to itself.
func (Machine) Rename(from, to string) error { return os.Rename(from, to) }

// WriteImport hands the accepted lines to nmbd in its folder.
func (Machine) WriteImport(b []byte) error { return writeOwnedIn(SettingsDir, BootImportName, b) }
