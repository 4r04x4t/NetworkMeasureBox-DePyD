package secret

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Owner is who must own the file and its folder (root on the router; the tests' own user).
type Owner struct{ UID, GID uint32 }

const (
	// fileMode is the mode the file is written with; a read refuses any group or other bit.
	fileMode         = 0o600
	groupOthers      = 0o077
	groupOthersWrite = 0o022
	folderFlags      = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	readFlags        = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC | syscall.O_NOCTTY
	tmpSuffix        = ".new"
)

// Read reads and parses the file at path: the folder and the file are opened without following
// a link and checked on their descriptors (the folder is the owner's and not writable by group
// or others; the file is regular, has one name, is the owner's, has no group or other bit and
// at most MaxBytes).
func Read(path string, o Owner) (Settings, Reason) {
	data, why := ReadBytes(path, o, MaxBytes, groupOthers)
	if why != "" {
		return Settings{}, why
	}
	defer clear(data)
	return Parse(data)
}

// ReadBytes reads a file of at most limit bytes under the same checks; refuse is the set of
// mode bits the file may not have (the secret: every group and other bit).
func ReadBytes(path string, o Owner, limit int, refuse uint32) ([]byte, Reason) {
	dfd, err := syscall.Open(filepath.Dir(path), folderFlags, 0)
	if err != nil {
		return nil, openReason(err)
	}
	defer func() { _ = syscall.Close(dfd) }()
	if why := check(dfd, o, syscall.S_IFDIR, groupOthersWrite, 0); why != "" {
		return nil, why
	}
	fd, err := syscall.Openat(dfd, filepath.Base(path), readFlags, 0)
	if err != nil {
		return nil, openReason(err)
	}
	f := os.NewFile(uintptr(fd), "secret") // #nosec G115 -- a descriptor fits uintptr
	defer func() { _ = f.Close() }()
	if why := check(fd, o, syscall.S_IFREG, refuse, int64(limit)); why != "" {
		return nil, why
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	switch {
	case err != nil:
		clear(data)
		return nil, ReasonIO
	case len(data) > limit:
		clear(data)
		return nil, ReasonOversized
	}
	return data, ""
}

func openReason(err error) Reason {
	switch {
	case errors.Is(err, syscall.ENOENT):
		return ReasonMissing
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENOTDIR):
		return ReasonNotRegular
	}
	return ReasonIO
}

// check is the fstat check of an open folder or file; "" when it passes. limit 0: no size rule.
func check(fd int, o Owner, kind, refuse uint32, limit int64) Reason {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return ReasonIO
	}
	switch {
	case st.Mode&syscall.S_IFMT != kind:
		return ReasonNotRegular
	case kind == syscall.S_IFREG && st.Nlink != 1:
		return ReasonNotRegular
	case st.Uid != o.UID:
		return ReasonWrongOwner
	case st.Mode&refuse != 0:
		return ReasonMode
	case limit > 0 && st.Size > limit:
		return ReasonOversized
	}
	return ""
}

// ReadInput reads the lines of --set-secret from in (never an argument, never a terminal) and
// returns the bytes to store, ending in a line feed, once they parse. The caller clears them.
func ReadInput(in io.Reader, terminal bool) ([]byte, Reason) {
	if terminal {
		return nil, ReasonTerminal
	}
	data, err := io.ReadAll(io.LimitReader(in, MaxBytes+1))
	if err != nil {
		clear(data)
		return nil, ReasonIO
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	s, why := Parse(data)
	s.Token.Wipe()
	if why != "" {
		clear(data)
		return nil, why
	}
	return data, ""
}

// Write replaces the file at path with content atomically, owned by o with mode 0600 (brief D2;
// the pattern of S-01r's login file): a new file next to it made with O_EXCL and O_NOFOLLOW,
// owner and mode set on the descriptor, written and synced, renamed over path, the folder
// synced. A stale temporary file of an interrupted run is removed first (a link there is
// removed, never followed).
func Write(path string, content []byte, o Owner) Reason {
	tmp := path + tmpSuffix
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return writeReason(err)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, fileMode) // #nosec G304 -- next to the secret file the profile names; O_EXCL, no link followed
	if err != nil {
		return writeReason(err)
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
		return writeReason(err)
	}
	return writeReason(syncDir(filepath.Dir(path)))
}

func fill(f *os.File, content []byte, o Owner) error {
	if err := f.Chown(int(o.UID), int(o.GID)); err != nil {
		return err
	}
	if err := f.Chmod(fileMode); err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		return err
	}
	return f.Sync()
}

// Remove removes the file (--clear-secret); a file that is not there is no error.
func Remove(path string) Reason {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return writeReason(err)
	}
	return writeReason(syncDir(filepath.Dir(path)))
}

func syncDir(dir string) error {
	d, err := os.Open(dir) // #nosec G304 -- the secret file's folder, opened to sync it
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// writeReason: a refused permission is not_root, any other failure write_failed.
func writeReason(err error) Reason {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, os.ErrPermission):
		return ReasonNotRoot
	}
	return ReasonWriteFailed
}
