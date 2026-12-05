//go:build !router

package svc

import (
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/adblock/lists"
	"nmb/internal/adblock/serve"
)

// Package G4a: the owner's local DNS records (a name with its IPv4 and IPv6 addresses), kept in
// the state and answered only to the owner's segments (serve.Handler.Owner).

// Bounds of the records.
const (
	MaxRecords     = 200
	maxRecordAddrs = 8
	RoleGuest      = "guest" // a published segment's role that never sees local records
)

// Record is one of the owner's local names with one address (a name may have several).
type Record struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

// recordOK checks a record as untrusted input; it gives the record in its kept form.
func recordOK(r Record) (Record, bool) {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Name)), ".")
	a, err := netip.ParseAddr(strings.TrimSpace(r.Addr))
	if !lists.Name(name) || err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() || a.Is4In6() {
		return Record{}, false
	}
	return Record{Name: name, Addr: a.String()}, true
}

// records keeps the valid, distinct records of a loaded state, sorted, at most MaxRecords.
func records(in []Record) []Record {
	var out []Record
	for _, r := range in {
		if r, ok := recordOK(r); ok && !slices.Contains(out, r) && len(out) < MaxRecords {
			out = append(out, r)
		}
	}
	sortRecords(out)
	return out
}

func sortRecords(rs []Record) {
	slices.SortFunc(rs, func(a, b Record) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Addr, b.Addr)
	})
}

// recordMap is the policy's form: the name with its final dot to its addresses.
func recordMap(rs []Record) serve.Records {
	if len(rs) == 0 {
		return nil
	}
	m := serve.Records{}
	for _, r := range rs {
		k := r.Name + "."
		if a, err := netip.ParseAddr(r.Addr); err == nil && len(m[k]) < maxRecordAddrs {
			m[k] = append(m[k], a)
		}
	}
	return m
}

// setRecord adds or removes one record; a name takes at most maxRecordAddrs addresses.
func (s *Service) setRecord(name, addr string, on *bool) Reply {
	r, ok := recordOK(Record{Name: name, Addr: addr})
	if !ok || on == nil {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	code := editRecords(&s.st.Records, r, *on)
	s.mu.Unlock()
	if code != "" {
		return Reply{Code: code}
	}
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}

// editRecords applies one change to rs; it gives "full" when a bound refuses it.
func editRecords(rs *[]Record, r Record, on bool) string {
	i := slices.Index(*rs, r)
	switch {
	case !on && i >= 0:
		*rs = slices.Delete(*rs, i, i+1)
	case !on || i >= 0:
	case len(*rs) >= MaxRecords || countName(*rs, r.Name) >= maxRecordAddrs:
		return "full"
	default:
		*rs = append(*rs, r)
		sortRecords(*rs)
	}
	return ""
}

func countName(rs []Record, name string) int {
	n := 0
	for _, r := range rs {
		if r.Name == name {
			n++
		}
	}
	return n
}

// owners are the prefixes of the owner's segments (the LAN and every segment not a guest one).
type owners struct{ prefixSet }

func (v *owners) set(l LAN, ok bool) {
	var segs []LAN
	if ok {
		segs = append([]LAN{l}, l.ownerSegments()...)
	}
	v.store(segs)
}

// owner is true for an address of an owner segment; none set: no address (fail closed).
func (v *owners) owner(a netip.Addr) bool { return v.contains(a, false) }

// ownerSegments are the served extra segments whose role is not guest (none when the file's
// segments are refused, as ExtraSegments does).
func (l LAN) ownerSegments() []LAN {
	if l.ExtraSegments() == nil {
		return nil
	}
	var out []LAN
	for _, sg := range l.Segments {
		if sg.Role != RoleGuest {
			out = append(out, LAN{Link: sg.Link, Addr: sg.Addr})
		}
	}
	return out
}
