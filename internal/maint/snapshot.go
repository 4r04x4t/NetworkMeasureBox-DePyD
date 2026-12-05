//go:build !router

package maint

import (
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The debug snapshot's copy on the FAT boot partition (Python invasive_logger.py
// _persist_snapshot): nmbd writes the redacted, size-capped snapshot into its state folder
// (fulld.SnapshotName); this helper copies it to /boot/firmware when it is newer than the copy
// there, keeping the copy before as nmb_debug_snapshot_prev.md. The file is nmbd's, so it is
// untrusted: read without following a link, a regular file of at most SnapshotMax bytes; the
// names on the card are fixed. The card is written only when /boot/firmware is a mounted FAT
// file system with room to spare (never the root file system below an unmounted folder).
const (
	SnapshotSrc     = "debug-snapshot.md"
	SnapshotMax     = 256 << 10
	BootSnapshot    = "nmb_debug_snapshot.md"
	bootSnapshotOld = "nmb_debug_snapshot_prev.md"
	msdosMagic      = 0x4d44
	bootSpare       = 8 * SnapshotMax
)

// SnapshotMirror copies Src of SrcDir to Dir.
type SnapshotMirror struct {
	SrcDir, Dir string
	// FAT reports whether dir is a mounted FAT file system with spare room; nil: fatWithRoom.
	FAT func(dir string) bool
}

// Run copies the snapshot when it is newer; false: nothing to do.
func (m SnapshotMirror) Run() (bool, error) {
	fat := m.FAT
	if fat == nil {
		fat = fatWithRoom
	}
	if !fat(m.Dir) {
		return false, nil
	}
	b, mod, err := readSnapshot(m.SrcDir)
	if err != nil || b == nil {
		return false, err
	}
	dst, err := os.OpenRoot(m.Dir)
	if err != nil {
		return false, err
	}
	defer func() { _ = dst.Close() }()
	if fi, err := dst.Lstat(BootSnapshot); err == nil && !fi.ModTime().Before(mod) {
		return false, nil
	}
	return true, replaceOn(dst, b)
}

// readSnapshot is nmbd's file and its time; nil without one.
func readSnapshot(dir string) ([]byte, time.Time, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = r.Close() }()
	f, err := r.OpenFile(SnapshotSrc, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > SnapshotMax {
		return nil, time.Time{}, errors.New("maint: the debug snapshot is not a regular file within the size limit")
	}
	b, err := io.ReadAll(io.LimitReader(f, SnapshotMax+1))
	if err == nil && len(b) > SnapshotMax {
		err = errors.New("maint: the debug snapshot grew past the size limit")
	}
	return b, fi.ModTime(), err
}

// replaceOn keeps the card's copy as the previous one and writes b in its place.
func replaceOn(dst *os.Root, b []byte) error {
	const tmp = BootSnapshot + ".tmp"
	_ = dst.Remove(tmp)
	f, err := dst.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		_ = dst.Remove(tmp)
		return err
	}
	if fi, err := dst.Lstat(BootSnapshot); err == nil && fi.Mode().IsRegular() {
		_ = dst.Rename(BootSnapshot, bootSnapshotOld)
	}
	return dst.Rename(tmp, BootSnapshot)
}

// fatWithRoom: dir is a FAT mount (its own file system) with bootSpare bytes free.
func fatWithRoom(dir string) bool {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil || st.Type != msdosMagic {
		return false
	}
	return st.Bavail*uint64(st.Bsize) >= bootSpare // #nosec G115 -- a block size is positive
}
