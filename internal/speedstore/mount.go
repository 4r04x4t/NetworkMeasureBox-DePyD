package speedstore

import (
	"errors"
	"syscall"

	"nmb/internal/statefile"
)

// ErrNotMounted is the answer when the stick's folder is not on a mounted stick (brief SPD-1 R15,
// D7).
var ErrNotMounted = errors.New("speedstore: the data stick is not mounted")

// Mount says where the stick's folder is and what it must be: the folder (/mnt/nmb-data/nmb),
// the folder its device must differ from (/mnt, on the overlay), and the folder's rule (uid
// 372, mode 0700: the worker's nmb/ on the vfat stick).
type Mount struct {
	Folder, Parent string
	Rule           statefile.DirRule
	ParentRule     statefile.DirRule
	Ops            statefile.Ops // nil: the real system calls
}

// Open opens the stick's folder as a checked handle, and only when it lies on another device
// than Parent: an unmounted stick leaves an empty mount point on the flash, and nothing may be
// written there (the owner's rule: never the usage file on flash).
func (m Mount) Open() (*statefile.Dir, error) {
	ops := m.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	parentDev, err := folderDevice(ops, "MNT", m.Parent, m.ParentRule)
	if err != nil {
		return nil, errors.Join(ErrNotMounted, err)
	}
	rec := &devRecorder{Ops: ops}
	dir, err := statefile.OpenRootWith(rec, "DATA", m.Folder, m.Rule)
	if err != nil {
		return nil, errors.Join(ErrNotMounted, err)
	}
	if rec.dev == parentDev {
		_ = dir.Close()
		return nil, ErrNotMounted
	}
	return dir, nil
}

// folderDevice is the device of a checked folder.
func folderDevice(ops statefile.Ops, label, path string, rule statefile.DirRule) (uint64, error) {
	rec := &devRecorder{Ops: ops}
	dir, err := statefile.OpenRootWith(rec, label, path, rule)
	if err != nil {
		return 0, err
	}
	_ = dir.Close()
	return rec.dev, nil
}

// devRecorder keeps the device of the first fstat: the folder's own, in OpenRootWith.
type devRecorder struct {
	statefile.Ops
	dev  uint64
	seen bool
}

func (d *devRecorder) Fstat(fd int, st *syscall.Stat_t) error {
	err := d.Ops.Fstat(fd, st)
	if err == nil && !d.seen {
		d.dev, d.seen = uint64(st.Dev), true // #nosec G115 -- Dev is a device number on every arch
	}
	return err
}
