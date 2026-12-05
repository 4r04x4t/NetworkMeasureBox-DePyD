package config

import (
	"errors"
	"io"
	"os"
	"slices"
	"syscall"
)

// The boot partition's settings file as a person puts it on the SD card (package MISCGAPS b;
// F-04a 3.7, 3.8.1: the boot copy is untrusted input). The store's package is the one that
// names and writes nmb.conf files (T-30, spec/files/openers.json), so the root action of the
// import (nmb-maint-apply) reads and retires the card's file here: FileName in one of the
// folders the caller's path table gives (BootFiles.Dirs), a regular file, no link followed, at
// most max bytes; retired by a rename next to itself, so it is never taken twice. No other
// path is taken (F-04 a.6).

// The retired file's suffixes.
const (
	bootSuffixImported = ".imported"
	bootSuffixRefused  = ".refused"
)

// ErrBootFile is a card file outside the given folders, not a regular file or too large.
var ErrBootFile = errors.New("config: the boot settings file is not a regular file of the allowed size in a given folder")

// BootFiles reads and retires the card's file (BootNames) in its folders, in the order given.
type BootFiles struct{ Dirs []string }

// IniFileName is Python's other drive file name (config.py DRIVE_CONFIG_LOCATIONS): read with
// the same rules, after FileName (package GAPS-LAST; owner 2026-12-05: from /boot/firmware only,
// which is the caller's Dirs).
const IniFileName = "nmb.ini"

// BootNames are the card file's names, in the order looked for.
func BootNames() []string { return []string{FileName, IniFileName} }

// path is name, one of BootNames, in dir, one of Dirs.
func (b BootFiles) path(dir, name string) (string, error) {
	if !slices.Contains(b.Dirs, dir) || !slices.Contains(BootNames(), name) {
		return "", ErrBootFile
	}
	return dir + "/" + name, nil
}

// Read reads name (one of BootNames) in dir: os.ErrNotExist when there is none.
func (b BootFiles) Read(dir, name string, max int) ([]byte, error) {
	path, err := b.path(dir, name)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > int64(max) {
		return nil, ErrBootFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- FileName in a given folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err == nil && len(data) > max {
		return nil, ErrBootFile
	}
	return data, err
}

// Retire renames name (one of BootNames) in dir to .imported (taken) or .refused.
func (b BootFiles) Retire(dir, name string, imported bool) error {
	path, err := b.path(dir, name)
	if err != nil {
		return err
	}
	to := path + bootSuffixRefused
	if imported {
		to = path + bootSuffixImported
	}
	return os.Rename(path, to)
}
