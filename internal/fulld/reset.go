//go:build !router

package fulld

import (
	"path/filepath"

	"nmb/internal/maint"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/web/api/backup"
)

// The factory reset's parts of nmbd (package RESET): its own files go first, through the checked
// state folder, and then the maintenance root helper gets one request of the closed
// factory_reset form (maint.ParseWant) for the root-owned files of the ticked parts; the helper
// restarts nmbd last.

// resetDeps are backup.Reset's parts besides the history marker and the page's files.
func (p Places) resetDeps(pages func() error) backup.Reset {
	dir := filepath.Join(p.StateRoot, folderName, maintFolder)
	return backup.Reset{
		EraseHistory: p.markHistoryErase,
		PageFiles:    func() error { return p.resetOwnFiles(pages) },
		OwnLogin:     func() error { return storedFiles{p}.Remove(ownLoginName) },
		Root: func(parts []string) error {
			_, err := sendWant(kernrand.Read, func(b []byte) error { return writeWant(dir, b) },
				maint.Want{Action: maint.ActFactoryReset, Clear: parts, By: maint.ByWeb})
			return err
		},
	}
}

// resetFiles are nmbd's own settings files a factory reset removes: the bot's and the box's
// settings and the add-on choices. The box id, the stored backups and the history stay.
func resetFiles() []string { return []string{botConfFile, boxConfFile, themeFile} }

// resetOwnFiles removes the page's files (pages) and then resetFiles.
func (p Places) resetOwnFiles(pages func() error) error {
	if err := pages(); err != nil {
		return err
	}
	for _, name := range resetFiles() {
		if err := (storedFiles{p}).Remove(name); err != nil {
			return err
		}
	}
	return nil
}
