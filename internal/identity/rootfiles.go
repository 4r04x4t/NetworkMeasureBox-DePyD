package identity

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// The reasons of an unreadable file.
const (
	whyPermission = "permission"
	whyIO         = "io"
	whySymlink    = "symlink"
	whyNotRegular = "not_regular"
	whyLinks      = "links"
	whyOwner      = "owner"
	whyTooLarge   = "too_large"
)

// fileMode is the mode of the native file (F-04c 3.9.3 row box_uid).
const fileMode = 0o644

// RootFiles reads and writes the two files through folder handles that the caller opened from
// the path table (F-04d 4.9.6: STATE/identity for the native file, the Python entry box_uid's
// folder for Python's, B11). Names are one path part each, so no folder of the name can be a
// link; the handles themselves are the path table's (a symlinked folder is refused there).
type RootFiles struct {
	Native       *os.Root
	NativeName   string
	NativeOwners []uint32 // allowed owners of the native file (the store's user); nil or empty: none
	Python       *os.Root // nil: no Python entry on this box
	PythonName   string
	PythonOwners []uint32  // Python's service user and root (brief 3.5 step 3); nil or empty: none
	Random       io.Reader // for the temporary name

	afterLook func() // tests only: runs between the look at the name and the open
}

// ReadNative reads STATE/identity/box_uid.
func (r RootFiles) ReadNative() Read {
	return readOne(r.Native, r.NativeName, r.NativeOwners, r.afterLook)
}

// ReadPython reads Python's box_uid; it is outside input (Python's user can write its folder).
func (r RootFiles) ReadPython() Read {
	if r.Python == nil {
		return Read{State: Absent}
	}
	return readOne(r.Python, r.PythonName, r.PythonOwners, r.afterLook)
}

// readOne opens with O_RDONLY|O_NOFOLLOW|O_NONBLOCK (a FIFO cannot block the start) and checks
// on the descriptor: a regular file, one link, an allowed owner, at most 64 bytes.
func readOne(root *os.Root, name string, owners []uint32, afterLook func()) Read {
	if root == nil || name == "" || strings.ContainsRune(name, '/') {
		return Read{State: Unreadable, Reason: whyIO}
	}
	// os.Root follows a link that stays inside the folder even with O_NOFOLLOW (brief 1.4,
	// O-F04-429), so the name is looked at first and the opened file must be the one seen.
	seen, err := root.Lstat(name)
	if err != nil {
		return openFailure(err)
	}
	if seen.Mode()&fs.ModeSymlink != 0 {
		return Read{State: Unreadable, Reason: whySymlink}
	}
	if afterLook != nil {
		afterLook()
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return openFailure(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !os.SameFile(seen, info) {
		return Read{State: Unreadable, Reason: whyIO}
	}
	if why := checkInfo(info, owners); why != "" {
		return Read{State: Unreadable, Reason: why}
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	switch {
	case err != nil:
		return Read{State: Unreadable, Reason: whyIO}
	case len(data) > MaxFileBytes:
		return Read{State: Unreadable, Reason: whyTooLarge}
	}
	return Read{State: Present, Data: data}
}

func openFailure(err error) Read {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Read{State: Absent}
	case errors.Is(err, syscall.ELOOP):
		return Read{State: Unreadable, Reason: whySymlink}
	case errors.Is(err, fs.ErrPermission):
		return Read{State: Unreadable, Reason: whyPermission}
	}
	return Read{State: Unreadable, Reason: whyIO}
}

func checkInfo(info fs.FileInfo, owners []uint32) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.Mode().IsRegular():
		return whyNotRegular
	case !ok:
		return whyIO
	case uint64(st.Nlink) != 1: // Nlink is 32-bit on arm and mips
		return whyLinks
	case !slices.Contains(owners, st.Uid): // no list accepts no owner: the check is never off
		return whyOwner
	case info.Size() > MaxFileBytes:
		return whyTooLarge
	}
	return ""
}

// WriteNative writes the id atomically (F-04c 3.9.1): an own temporary name
// .<name>.<pid>.<random>.tmp created with O_EXCL|O_NOFOLLOW, mode 0644 set on the descriptor, the
// content, fsync, rename over the file, fsync of the folder. Any error after the create removes
// the temporary file and leaves the old file; a name that exists already is not this write's and
// is left alone.
func (r RootFiles) WriteNative(id string) error {
	if CheckNative(id) != "" {
		return fmt.Errorf("box id: refusing to write an id outside the native rule")
	}
	if r.Random == nil || r.Native == nil {
		return errors.New("box id: no random source or no folder")
	}
	suffix := make([]byte, 8)
	if _, err := io.ReadFull(r.Random, suffix); err != nil {
		return fmt.Errorf("box id: random source: %w", err)
	}
	tmp := "." + r.NativeName + "." + strconv.Itoa(os.Getpid()) + "." + hex.EncodeToString(suffix) + ".tmp"
	if err := writeTemp(r.Native, tmp, id+"\n"); err != nil {
		return err
	}
	if err := r.Native.Rename(tmp, r.NativeName); err != nil {
		_ = r.Native.Remove(tmp)
		return fmt.Errorf("box id: rename: %w", err)
	}
	return syncDir(r.Native)
}

// writeTemp creates the temporary file and writes it; after the create, any error removes it.
func writeTemp(root *os.Root, name, text string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, fileMode)
	if err != nil {
		return fmt.Errorf("box id: create: %w", err)
	}
	err = f.Chmod(fileMode)
	if err == nil {
		_, err = f.WriteString(text)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = root.Remove(name)
		return fmt.Errorf("box id: write: %w", err)
	}
	return nil
}

func syncDir(root *os.Root) error {
	d, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("box id: folder: %w", err)
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("box id: folder fsync: %w", err)
	}
	return nil
}
