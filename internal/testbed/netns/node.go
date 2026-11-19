package netns

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"runtime"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/nl"
)

// nodeNamePattern is the form of a node name.
const nodeNamePattern = `^[a-z][a-z0-9-]{0,14}$`

// MainNode is the name of the bed's own network namespace.
const MainNode = "bed"

// Node is a network namespace of the bed, held by an open descriptor (5.4.2). Code runs in it
// with Do, on a locked OS thread of its own; its rtnetlink socket was opened inside it.
type Node struct {
	bed   *Bed
	name  string
	index int
	fd    int
	rt    *nl.Conn
}

// Name is the node's name.
func (n *Node) Name() string { return n.name }

// FD is the descriptor of the node's network namespace, for setns(2) or a backend bound to
// another namespace (F-04d 4.0.8). It stays the bed's; do not close it.
func (n *Node) FD() int { return n.fd }

// Do runs fn with the calling goroutine's work moved into the node: on a new goroutine locked to
// its OS thread, which joins the node with setns and joins the bed's namespace again afterwards.
// Sockets fn opens belong to the node for their whole life. If the thread cannot go back, it is
// never unlocked, so Go ends it with its goroutine and no other code runs in the wrong namespace.
func (n *Node) Do(fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := unix.Setns(n.fd, unix.CLONE_NEWNET); err != nil {
			done <- fmt.Errorf("netns: joining node %s: %w", n.name, err)
			return
		}
		err := fn()
		if back := unix.Setns(n.bed.main.fd, unix.CLONE_NEWNET); back != nil {
			done <- fmt.Errorf("netns: leaving node %s: %w", n.name, back)
			return
		}
		runtime.UnlockOSThread()
		done <- err
	}()
	return <-done
}

// newNode makes a network namespace on a locked thread with unshare(CLONE_NEWNET), keeps a
// descriptor of it, opens its rtnetlink socket, sets lo up and the ICMP datagram range, and
// takes the thread back to the bed's namespace (main is nil for the bed's own namespace).
func (b *Bed) newNode(name string, fresh bool) (*Node, error) {
	n := &Node{bed: b, name: name, index: len(b.nodes) + 1, fd: -1}
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if fresh {
			if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
				done <- fmt.Errorf("netns: new network namespace for %s: %w", name, err)
				return
			}
		}
		err := n.open(b.cfg)
		if fresh && b.main != nil {
			if back := unix.Setns(b.main.fd, unix.CLONE_NEWNET); back != nil {
				done <- fmt.Errorf("netns: back from %s: %w", name, back)
				return
			}
		}
		runtime.UnlockOSThread()
		done <- err
	}()
	if err := <-done; err != nil {
		n.close()
		return nil, err
	}
	return n, nil
}

// open runs on the node's thread: descriptor, rtnetlink socket, lo up, ping_group_range.
func (n *Node) open(cfg config) error {
	fd, err := unix.Open(procThreadSelfNet, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("netns: %w", err)
	}
	n.fd = fd
	if n.rt, err = nl.Dial(unix.NETLINK_ROUTE); err != nil {
		return err
	}
	lo, err := n.rt.LinkByName("lo")
	if err != nil {
		return err
	}
	if err := n.rt.SetUp(lo.Index, true); err != nil {
		return err
	}
	// No IPv6 link-local addresses on new links, so a link makes no traffic by itself (DAD,
	// router solicitations, MLD reports) and a quiet cable's counters stay at zero; a test adds
	// its IPv6 addresses explicitly. A kernel without IPv6 has no such file.
	if err := writeSysctl("net/ipv6/conf/default/addr_gen_mode", "1"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if cfg.noICMP {
		return nil
	}
	// A fresh namespace has ping_group_range "1 0" (off), so datagram ICMP fails with EACCES;
	// it also governs ICMPv6 datagram sockets (5.4.2; icmp(7)). The range is the bed's mapped
	// gids, 0 to users-1 (planUsers maps exactly that many); the kernel refuses a gid that is
	// not mapped with EINVAL.
	return writeSysctl("net/ipv4/ping_group_range", pingGroupRange(cfg))
}

// pingGroupRange is the node's ping_group_range: the bed's gids 0 to users-1.
func pingGroupRange(cfg config) string { return fmt.Sprintf("0 %d", max(cfg.users, 1)-1) }

func (n *Node) close() {
	if n.rt != nil {
		_ = n.rt.Close()
	}
	if n.fd >= 0 {
		_ = unix.Close(n.fd)
	}
}

// sysctlPattern is the form of a sysctl path under /proc/sys.
const sysctlPattern = `^(net|user)/[a-z0-9_./-]{1,100}$`

// writeSysctl writes a net.* or user.* sysctl of the calling thread's namespaces.
func writeSysctl(path, value string) error {
	if !regexp.MustCompile(sysctlPattern).MatchString(path) || regexp.MustCompile(`\.\.`).MatchString(path) {
		return fmt.Errorf("netns: sysctl %q is not a net/ or user/ path", path)
	}
	f, err := os.OpenFile("/proc/sys/"+path, os.O_WRONLY|os.O_TRUNC, 0) // #nosec G304 -- a net/ or user/ name under /proc/sys, checked above
	if err != nil {
		return fmt.Errorf("netns: sysctl %s: %w", path, err)
	}
	if _, err := f.WriteString(value + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("netns: sysctl %s=%s: %w", path, value, err)
	}
	return f.Close()
}

// Sysctl writes a net.* (or user.*) sysctl in the node, for example "net/ipv4/ip_forward".
func (n *Node) Sysctl(path, value string) {
	n.bed.t.Helper()
	if err := n.Do(func() error { return writeSysctl(path, value) }); err != nil {
		n.bed.t.Fatalf("%v", err)
	}
}

// Links lists the node's links by netlink.
func (n *Node) Links() []nl.Link {
	n.bed.t.Helper()
	l, err := n.rt.Links()
	if err != nil {
		n.bed.t.Fatalf("netns: links of %s: %v", n.name, err)
	}
	return l
}

// Link reads one link of the node.
func (n *Node) Link(name string) nl.Link {
	n.bed.t.Helper()
	l, err := n.rt.LinkByName(name)
	if err != nil {
		n.bed.t.Fatalf("netns: link %s of %s: %v", name, n.name, err)
	}
	return l
}

// Routes lists the node's routes of a family (unix.AF_INET, unix.AF_INET6) by netlink.
func (n *Node) Routes(family uint8) []nl.RouteInfo {
	n.bed.t.Helper()
	r, err := n.rt.Routes(family)
	if err != nil {
		n.bed.t.Fatalf("netns: routes of %s: %v", n.name, err)
	}
	return r
}

// validNodeName checks a new node's name.
func validNodeName(name string) bool { return regexp.MustCompile(nodeNamePattern).MatchString(name) }
