package speedstore

import (
	"errors"
	"syscall"

	"nmb/internal/statefile"
)

// ErrNotMounted is the answer when the stick's folder is not on a mounted stick (brief SPD-1
// R15, D7).
var ErrNotMounted = errors.New("speedstore: the data stick is not mounted")

// MsdosSuperMagic is the file system type of a vfat mount (MSDOS_SUPER_MAGIC, linux/magic.h).
const MsdosSuperMagic = 0x4d44

// TmpfsMagic is the file system type of a tmpfs mount (TMPFS_MAGIC, linux/magic.h): the router
// image's RAM data store when no stick is plugged (package RTIMG).
const TmpfsMagic = 0x01021994

// FSTypeUnchecked in Mount.FSType skips the file system check. It is for tests and the trace
// helper (the PC has no vfat stick) only: cmd/nmbd's source test refuses it in the product. A
// zero FSType is a refusal, never "unchecked" (round 3, N1: a missing field must fail closed).
const FSTypeUnchecked int64 = -1

// Mount says where the stick's folder is and what it must be (round 2, F6): the parent (/mnt,
// on the overlay), the mount point below it (nmb-data, opened without following a link), the
// folder on the stick (nmb, uid 372, 0700, made by the image's worker), and the file system the
// folder must be on. Each part is opened through the one before with O_NOFOLLOW (statefile's Sub).
type Mount struct {
	Parent     string
	ParentRule statefile.DirRule
	Point      string // one name below Parent
	PointRule  statefile.DirRule
	Folder     string // one name below Point
	Rule       statefile.DirRule
	// FSType is the folder's file system type (MsdosSuperMagic); 0 refuses every folder;
	// FSTypeUnchecked skips the check (tests only).
	FSType int64
	// AltFSType is a second file system type the folder may be on (0: none). It never widens
	// FSTypeUnchecked and is not checked when FSType is 0.
	AltFSType int64
	Ops       statefile.Ops               // nil: the real system calls
	Statfs    func(fd int) (int64, error) // nil: fstatfs(2)
}

// Open opens the stick's folder as a checked handle, and only when it lies on another device
// than Parent and on the file system FSType: an unmounted stick leaves an empty mount point on
// the flash, and nothing may be written there (the owner's rule: never the usage file on flash).
func (m Mount) Open() (*statefile.Dir, error) {
	ops := m.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	rec := &devRecorder{Ops: ops, statfs: m.Statfs}
	if rec.statfs == nil {
		rec.statfs = fstatfsType
	}
	root, err := statefile.OpenRootWith(rec, "MNT", m.Parent, m.ParentRule)
	if err != nil {
		return nil, errors.Join(ErrNotMounted, err)
	}
	defer func() { _ = root.Close() }()
	point, err := root.Sub(m.Point, m.PointRule)
	if err != nil {
		return nil, errors.Join(ErrNotMounted, err)
	}
	defer func() { _ = point.Close() }()
	dir, err := point.Sub(m.Folder, m.Rule)
	if err != nil {
		return nil, errors.Join(ErrNotMounted, err)
	}
	if len(rec.devs) != 3 || rec.devs[2] == rec.devs[0] || !m.fsTypeOK(rec.fsType) {
		_ = dir.Close()
		return nil, ErrNotMounted
	}
	return dir, nil
}

// fsTypeOK: the folder's file system is one of those wanted; a Mount without FSType takes none.
func (m Mount) fsTypeOK(got int64) bool {
	if m.FSType == FSTypeUnchecked {
		return true
	}
	return m.FSType != 0 && got != 0 && (got == m.FSType || got == m.AltFSType)
}

// fstatfsType is the file system type of a descriptor.
func fstatfsType(fd int) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(fd, &st); err != nil {
		return 0, err
	}
	return int64(st.Type), nil
}

// devRecorder keeps the device of every folder fstat (parent, mount point, folder) and the file
// system type of the last one.
type devRecorder struct {
	statefile.Ops
	statfs func(fd int) (int64, error)
	devs   []uint64
	fsType int64
}

func (d *devRecorder) Fstat(fd int, st *syscall.Stat_t) error {
	err := d.Ops.Fstat(fd, st)
	if err != nil {
		return err
	}
	d.devs = append(d.devs, uint64(st.Dev)) // #nosec G115 -- Dev is a device number on every arch
	if t, serr := d.statfs(fd); serr == nil {
		d.fsType = t
	} else {
		d.fsType = 0
	}
	return nil
}
