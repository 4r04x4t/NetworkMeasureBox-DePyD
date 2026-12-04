package uplink

import (
	"cmp"
	"slices"

	"nmb/platform/linux/rtnl"
)

// Roles of an uplink.
const (
	RolePrimary = "primary" // network.wan_interface
	RoleBackup  = "backup"  // network.wan2_interface
	RoleOther   = "other"   // a link with a default route the settings do not name (Wi-Fi, USB, a router's)
)

// States of an uplink.
const (
	StateUp        = "up"
	StateDown      = "down"       // no carrier or not up
	StateNoAddress = "no_address" // up, without a usable address
	StateNotFound  = "not_found"  // named in the settings, not in the kernel
)

// Uplink is one row of the view. Metric is absent when the link has no default route in the
// main table; Active marks the link of the lowest-metric default route (the one in use).
type Uplink struct {
	Name     string  `json:"name"`
	Role     string  `json:"role"`
	Priority int     `json:"priority"` // 1 is the first choice
	State    string  `json:"state"`
	Metric   *uint32 `json:"metric"`
	Active   bool    `json:"active"`
	Health   string  `json:"health,omitempty"` // the failover check's (primary and backup only)
}

// List is the uplinks of the snapshot in priority order: the primary, the backup, then every
// other link with a default route by its metric. A VPN tunnel's default route is no uplink.
func List(s *rtnl.Snapshot, c Config) []Uplink {
	out := []Uplink{}
	byName := map[string]int32{}
	for i, l := range s.Links {
		byName[l.Name] = i
	}
	add := func(name, role string) {
		u := Uplink{Name: name, Role: role, State: StateNotFound}
		if idx, ok := byName[name]; ok {
			u.State, u.Metric = state(s, idx), metric(s, idx)
		}
		out = append(out, u)
	}
	if c.Primary != "" {
		add(c.Primary, RolePrimary)
	}
	if c.Backup != "" {
		add(c.Backup, RoleBackup)
	}
	for _, name := range others(s, c) {
		add(name, RoleOther)
	}
	active := activeLink(s)
	for i := range out {
		out[i].Priority = i + 1
		out[i].Active = out[i].State != StateNotFound && byName[out[i].Name] == active && active != 0
	}
	return out
}

// others are the links with a default route the settings do not name, lowest metric first.
func others(s *rtnl.Snapshot, c Config) []string {
	type cand struct {
		name   string
		metric uint32
	}
	var cs []cand
	for i, l := range s.Links {
		if l.Name == c.Primary || l.Name == c.Backup || tunnel(l) {
			continue
		}
		if m := metric(s, i); m != nil {
			cs = append(cs, cand{l.Name, *m})
		}
	}
	slices.SortFunc(cs, func(a, b cand) int {
		if c := cmp.Compare(a.metric, b.metric); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})
	names := make([]string, 0, len(cs))
	for _, x := range cs {
		names = append(names, x.name)
	}
	return names
}

// tunnel is a VPN or other layer-3 tunnel (its default route is a policy, not an uplink).
func tunnel(l rtnl.Link) bool {
	switch l.Kind {
	case "wireguard", "tun", "ipip", "sit", "gre", "ip6tnl":
		return true
	}
	return false
}

// upFlag is IFF_UP.
const upFlag = 1

func state(s *rtnl.Snapshot, idx int32) string {
	l := s.Links[idx]
	if l.Flags&upFlag == 0 || (l.HasCarrier && !l.Carrier) {
		return StateDown
	}
	_, v4 := s.UsableAddr(idx, 4)
	_, v6 := s.UsableAddr(idx, 6)
	if !v4 && !v6 {
		return StateNoAddress
	}
	return StateUp
}

// metric is the lowest metric of the link's main-table default routes (nil: none).
func metric(s *rtnl.Snapshot, idx int32) *uint32 {
	var best *uint32
	for _, r := range s.Routes {
		if r.Table != rtnl.TableMain || !r.Default() || !via(r, idx) {
			continue
		}
		if best == nil || r.Metric < *best {
			m := r.Metric
			best = &m
		}
	}
	return best
}

func via(r rtnl.Route, idx int32) bool {
	if r.Link == idx {
		return true
	}
	for _, h := range r.Hops {
		if h.Link == idx {
			return true
		}
	}
	return false
}

// activeLink is the link of the lowest-metric IPv4 default route of the main table (IPv6 when
// there is no IPv4 one); 0 when there is none. A tunnel is skipped.
func activeLink(s *rtnl.Snapshot) int32 {
	for _, fam := range []bool{true, false} {
		var link int32
		var best uint32
		for _, r := range s.Routes {
			l, ok := s.Links[r.Link]
			if r.Table != rtnl.TableMain || !r.Default() || r.Dst.Addr().Is4() != fam || !ok || tunnel(l) {
				continue
			}
			if link == 0 || r.Metric < best {
				link, best = r.Link, r.Metric
			}
		}
		if link != 0 {
			return link
		}
	}
	return 0
}
