//go:build !router

package settings

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// fileMode is the mode of collector.json: the service user's alone.
const fileMode = 0o600

// ErrNotRegular says collector.json is a link or not a regular file: it is never followed.
var ErrNotRegular = errors.New("settings: collector.json is not a regular file")

// Load reads dir/collector.json; a folder without one gives the empty snapshot.
func Load(dir string) (*Snapshot, error) {
	data, err := readFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return Empty(), nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func readFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- the collector's own settings folder, no link followed
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, ErrNotRegular
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("settings: read: %w", err)
	}
	return data, nil
}

// Update changes the file under an exclusive lock on the folder: fn gets the current snapshot
// and returns the next one, which is written through a temporary file, fsync, rename and an
// fsync of the folder. Run as root, the new file keeps the folder's owner, so the service
// user can still read it.
func Update(dir string, fn func(*Snapshot) (*Snapshot, error)) error {
	d, err := os.Open(dir) // #nosec G304 -- the collector's own settings folder
	if err != nil {
		return fmt.Errorf("settings: open folder: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("settings: lock: %w", err)
	}
	cur, err := Load(dir)
	if err != nil {
		return err
	}
	next, err := fn(cur)
	if err != nil {
		return err
	}
	data, err := next.Marshal()
	if err != nil {
		return err
	}
	return writeAtomic(d, dir, data)
}

func writeAtomic(d *os.File, dir string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+FileName+".*")
	if err != nil {
		return fmt.Errorf("settings: temporary file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := fillTemp(tmp, d, data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("settings: close: %w", err)
	}
	if err := os.Rename(name, filepath.Join(dir, FileName)); err != nil {
		return fmt.Errorf("settings: rename: %w", err)
	}
	return d.Sync()
}

func fillTemp(tmp, d *os.File, data []byte) error {
	if err := tmp.Chmod(fileMode); err != nil {
		return fmt.Errorf("settings: chmod: %w", err)
	}
	if err := keepOwner(tmp, d); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("settings: write: %w", err)
	}
	return tmp.Sync()
}

// keepOwner gives the file the folder's owner when root writes it.
func keepOwner(f, dir *os.File) error {
	if os.Geteuid() != 0 {
		return nil
	}
	st, err := dir.Stat()
	if err != nil {
		return fmt.Errorf("settings: stat folder: %w", err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("settings: folder owner unknown")
	}
	return f.Chown(int(sys.Uid), int(sys.Gid))
}
