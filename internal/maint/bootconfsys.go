//go:build !router

package maint

import "nmb/internal/config"

// BootConfDirs are the card's folders looked in, in order: Raspberry Pi OS and Ubuntu mount
// the FAT boot partition at /boot/firmware, others at /boot. The store's package names, reads
// and retires the settings file in them (config.BootFiles; T-30).
func BootConfDirs() []string { return []string{"/boot/firmware"} }

func bootFiles() config.BootFiles { return config.BootFiles{Dirs: BootConfDirs()} }

// BootConfNames are the card file's names, in order (the store's package names them).
func BootConfNames() []string { return config.BootNames() }

// ReadBootConf reads the card's file name in dir, at most max bytes, without following a link.
func (Machine) ReadBootConf(dir, name string, max int) ([]byte, error) {
	return bootFiles().Read(dir, name, max)
}

// Retire renames the card's file name in dir next to itself.
func (Machine) Retire(dir, name string, imported bool) error {
	return bootFiles().Retire(dir, name, imported)
}

// WriteImport hands the accepted lines to nmbd in its folder.
func (Machine) WriteImport(b []byte) error { return writeOwnedIn(SettingsDir, BootImportName, b) }
