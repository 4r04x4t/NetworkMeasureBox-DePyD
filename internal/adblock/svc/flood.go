//go:build !router

package svc

import (
	"net/netip"
	"sync/atomic"

	"nmb/internal/adblock/serve"
)

// Flood guard of the forwarder (package SEC-FLOOD): it answers only sources inside a served
// segment's prefix (the LAN and the access point; a VPN client is not served at all, the
// sockets are bound to the LAN links), and each source at most its client rate.

// prefixSet is a set of prefixes swapped whole; nil until the first set.
type prefixSet struct {
	p atomic.Pointer[[]netip.Prefix]
}

func (v *prefixSet) store(segs []LAN) {
	out := []netip.Prefix{}
	for _, x := range segs {
		if p, err := netip.ParsePrefix(x.Addr); err == nil {
			out = append(out, p.Masked())
		}
	}
	v.p.Store(&out)
}

// contains is true for an address inside a prefix; unset gives unset.
func (v *prefixSet) contains(a netip.Addr, unset bool) bool {
	ps := v.p.Load()
	if ps == nil {
		return unset
	}
	for _, p := range *ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// served is the prefixes of the segments the listeners follow.
type served struct{ prefixSet }

func (v *served) set(l LAN, ok bool) {
	var segs []LAN
	if ok {
		segs = append([]LAN{l}, l.ExtraSegments()...)
	}
	v.store(segs)
}

// allowed is true for an address of a served segment (none set yet: every address).
func (v *served) allowed(a netip.Addr) bool { return v.contains(a, true) }

// clientQPS is the state's client rate, or the default.
func clientQPS(st State) int {
	if st.ClientQPS < 10 || st.ClientQPS > 100000 {
		return serve.DefaultQPS
	}
	return st.ClientQPS
}

func (s *Service) setQPS(q int) Reply {
	if q < 10 || q > 100000 {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	s.st.ClientQPS = q
	s.mu.Unlock()
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}
