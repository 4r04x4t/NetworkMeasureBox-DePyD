package routerd

import (
	"errors"

	"nmb/internal/statefile"
)

// Labels of the run folder in errors and lines (never a path; statefile's rule).
const runLabel = "RUN"

// markerMode: the markers are read by the owner and its group (the root-run CLI reads as root).
const markerMode = 0o640

// markerMaxBytes is the bound of each marker (brief 3.4).
const markerMaxBytes = 1024

// Folder says where the run folder is and what it must be (brief 3.4; F-04c 3.9.1: the root is
// root-owned, the component's folder below it is owned by the component's user).
type Folder struct {
	Root     string            // absolute path of the run root, from the profile's path constant
	RootRule statefile.DirRule // what the root must be
	Name     string            // the component's folder below the root
	Rule     statefile.DirRule // what that folder must be; its UID owns the markers
	Ops      statefile.Ops     // nil: the real system calls
}

// errBusy marks a folder whose lock another instance holds.
var errBusy = errors.New("lock held")

// open opens the root and the component folder as checked handles and takes the folder's lock.
// Any refusal is an error; nothing is made and there is no other folder (KF-0290). tap, when
// given, sees the folder's system calls (crashfile.go).
func (f Folder) open(tap *crashTap) (*statefile.Dir, error) {
	dir, err := f.handlesWith(tap)
	if err != nil {
		return nil, err
	}
	if err := dir.TryLock(); err != nil {
		_ = dir.Close()
		if statefile.ReasonOf(err) == statefile.ReasonBusy {
			return nil, errBusy
		}
		return nil, err
	}
	return dir, nil
}

// handles opens the root and, through it, the component folder, both checked against their
// rules, and returns the folder's handle without a lock (the status client's way in). A
// socket made through this handle gets its mode at bind (sockops.go).
func (f Folder) handles() (*statefile.Dir, error) { return f.handlesWith(nil) }

// handlesWith is handles with the folder's system calls passed through tap, when given.
func (f Folder) handlesWith(tap *crashTap) (*statefile.Dir, error) {
	ops := f.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	if tap != nil {
		tap.Ops = ops
		ops = tap
	}
	root, err := statefile.OpenRootWith(withSocketMode(ops), runLabel, f.Root, f.RootRule)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Sub(f.Name, f.Rule)
}

// fileRule is the rule of the markers: the folder's owner, the group the folder gives.
func (f Folder) fileRule() statefile.FileRule {
	return statefile.FileRule{UID: f.Rule.UID, GID: statefile.AnyGroup, Mode: markerMode, MaxBytes: markerMaxBytes}
}

// refusalCode is the code of the stderr line for an error of open.
func refusalCode(err error) string {
	if errors.Is(err, errBusy) {
		return codeAlreadyRunning
	}
	return codeRunDirRefused
}

// refusalDetail names the folder by its label and the reason code; never a path or a system text.
func refusalDetail(err error) string {
	var e *statefile.Error
	if errors.Is(err, errBusy) || !errors.As(err, &e) {
		return ""
	}
	return e.File + " " + string(e.Reason)
}
