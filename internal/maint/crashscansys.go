//go:build !router

package maint

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// crashLockName is the lock file of the crash scan in the helper's state folder.
const crashLockName = "crash.lock"

// CrashLock takes the crash scan's lock (flock on a file of the state folder, no link
// followed); it waits for the other scan to end.
func (m Machine) CrashLock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(StateDir, crashLockName), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a descriptor fits
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// errCrashUnit is a unit outside CrashUnits.
var errCrashUnit = errors.New("maint: not a unit of the crash list")

// UnitLog runs journalctl with a fixed argument list: the unit's messages without metadata,
// after the helper's cursor of that unit (journalctl reads and updates it), at most 2000 lines.
func (m Machine) UnitLog(unit string) ([]byte, error) {
	if !CrashUnitAllowed(unit) {
		return nil, errCrashUnit
	}
	cursor := filepath.Join(StateDir, crashPrefix+unit+".cursor")
	return m.run(journalctl, "-u", unit, "-o", "cat", "--no-pager", "-n", "2000", "--cursor-file="+cursor)
}

// WriteCrash hands a trace to nmbd in its folder.
func (m Machine) WriteCrash(unit string, b []byte) error {
	if !CrashUnitAllowed(unit) {
		return errCrashUnit
	}
	return writeOwnedIn(SettingsDir, CrashImportName(unit), b)
}
