package sqlite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"nmb/internal/store"
)

// sideSuffixes are the files SQLite keeps beside a database.
var sideSuffixes = []string{"-wal", "-shm", "-journal"}

// moveOrphans renames side files that lie beside no main file to <name>.orphan.<UTC>, before a
// file is created at that path: SQLite does not tie a WAL to its main file and would replay it
// into the new one (brief 2.1, O-F04-220). Nothing is deleted.
func moveOrphans(path string, now time.Time) error {
	for _, suf := range sideSuffixes {
		p := path + suf
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return store.Refused("io_error", err)
		}
		dst, err := freeName(p + ".orphan." + now.UTC().Format("20060102T150405Z"))
		if err != nil {
			return err
		}
		if err := os.Rename(p, dst); err != nil {
			return store.Refused("io_error", err)
		}
	}
	return nil
}

// freeName appends -<n> when name exists, so two in one second never overwrite each other.
func freeName(name string) (string, error) {
	for n := 0; n < 1000; n++ {
		cand := name
		if n > 0 {
			cand = fmt.Sprintf("%s-%d", name, n)
		}
		if _, err := os.Lstat(cand); errors.Is(err, fs.ErrNotExist) {
			return cand, nil
		}
	}
	return "", store.Refused("io_error", fmt.Errorf("no free name for %s", name))
}

// precreate makes the database and its WAL and shared-memory files with mode 0640 before SQLite
// opens them, so no file of the store is ever wider than 0640, whatever the process umask
// (brief 2.1; T-SEC-4). Existing files are left to restrictModes.
func precreate(path string) error {
	for _, suf := range []string{"", "-wal", "-shm"} {
		f, err := os.OpenFile(path+suf, os.O_RDWR|os.O_CREATE|os.O_EXCL|noFollow, fileMode) // #nosec G304 G302 -- the store's own files in its folder, O_EXCL, no link followed; 0640 is the contract's mode (F-04b 7)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return store.Refused("io_error", err)
		}
		err = f.Chmod(fileMode)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return store.Refused("io_error", err)
		}
	}
	return nil
}
