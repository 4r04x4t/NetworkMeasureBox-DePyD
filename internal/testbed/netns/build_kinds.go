package netns

import (
	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
)

// The link kinds of 5.4.2 and 5.4.3 that sit on another link or stand alone: dummy, 802.1Q VLAN
// and macvlan. Each checks its kind's module first (box mode, 5.4.7), gets a reserved MAC
// address 02:00:00:<node>:<number>:<3>, and is set up.

// kindEnd is the end number in the MAC address of a link that is not a cable end; such a link is
// numbered like a cable.
const kindEnd = 3

func (b *Bed) newEnd(n *Node, name string) nl.End {
	b.t.Helper()
	b.mu.Lock()
	b.cables++
	idx := b.cables
	b.mu.Unlock()
	if idx > maxCables || n.index > 255 {
		b.t.Fatalf("netns: more than %d cables and links or 255 nodes", maxCables)
	}
	return nl.End{Name: name, MAC: mac(reserved.MAC(n.index, idx, kindEnd))}
}

// Dummy makes a dummy link in a node and sets it up.
func (b *Bed) Dummy(n *Node, name string) {
	b.t.Helper()
	b.checkIf(name)
	b.needKind("dummy")
	if err := n.rt.AddKind(b.newEnd(n, name), "dummy"); err != nil {
		b.t.Fatalf("netns: dummy %s:%s: %v", n.name, name, err)
	}
	b.setUp(n, name, true)
}

// VLAN makes an 802.1Q VLAN link with the id (1-4094) on the node's link parent and sets it up.
func (b *Bed) VLAN(n *Node, parent, name string, id uint16) {
	b.t.Helper()
	b.checkIf(parent, name)
	b.needKind("vlan")
	if err := n.rt.AddVlan(b.newEnd(n, name), n.Link(parent).Index, id); err != nil {
		b.t.Fatalf("netns: vlan %s:%s on %s: %v", n.name, name, parent, err)
	}
	b.setUp(n, name, true)
}

// Macvlan makes a macvlan link on the node's link parent in the mode (nl.MacvlanBridge, ...)
// and sets it up.
func (b *Bed) Macvlan(n *Node, parent, name string, mode uint32) {
	b.t.Helper()
	b.checkIf(parent, name)
	b.needKind("macvlan")
	if err := n.rt.AddMacvlan(b.newEnd(n, name), n.Link(parent).Index, mode); err != nil {
		b.t.Fatalf("netns: macvlan %s:%s on %s: %v", n.name, name, parent, err)
	}
	b.setUp(n, name, true)
}
