package speedconf

import (
	"errors"
	"os"
	"syscall"

	"nmb/internal/statefile"
)

// Opening the file with the reading rules of F-04a 3.4.2 and D4, by descriptor: the folder with
// O_DIRECTORY|O_NOFOLLOW and fstat (a folder of the owner, not writable by group or others), the
// file below it with openat O_NOFOLLOW|O_NONBLOCK and fstat (regular, one link, the owner, not
// writable by group or others, at most 1 MiB). The checks are statefile's (the same reasons);
// only the read is a stream here, so that a file at the limit is never held whole (F7).

const (
	groupOthersWrite = 0o022
	folderFlags      = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	fileFlags        = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC | syscall.O_NOCTTY
	// reasonWritable: the folder or the file may be changed by someone else.
	reasonWritable = "writable_by_others"
)

// openConf opens the file, or says why not (state missing or unreadable, with a reason).
func openConf(src Source) (*os.File, State, string) {
	dfd, err := syscall.Open(src.Folder, folderFlags, 0)
	if err != nil {
		state, reason := openState(err)
		return nil, state, reason
	}
	defer func() { _ = syscall.Close(dfd) }()
	if reason := checkFD(dfd, src.Owner, syscall.S_IFDIR); reason != "" {
		return nil, StateUnreadable, reason
	}
	fd, err := syscall.Openat(dfd, FileName, fileFlags, 0)
	if err != nil {
		state, reason := openState(err)
		return nil, state, reason
	}
	if reason := checkFD(fd, src.Owner, syscall.S_IFREG); reason != "" {
		_ = syscall.Close(fd)
		return nil, StateUnreadable, reason
	}
	return os.NewFile(uintptr(fd), FileName), StateOK, "" // #nosec G115 -- a descriptor fits uintptr
}

// openState is the state of a failed open: missing for ENOENT, else unreadable with its reason.
func openState(err error) (State, string) {
	switch {
	case errors.Is(err, syscall.ENOENT):
		return StateMissing, ""
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENOTDIR):
		return StateUnreadable, string(statefile.ReasonNotRegular)
	}
	return StateUnreadable, string(statefile.ReasonIO)
}

// checkFD is the fstat check of an open folder or file; "" when it passes.
func checkFD(fd int, owner uint32, kind uint32) string {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return string(statefile.ReasonIO)
	}
	switch {
	case st.Mode&syscall.S_IFMT != kind:
		return string(statefile.ReasonNotRegular)
	case kind == syscall.S_IFREG && st.Nlink != 1:
		return string(statefile.ReasonNotRegular)
	case st.Uid != owner:
		return string(statefile.ReasonWrongOwner)
	case st.Mode&groupOthersWrite != 0:
		return reasonWritable
	case st.Size > maxFileBytes && kind == syscall.S_IFREG:
		return string(statefile.ReasonOversized)
	}
	return ""
}
