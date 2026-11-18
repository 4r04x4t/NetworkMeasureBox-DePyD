package statefile_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
)

// noSpace is a fake from outside the package, as F-06's fakesys.FailFS is: it wraps the real
// calls and fails the first fsync of a file with ENOSPC.
type noSpace struct {
	statefile.Ops
	fsyncs int
}

func (n *noSpace) Fsync(fd int) error {
	n.fsyncs++
	if n.fsyncs == 1 {
		return syscall.ENOSPC
	}
	return n.Ops.Fsync(fd)
}

// K-d10 (F-04d 4.9.2, review round 1): the system calls are a documented seam another package
// can wrap, to fail or record a chosen call: a folder opened through OpenRootWith, and every
// folder below it, uses the given Ops.
func TestOpsSeamFromOutside(t *testing.T) {
	p := host.Layout(t)
	state, err := p.Dir(host.RootState)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(state, "speed"), 0o750); err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits uint32
	ops := &noSpace{Ops: statefile.SystemOps()}
	root, err := statefile.OpenRootWith(ops, "STATE", state, statefile.DirRule{UID: me, GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	d, err := root.Sub("speed", statefile.DirRule{UID: me, GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	r := statefile.FileRule{UID: me, GID: statefile.AnyGroup, Mode: 0o600, MaxBytes: 64}
	err = d.WriteAtomic("box.json", []byte("{}"), r)
	if statefile.ReasonOf(err) != statefile.ReasonIO || !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("a failing fsync through the seam: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "speed", "box.json")); !os.IsNotExist(err) {
		t.Fatal("the write that failed left the file")
	}
	if _, err := statefile.OpenRootWith(nil, "STATE", state, statefile.DirRule{UID: me}); err == nil {
		t.Fatal("a root without system calls was opened")
	}
}
