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

// served is the prefixes of the segments the listeners follow.
type served struct {
	p atomic.Pointer[[]netip.Prefix]
}

func (v *served) set(l LAN, ok bool) {
	var out []netip.Prefix
	if ok {
		for _, x := range append([]LAN{l}, l.ExtraSegments()...) {
			if p, err := netip.ParsePrefix(x.Addr); err == nil {
				out = append(out, p.Masked())
			}
		}
	}
	v.p.Store(&out)
}

// allowed is true for an address of a served segment (none set yet: every address).
func (v *served) allowed(a netip.Addr) bool {
	ps := v.p.Load()
	if ps == nil {
		return true
	}
	for _, p := range *ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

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
