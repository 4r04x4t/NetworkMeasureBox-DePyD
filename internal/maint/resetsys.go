//go:build !router

package maint

import (
	"errors"
	"io/fs"
	"os"
)

// RemoveFile removes a file of ResetFiles (checked again here). Only a regular file or a link
// is removed (a link itself, never what it names); a missing file is done.
func (m Machine) RemoveFile(path string) error {
	if !ResetFileAllowed(path) {
		return ErrWant
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0:
		return ErrWant
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ResetRestart restarts a unit of ResetUnitAllowed without waiting: nmbd always, a part's
// service only when it runs (try-restart).
func (m Machine) ResetRestart(unit string) error {
	if !ResetUnitAllowed(unit) {
		return ErrWant
	}
	verb := "try-restart"
	if unit == DaemonUnit {
		verb = "restart"
	}
	_, err := m.run(systemctl, "--no-block", verb, "--", unit)
	return err
}
