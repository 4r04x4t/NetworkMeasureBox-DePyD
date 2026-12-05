package login

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// WriteFile replaces path with content atomically, owned by o and mode 0640 (brief S-01r D3): a
// new file next to it made with O_EXCL and O_NOFOLLOW, owner and mode set on the descriptor,
// written and synced, renamed over path, and the folder synced. A stale temporary file of an
// earlier, interrupted run is removed first (a link there is removed, never followed).
func WriteFile(path string, content []byte, o Owner) error {
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", filepath.Base(tmp), err)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- next to the login file the profile names; O_EXCL, no link followed
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(tmp), err)
	}
	err = fill(f, content, o)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(path))
}

func fill(f *os.File, content []byte, o Owner) error {
	if err := f.Chown(o.UID, o.GID); err != nil {
		return fmt.Errorf("chown: %w", err)
	}
	if err := f.Chmod(allowedPerm); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	return nil
}

// RemoveFile removes the login file (no login: the port stays closed at the next start, and
// the running server refuses every login and ends every session).
func RemoveFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir) // #nosec G304 -- the login file's folder, opened to sync it
	if err != nil {
		return fmt.Errorf("open folder: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync folder: %w", err)
	}
	return nil
}
