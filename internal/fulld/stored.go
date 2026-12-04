//go:build !router

package fulld

import (
	"os"
	"path/filepath"

	"nmb/internal/statefile"
	"nmb/internal/web/api/backup"
)

// The stored backups and the factory reset's history erase (brief GAPS 1): files of the daemon's
// own state folder, written through statefile's checked atomic write, mode 0600.

const (
	// historyEraseMarker asks the next start to erase the measurement history.
	historyEraseMarker = "history-erase"
	markerBytes        = 64
)

// historyPatterns are the history files of the state folder: the minute files, the outage lists
// and the speed result store's ring.
func historyPatterns() []string { return []string{"pm-*.txt", "outages-*.txt", "results.*.jsonl"} }

// storedFiles is backup.Files over the state folder.
type storedFiles struct{ p Places }

func (s storedFiles) rule() statefile.FileRule {
	r := s.p.fileRule()
	r.MaxBytes = backup.MaxArchive
	return r
}

func (s storedFiles) with(fn func(*statefile.Dir) error) error {
	dir, err := s.p.openState()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return fn(dir)
}

func (s storedFiles) Read(name string) ([]byte, error) {
	var out []byte
	err := s.with(func(d *statefile.Dir) error {
		b, err := d.Read(name, s.rule())
		if statefile.ReasonOf(err) == statefile.ReasonMissing {
			return backup.ErrMissing
		}
		out = b
		return err
	})
	return out, err
}

func (s storedFiles) Write(name string, data []byte) error {
	return s.with(func(d *statefile.Dir) error { return d.WriteAtomic(name, data, s.rule()) })
}

func (s storedFiles) Remove(name string) error {
	return s.with(func(d *statefile.Dir) error {
		if err := d.Remove(name); err != nil && statefile.ReasonOf(err) != statefile.ReasonMissing {
			return err
		}
		return nil
	})
}

// markHistoryErase writes the marker; the erase itself is the next start's (eraseMarkedHistory).
func (p Places) markHistoryErase() error {
	r := p.fileRule()
	r.MaxBytes = markerBytes
	return storedFiles{p}.with(func(d *statefile.Dir) error { return d.WriteAtomic(historyEraseMarker, []byte("erase\n"), r) })
}

// eraseMarkedHistory runs at the daemon's start before anything is opened: with the marker
// present it removes the database files of both history folders and the history files of the
// state folder, then the marker. Only regular files are removed, no link is followed. The result
// is whether an erase ran (false also when the folders are not the daemon's).
func (p Places) eraseMarkedHistory() bool {
	if !p.Known {
		return false
	}
	state := filepath.Join(p.StateRoot, folderName)
	marker := filepath.Join(state, historyEraseMarker)
	if fi, err := os.Lstat(marker); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	for _, dir := range []string{filepath.Join(p.RunRoot, historyFolder), filepath.Join(p.StateRoot, historyFolder)} {
		removeRegular(dir, "*")
	}
	for _, pat := range historyPatterns() {
		removeRegular(state, pat)
	}
	return os.Remove(marker) == nil
}

// removeRegular removes the regular files of dir matching pattern.
func removeRegular(dir, pattern string) {
	m, _ := filepath.Glob(filepath.Join(dir, pattern))
	for _, p := range m {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			_ = os.Remove(p)
		}
	}
}
