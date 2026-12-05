//go:build !router

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// lockName is serve's lock: one server per data folder.
const lockName = "collector.lock"

// Folder refusals (brief S-13 6.1): they name the rule, never a value from a file.
var (
	errNotFolder  = errors.New("the data folder is a link or not a folder")
	errOwner      = errors.New("the data folder belongs to another user")
	errNotAllowed = errors.New("run this as root or as the data folder's owner")
	errBusy       = errors.New("another nmb-collector serve holds this data folder")
)

func folderStat(dir string) (*syscall.Stat_t, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(dir, &st); err != nil {
		return nil, fmt.Errorf("data folder: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return nil, errNotFolder
	}
	return &st, nil
}

// checkServeFolder is the start check of serve: the folder is a real folder of the service's
// own user; too open a mode on it is tightened to 0700 (a Python folder is often 0755).
func checkServeFolder(dir string) error {
	st, err := folderStat(dir)
	if err != nil {
		return err
	}
	if int(st.Uid) != os.Geteuid() {
		return errOwner
	}
	if st.Mode&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- a folder needs x; 0700 is owner-only
			return fmt.Errorf("data folder: %w", err)
		}
	}
	return nil
}

// checkAdmin allows a writing command to root and to the folder's owner only.
func checkAdmin(dir string) error {
	st, err := folderStat(dir)
	if err != nil {
		return err
	}
	if euid := os.Geteuid(); euid != 0 && int(st.Uid) != euid {
		return errNotAllowed
	}
	return nil
}

// lockFolder takes serve's lock; the file stays open (and locked) for the process's life.
func lockFolder(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- the collector's own folder, no link followed
	if err != nil {
		return nil, fmt.Errorf("lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, errBusy
	}
	return f, nil
}
