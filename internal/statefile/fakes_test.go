package statefile

import (
	"fmt"
	"sync"
	"syscall"
)

// More calls of failOps (main_test.go): fchown, read and ftruncate can fail, and a write can be
// cut short by a full disk.

func (f *failOps) Fchown(fd int, uid, gid int) error {
	if err := f.hit("fchown"); err != nil {
		return err
	}
	return f.systemOps.Fchown(fd, uid, gid)
}

func (f *failOps) Read(fd int, p []byte) (int, error) {
	if err := f.hit("read"); err != nil {
		return 0, err
	}
	return f.systemOps.Read(fd, p)
}

func (f *failOps) Ftruncate(fd int, size int64) error {
	if err := f.hit("ftruncate"); err != nil {
		return err
	}
	return f.systemOps.Ftruncate(fd, size)
}

// shortWrite is a write that a full disk cuts after half of p (ENOSPC with a count, as write(2)
// gives it to the next call).
type shortWrite struct {
	*failOps
	cut bool // the next write is cut
}

func (s *shortWrite) Write(fd int, p []byte) (int, error) {
	if !s.cut {
		return s.failOps.Write(fd, p)
	}
	s.cut = false
	n, err := s.systemOps.Write(fd, p[:len(p)/2])
	if err != nil {
		return n, err
	}
	return n, syscall.ENOSPC
}

// groupOps is a kernel that can give a file or a socket a group the test user is no member of
// (the gate's user namespace maps one group only): fchown and lchown to gid are answered without
// the system call and fstat and lstat show that group afterwards. With an owner (newOwnerOps) it
// also gives a file that owner, as root's CAP_CHOWN does (F-04c 3.9.4: root writes a bridge file
// for Python's user): fchown to uid changes the owner of the file's inode, which every later fstat
// shows, also through another descriptor. With lie, the calls answer success and change nothing;
// with keepMode, fchmod and chmod do the same for the mode. calls lists the owner, group, mode and
// rename calls in their order.
type groupOps struct {
	*failOps
	gid      int64
	uid      int64 // the owner this kernel can give, or -1
	lie      bool
	keepMode bool

	gmu   sync.Mutex
	fds   map[int]bool
	owned map[uint64]bool // inodes given the owner uid
	names map[string]bool
	calls []string
}

func newGroupOps(gid int64) *groupOps { return newOwnerOps(-1, gid) }

// newOwnerOps is groupOps that can also give the owner uid.
func newOwnerOps(uid, gid int64) *groupOps {
	return &groupOps{failOps: &failOps{}, gid: gid, uid: uid, fds: map[int]bool{}, owned: map[uint64]bool{},
		names: map[string]bool{}}
}

func (g *groupOps) record(call string) {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	g.calls = append(g.calls, call)
}

func (g *groupOps) recorded() []string {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	return append([]string(nil), g.calls...)
}

func (g *groupOps) Fchown(fd int, uid, gid int) error {
	g.record(fmt.Sprintf("fchown %d %d", uid, gid))
	fakeUID, fakeGID := g.uid >= 0 && int64(uid) == g.uid, int64(gid) == g.gid
	realUID, realGID := uid, gid
	if fakeUID {
		realUID = -1
	}
	if fakeGID {
		realGID = -1
	}
	if err := g.failOps.Fchown(fd, realUID, realGID); err != nil {
		return err
	}
	var st syscall.Stat_t
	if err := g.failOps.Fstat(fd, &st); err != nil {
		return err
	}
	g.gmu.Lock()
	defer g.gmu.Unlock()
	if fakeGID {
		g.fds[fd] = !g.lie
	}
	if fakeUID && !g.lie {
		g.owned[st.Ino] = true
	}
	return nil
}

func (g *groupOps) Fchmod(fd int, mode uint32) error {
	g.record(fmt.Sprintf("fchmod %#o", mode))
	if g.keepMode {
		return nil
	}
	return g.failOps.Fchmod(fd, mode)
}

func (g *groupOps) Fstat(fd int, st *syscall.Stat_t) error {
	if err := g.failOps.Fstat(fd, st); err != nil {
		return err
	}
	g.gmu.Lock()
	defer g.gmu.Unlock()
	if g.fds[fd] {
		st.Gid = uint32(g.gid) // #nosec G115 -- the test's made-up gid fits uint32
	}
	if g.owned[st.Ino] {
		st.Uid = uint32(g.uid) // #nosec G115 -- the test's made-up uid fits uint32
	}
	return nil
}

func (g *groupOps) Close(fd int) error {
	g.gmu.Lock()
	delete(g.fds, fd)
	g.gmu.Unlock()
	return g.failOps.Close(fd)
}

func (g *groupOps) Renameat(dirfd int, from, to string) error {
	g.record("renameat")
	return g.failOps.Renameat(dirfd, from, to)
}

func (g *groupOps) Lchown(name string, uid, gid int) error {
	g.record(fmt.Sprintf("lchown %d %d", uid, gid))
	if int64(gid) != g.gid {
		return g.failOps.Lchown(name, uid, gid)
	}
	g.gmu.Lock()
	defer g.gmu.Unlock()
	g.names[name] = !g.lie
	return nil
}

func (g *groupOps) Chmod(name string, mode uint32) error {
	g.record(fmt.Sprintf("chmod %#o", mode))
	if g.keepMode {
		return nil
	}
	return g.failOps.Chmod(name, mode)
}

func (g *groupOps) Lstat(name string, st *syscall.Stat_t) error {
	if err := g.failOps.Lstat(name, st); err != nil {
		return err
	}
	g.gmu.Lock()
	defer g.gmu.Unlock()
	if g.names[name] {
		st.Gid = uint32(g.gid) // #nosec G115 -- the test's made-up gid fits uint32
	}
	return nil
}

func (g *groupOps) Rename(from, to string) error {
	g.record("rename")
	if err := g.failOps.Rename(from, to); err != nil {
		return err
	}
	g.gmu.Lock()
	defer g.gmu.Unlock()
	g.names[to] = g.names[from]
	delete(g.names, from)
	return nil
}
