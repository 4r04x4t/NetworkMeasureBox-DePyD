package statefile

import (
	"errors"
	"syscall"
)

// Open flags of the file operations (brief 3.11.4).
const (
	createFlags = syscall.O_WRONLY | syscall.O_CREAT | syscall.O_EXCL | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	readFlags   = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK | syscall.O_NOCTTY
	appendFlags = syscall.O_WRONLY | syscall.O_APPEND | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK |
		syscall.O_NOCTTY // O_CREAT|O_EXCL added when the file is missing
	// tempMode is the mode a temporary file is created with, before fchmod sets the row's mode.
	tempMode uint32 = 0o600
)

// MaxFileBytes is the largest max_bytes a rule or a register row may give (16 GiB): above every
// file the contracts name (a backup of at most 2 GiB + 64 MiB, F-04b 3.12; an update upload of
// 1 GiB, F-04e 4.15), and far enough from the int64 limit that a limit plus one never overflows
// (review round 2, gate minor 1: max_bytes MaxInt64 made the read's buffer size negative).
const MaxFileBytes int64 = 16 << 30

// FileRule is what a file must be, from its row of the file register (F-04c 3.9.3,
// spec/files/registry.json) with the owner and group resolved by P-10's wiring.
type FileRule struct {
	UID          uint32 // the owner: a read expects it, a write sets it (fchown) and checks it
	GID          int64  // the group a write sets; AnyGroup: the group the folder gives
	Mode         uint32 // the exact mode a write sets: permission bits only, never writable by others
	MaxBytes     int64  // the row's max_bytes (O-F04-047), from 1 to MaxFileBytes
	AbsentNormal bool   // the row's absent_normal: a missing file is an info line (O-F04-345)
}

func (r FileRule) checkRead() error {
	if r.MaxBytes <= 0 || r.MaxBytes > MaxFileBytes {
		return errors.New("max_bytes must be from 1 to 16 GiB")
	}
	return nil
}

func (r FileRule) checkWrite() error {
	if err := r.checkRead(); err != nil {
		return err
	}
	if r.Mode == 0 || r.Mode&^0o777 != 0 || r.Mode&othersWrite != 0 {
		return errors.New("a file mode must be set, without setuid, setgid or sticky bits, and not writable by others")
	}
	return nil
}

// WriteAtomic replaces name with data (F-04c 3.9.1; brief 3.11.4): a new temporary name
// ".<name>.<pid>.<16 hex>.tmp" created with O_CREAT|O_EXCL|O_NOFOLLOW|O_CLOEXEC, the data
// written, the rule's owner, group and exact mode set on the open descriptor (fchown, fchmod: the
// umask and a setgid folder change what open(2) gives, O-F04-344; a root writer gives a bridge
// file Python's owner, F-04c 3.9.4) and checked with fstat, fsync, a rename over name inside the
// folder, and fsync of the folder on a persistent root. A failed step removes the temporary file
// and keeps the old one. A link at name is replaced, never followed. So a written file always
// passes a strict Read with the same rule: a writer that may not give the file the rule's owner
// (a service user writing for another user) is refused with ReasonBadMode, never left with its
// own uid.
func (d *Dir) WriteAtomic(name string, data []byte, r FileRule) error {
	return d.use("write", name, func(dirfd int) error {
		if err := r.checkWrite(); err != nil {
			return &Error{Op: "write", File: d.file(name), Reason: ReasonBadRule, Err: err}
		}
		if int64(len(data)) > r.MaxBytes {
			return &Error{Op: "write", File: d.file(name), Reason: ReasonOversized}
		}
		tmp, fd, err := d.createTemp(dirfd, name)
		if err != nil {
			return err
		}
		defer d.release(tmp)
		err = d.fillTemp(fd, name, data, r)
		if cerr := d.ops.Close(fd); err == nil && cerr != nil {
			err = &Error{Op: "write", File: d.file(name), Reason: ReasonIO, Err: cerr}
		}
		if err == nil {
			if rerr := d.ops.Renameat(dirfd, tmp, name); rerr != nil {
				err = &Error{Op: "write", File: d.file(name), Reason: openReason(rerr), Err: rerr}
			}
		}
		if err != nil {
			_ = d.ops.Unlinkat(dirfd, tmp)
			return err
		}
		return d.syncFolder(dirfd, "write", name)
	})
}

