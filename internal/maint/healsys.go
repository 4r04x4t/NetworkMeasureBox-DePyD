//go:build !router

package maint

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// The self-heal's fixed places.
const (
	// SettingsDir is nmbd's state folder, where the files of SettingsFiles live.
	SettingsDir = "/var/lib/nmbd"
	nmbdUnit    = "nmbd.service"
	goodDir     = "good"
	healName    = "heal.json"
	failedName  = "nmbd.failed"
	prevName    = "nmbd.previous"
	binName     = "nmbd"
)

// binDirs are the folders nmbd.service's ExecStart may name (as nmb-update-apply's).
func binDirs() []string { return []string{"/usr/bin", "/usr/local/bin"} }

// FailedSince reads the unit's ActiveState and its failure mark.
func (m Machine) FailedSince(unit string) (uint64, bool) {
	if !UnitAllowed(unit) {
		return 0, false
	}
	b, err := m.run(systemctl, "show", "-p", "ActiveState", "-p", "InactiveEnterTimestampMonotonic", "--", unit)
	if err != nil {
		return 0, false
	}
	p := ParseShow(b)
	mark, err := strconv.ParseUint(p["InactiveEnterTimestampMonotonic"], 10, 64)
	return mark, err == nil && p["ActiveState"] == "failed"
}

// Nmbd reads nmbd.service's state.
func (m Machine) Nmbd() NmbdState {
	b, err := m.run(systemctl, "show", "-p", "ActiveState", "-p", "Result", "-p", "NRestarts", "--", nmbdUnit)
	if err != nil {
		return NmbdState{Active: "unknown"}
	}
	return ParseNmbd(b)
}

// ParseNmbd reads systemctl show's lines of nmbd.service; words not of their form are unknown.
func ParseNmbd(b []byte) NmbdState {
	p := ParseShow(b)
	n := NmbdState{Active: "unknown", Result: "unknown"}
	if wordOK(p["ActiveState"]) {
		n.Active = p["ActiveState"]
	}
	if wordOK(p["Result"]) {
		n.Result = p["Result"]
	}
	if r, err := strconv.Atoi(p["NRestarts"]); err == nil && r >= 0 {
		n.NRestarts = r
	}
	return n
}

// Rollback puts nmbd.previous back as nmbd in the folder nmbd.service's ExecStart names (the
// crashing binary is kept as nmbd.failed) and starts nmbd.service again.
func (m Machine) Rollback() error {
	b, err := m.run(systemctl, "show", "-p", "ExecStart", "--", nmbdUnit)
	if err != nil {
		return err
	}
	dir := ExecDir(string(b))
	if dir == "" {
		return ErrNoPrevious
	}
	if err := swapPrevious(dir); err != nil {
		return err
	}
	_, _ = m.run(systemctl, "reset-failed", "--", nmbdUnit)
	_, err = m.run(systemctl, "restart", "--", nmbdUnit)
	return err
}

// ExecDir is the folder of binDirs whose nmbd systemctl's ExecStart line names; "" when none.
func ExecDir(show string) string {
	for _, d := range binDirs() {
		if strings.Contains(show, "path="+d+"/"+binName+" ;") {
			return d
		}
	}
	return ""
}

// swapPrevious renames, inside dir only, nmbd to nmbd.failed and nmbd.previous to nmbd. The
// previous binary must be a regular file of root that only root may write.
func swapPrevious(dir string) error {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	fi, err := r.Lstat(prevName)
	if err != nil {
		return ErrNoPrevious
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || !ok || st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 {
		return ErrNoPrevious
	}
	if err := r.Rename(binName, failedName); err != nil {
		return err
	}
	if err := r.Rename(prevName, binName); err != nil {
		_ = r.Rename(failedName, binName)
		return err
	}
	return nil
}

// ReadSetting reads a settings file of nmbd's folder (a regular file only, no link followed).
func (m Machine) ReadSetting(name string) ([]byte, error) {
	return readSettingIn(SettingsDir, name)
}

func readSettingIn(dir, name string) ([]byte, error) {
	if !SettingAllowed(name) {
		return nil, ErrWant
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	fi, err := r.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("maint: not a regular file")
	}
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, settingMax+1))
}

// RestoreSetting replaces a settings file of nmbd's folder atomically, owned as the folder.
func (m Machine) RestoreSetting(name string, b []byte) error {
	return restoreSettingIn(SettingsDir, name, b)
}

func restoreSettingIn(dir, name string, b []byte) error {
	if !SettingAllowed(name) || len(b) > settingMax {
		return ErrWant
	}
	return writeOwnedIn(dir, name, b)
}

// writeOwnedIn replaces a file of dir atomically (no link followed), owned as dir, 0600.
func writeOwnedIn(dir, name string, b []byte) error {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	di, err := r.Stat(".")
	if err != nil {
		return err
	}
	owner, ok := di.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("maint: folder owner unknown")
	}
	tmp := name + ".heal"
	_ = r.Remove(tmp)
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	err = errors.Join(f.Chown(int(owner.Uid), int(owner.Gid)), writeAll(f, b), f.Sync(), f.Close())
	if err != nil {
		_ = r.Remove(tmp)
		return err
	}
	return r.Rename(tmp, name)
}

func writeAll(f *os.File, b []byte) error {
	_, err := f.Write(b)
	return err
}

// LoadHeal reads the heal state (an empty one when missing or not readable).
func (s FileStore) LoadHeal() HealState {
	var h HealState
	b, err := readBounded(filepath.Join(s.Dir, healName))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return HealState{}
	}
	return h
}

// SaveHeal writes the heal state (0600).
func (s FileStore) SaveHeal(h HealState) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Dir, healName), b, 0o600)
}

// LoadGood reads the good copy of a settings file.
func (s FileStore) LoadGood(name string) ([]byte, bool) {
	if !SettingAllowed(name) {
		return nil, false
	}
	b, err := readBounded(filepath.Join(s.Dir, goodDir, name))
	return b, err == nil && len(b) <= settingMax
}

// SaveGood keeps a good copy of a settings file (folder 0700, file 0600: it may hold settings
// the owner keeps private).
func (s FileStore) SaveGood(name string, b []byte) error {
	if !SettingAllowed(name) {
		return ErrWant
	}
	d := filepath.Join(s.Dir, goodDir)
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return writeAtomic(filepath.Join(d, name), b, 0o600)
}
