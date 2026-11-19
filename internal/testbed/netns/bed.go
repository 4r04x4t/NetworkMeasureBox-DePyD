package netns

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/tier"
)

// The bed's own scratch file system: a tmpfs over /dev/shm in the bed's mount namespace, mode
// 1777 so that a second user of the bed can use it too; it never reaches the host and ends with
// the bed. SmallFS and the folders of AsUser children live in it.
const (
	scratchDir  = "/dev/shm"
	scratchSize = "64m"
)

// Bed is one test's set of namespaces (5.4.1, 5.4.2).
type Bed struct {
	t         testing.TB
	cfg       config
	m         marker
	main      *Node
	nodes     map[string]*Node
	cables    int
	scratch   int
	mods      moduleSource
	allowLoad bool
	running   map[int]bool   // children the bed started and waits for itself
	spawns    sync.WaitGroup // those Waits
	mu        sync.Mutex
}

// T is the test the bed belongs to.
func (b *Bed) T() testing.TB { return b.t }

// Main is the bed's own network namespace, where the test function runs.
func (b *Bed) Main() *Node { return b.main }

// ParentFindings is what the child-side check found when the test process ran it on itself with
// the bed's marker (it must find something: 5.4.1, TestMarkerAloneNotTrusted).
func (b *Bed) ParentFindings() []string { return append([]string(nil), b.m.Parent...) }

// Users is the number of users of the bed (1 without the Users option).
func (b *Bed) Users() int { return max(b.cfg.users, 1) }

// StageOneCapEff is the effective capability set the bed had before its second execve (Users
// only; empty for a one-user bed): it must be empty (5.4.1 point 1).
func (b *Bed) StageOneCapEff() string { return b.m.Cap1 }

// newBed makes the bed in the child: the mount tree private, a fresh sysfs on /sys (before it,
// /sys/class/net lists the host's interfaces, brief 8.4), a fresh proc on /proc for the bed's PID
// namespace, the scratch tmpfs, and the bed's own network namespace as node "bed" with lo up.
func newBed(t testing.TB, cfg config, m marker) (*Bed, error) {
	allow, err := allowModuleLoad()
	if err != nil {
		return nil, err
	}
	b := &Bed{t: t, cfg: cfg, m: m, nodes: map[string]*Node{}, mods: realModules{}, allowLoad: allow, running: map[int]bool{}}
	if err := mountBed(); err != nil {
		return nil, err
	}
	if b.main, err = b.newNode(MainNode, false); err != nil {
		return nil, err
	}
	b.nodes[MainNode] = b.main
	return b, nil
}

// mountBed changes only the bed's own mount namespace.
func mountBed() error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("netns: making the mount tree private: %w", err)
	}
	if err := unix.Mount("sysfs", "/sys", "sysfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("netns: mounting a fresh sysfs: %w", err)
	}
	// The host's /proc shows the host's processes and gives this process's pid in the host's PID
	// namespace; the bed's own proc gives its own (pid 1) and its processes only (proc(5)).
	if err := unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("netns: mounting a fresh proc: %w", err)
	}
	if err := unix.Mount("nmb-bed", scratchDir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=1777,size="+scratchSize); err != nil {
		return fmt.Errorf("netns: mounting the bed's scratch tmpfs on %s: %w", scratchDir, err)
	}
	return nil
}

// allowModuleLoad reads NMB_TESTBED_ALLOW_MODULE_LOAD: unset (check modules, the box's way) or
// 1 (the PC gate's run N); anything else is an error, and so is 1 together with box mode
// (NMB_TESTBED_ON_BOX set): a box run never loads a module, whatever else its environment says.
func allowModuleLoad() (bool, error) {
	v, ok := os.LookupEnv(envModuleLoad)
	switch {
	case !ok:
		return false, nil
	case v != "1":
		return false, fmt.Errorf("netns: %s=%q: only 1 or unset", envModuleLoad, v)
	}
	if _, box := os.LookupEnv(tier.EnvOnBox); box {
		return false, fmt.Errorf("netns: %s=1 is refused in box mode (%s is set): a box run loads no module", envModuleLoad, tier.EnvOnBox)
	}
	return true, nil
}

// close ends every process still under the bed (the test fails when there was one), then the
// bed's nodes; the namespaces go when nothing holds them any more (5.4.7).
func (b *Bed) close() {
	ended, err := b.endLeftovers()
	if err != nil {
		b.t.Errorf("%v", err)
	}
	if len(ended) > 0 {
		b.t.Errorf("netns: %d processes were still running when the bed ended and were killed: %s", len(ended), procList(ended))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, n := range b.nodes {
		if name != MainNode {
			n.close()
		}
	}
	b.main.close()
}

// Node makes a new node (a network namespace with lo up), or fails the test.
func (b *Bed) Node(name string) *Node {
	b.t.Helper()
	b.mu.Lock()
	_, dup := b.nodes[name]
	b.mu.Unlock()
	if !validNodeName(name) || dup {
		b.t.Fatalf("netns: node name %q is taken or not of the form %s", name, nodeNamePattern)
		return nil
	}
	n, err := b.newNode(name, true)
	if err != nil {
		b.t.Fatalf("%v", err)
		return nil
	}
	b.mu.Lock()
	n.index = len(b.nodes)
	b.nodes[name] = n
	b.mu.Unlock()
	return n
}