// createTemp makes the temporary file, held (Dir.hold) until the caller releases it. A taken name
// (EEXIST, also for a planted link) is refused, never opened.
func (d *Dir) createTemp(dirfd int, name string) (string, int, error) {
	var rnd [tempRandBytes]byte
	if err := d.ops.Random(rnd[:]); err != nil {
		return "", -1, &Error{Op: "write", File: d.file(name), Reason: ReasonIO, Err: err}
	}
	tmp := tempName(name, d.ops.Pid(), rnd)
	d.hold(tmp) // before the name exists: a Sweep meanwhile leaves it
	fd, err := d.ops.Openat(dirfd, tmp, createFlags, tempMode)
	if err != nil {
		d.release(tmp)
		return "", -1, &Error{Op: "write", File: d.file(name), Reason: openReason(err), Err: err}
	}
	return tmp, fd, nil
}

// fillTemp writes the data, sets the group and the mode, checks them and syncs the file.
func (d *Dir) fillTemp(fd int, name string, data []byte, r FileRule) error {
	fail := func(reason Reason, err error) error {
		return &Error{Op: "write", File: d.file(name), Reason: reason, Err: err}
	}
	if err := writeAll(d.ops, fd, data); err != nil {
		return fail(ReasonIO, err)
	}
	if _, reason, err := d.setModeAndGroup(fd, r); reason != "" {
		return fail(reason, err)
	}
	if err := d.ops.Fsync(fd); err != nil {
		return fail(ReasonIO, err)
	}
	return nil
}

// setModeAndGroup gives an open file the rule's owner and group (fchown(uid, gid), gid -1 for
// AnyGroup: the creator's uid is the writer's, which is not the rule's owner when root writes for
// a service user, F-04c 3.9.4, and a setgid folder gives new files its own group) and exact mode
// (fchmod after fchown, which may clear mode bits: the umask reduces what open(2) gives), then
// checks all three with fstat on the same descriptor (O-F04-344); it returns the file's size.
// For the writer's own file the fchown of its own uid changes nothing and needs no privilege.
func (d *Dir) setModeAndGroup(fd int, r FileRule) (int64, Reason, error) {
	gid := -1
	if r.GID != AnyGroup {
		gid = int(r.GID)
	}
	if err := d.ops.Fchown(fd, int(r.UID), gid); err != nil {
		return 0, ReasonBadMode, err
	}
	if err := d.ops.Fchmod(fd, r.Mode); err != nil {
		return 0, ReasonBadMode, err
	}
	var st syscall.Stat_t
	if err := d.ops.Fstat(fd, &st); err != nil {
		return 0, ReasonIO, err
	}
	switch {
	case st.Uid != r.UID:
		return 0, ReasonBadMode, errors.New("the owner is not the rule's")
	case st.Mode&permBits != r.Mode:
		return 0, ReasonBadMode, errors.New("the mode is not the rule's")
	case r.GID != AnyGroup && int64(st.Gid) != r.GID:
		return 0, ReasonBadMode, errors.New("the group is not the rule's")
	}
	return st.Size, "", nil
}

// syncFolder makes a rename durable on a persistent root. When it fails, the new file is in
// place but its durability is not known: the error says so.
func (d *Dir) syncFolder(dirfd int, op, name string) error {
	if !d.rule.Persistent {
		return nil
	}
	if err := d.ops.Fsync(dirfd); err != nil {
		return &Error{Op: op, File: d.file(name), Reason: ReasonIO, Err: err}
	}
	return nil
}

// writeAll writes p with as many write calls as the kernel needs (a regular file takes it in
// one call; a short write is continued).
func writeAll(ops Ops, fd int, p []byte) error {
	for len(p) > 0 {
		n, err := ops.Write(fd, p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return syscall.EIO
		}
		p = p[n:]
	}
	return nil
}

// Remove unlinks name (unlinkat: a link is removed itself, never followed; a folder is not
// removed). A missing name is ReasonMissing.
func (d *Dir) Remove(name string) error {
	return d.use("remove", name, func(dirfd int) error {
		if err := d.ops.Unlinkat(dirfd, name); err != nil {
			return &Error{Op: "remove", File: d.file(name), Reason: openReason(err), Err: err}
		}
		return d.syncFolder(dirfd, "remove", name)
	})
}
