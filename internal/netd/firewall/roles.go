// Package firewall is the firewall controller of nmb-netd (brief N-02 5.1-5.6, part N-02b):
// link roles from the kernel facts, the per-mode model (standalone and bridge: nmb_guard and
// nmb_host; router mode comes with N-03), apply and verify through platform/linux/nft, and
// the owner's access. It applies nothing unless [firewall] enforce is on, and it never closes
// the links the owner is connected over (orchestrator 2026-12-03): when it cannot tell them,
// it refuses to enforce and says so.
package firewall

import (
	"sort"

	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

// Roles of brief N-02 5.1 that standalone mode uses.
const (
	RoleLoopback = "loopback"
	RoleUplink   = "uplink"
	RoleForeign  = "foreign"
	RoleUnknown  = "unknown"
)

// Link is one link with its role.
type Link struct {
	Index int32
	Name  string
	Role  string
}

const arphrdLoopback = 772

// Roles gives every link of the snapshot exactly one role (N02-R02), sorted by index.
func Roles(s *rtnl.Snapshot) []Link {
	out := make([]Link, 0, len(s.Links))
	for _, l := range s.Links {
		out = append(out, Link{Index: l.Index, Name: l.Name, Role: role(s, l)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

func role(s *rtnl.Snapshot, l rtnl.Link) string {
	switch {
	case !nft.ValidName(l.Name):
		return RoleUnknown // never rendered: nothing is open for it (T-IFNAME-1)
	case l.ARPType == arphrdLoopback:
		return RoleLoopback
	case foreign(s, l):
		return RoleForeign
	}
	switch l.Kind {
	case "", "bridge", "bond", "vlan", "macvlan":
		return RoleUplink // a physical port or a bridge with one: untrusted (default deny)
	}
	return RoleUnknown // tunnels and links NMB did not make (5.1): as an untrusted uplink
}

// foreign is a link another manager made that stays inside the host (5.1): a veth, a dummy,
// or a bridge without a physical member, not NMB's, without a default route.
func foreign(s *rtnl.Snapshot, l rtnl.Link) bool {
	if l.Owned() || hasDefault(s, l.Index) {
		return false
	}
	switch l.Kind {
	case "veth", "dummy":
		return true
	case "bridge":
		for _, m := range s.Links {
			if m.Master == l.Index && m.Kind == "" {
				return false
			}
		}
		return true
	}
	return false
}

func hasDefault(s *rtnl.Snapshot, idx int32) bool {
	for _, r := range s.Routes {
		if r.Table != rtnl.TableMain || !r.Default() {
			continue
		}
		if r.Link == idx {
			return true
		}
		for _, h := range r.Hops {
			if h.Link == idx {
				return true
			}
		}
	}
	return false
}

// untrusted reports whether a role is policed as an uplink.
func untrusted(role string) bool { return role == RoleUplink || role == RoleUnknown }
