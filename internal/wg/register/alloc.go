package register

import (
	"errors"
	"net/netip"
)

// ErrFull is the error of a pool without a free address.
var ErrFull = errors.New("register: no free address")

// ErrOutside is the error of an address the subnet does not allow for a peer.
var ErrOutside = errors.New("register: address not usable in the subnet")

// Usable4 reports whether a may be a peer's IPv4 address in the server's subnet s (s.Addr() is
// the server's address): inside, not the network, broadcast or server address.
func Usable4(s netip.Prefix, a netip.Addr) bool {
	if !a.Is4() || !s.Contains(a) || a == s.Addr() || a == s.Masked().Addr() {
		return false
	}
	return a != last(s)
}

// Usable6 is Usable4's rule for the IPv6 subnet (no broadcast; the subnet-router anycast
// address, the prefix itself, is left out).
func Usable6(s netip.Prefix, a netip.Addr) bool {
	return a.Is6() && !a.Is4In6() && s.Contains(a) && a != s.Addr() && a != s.Masked().Addr()
}

// last is the highest address of s.
func last(s netip.Prefix) netip.Addr {
	b := s.Masked().Addr().As4()
	host := 32 - s.Bits()
	for i := 3; i >= 0 && host > 0; i-- {
		n := min(host, 8)
		b[i] |= byte(1<<n - 1)
		host -= n
	}
	return netip.AddrFrom4(b)
}

// Next4 is the lowest free peer address in s.
func Next4(s netip.Prefix, peers []Peer) (netip.Addr, error) {
	used := map[netip.Addr]bool{}
	for _, p := range peers {
		used[p.IPv4] = true
	}
	for a := s.Masked().Addr().Next(); s.Contains(a); a = a.Next() {
		if Usable4(s, a) && !used[a] {
			return a, nil
		}
	}
	return netip.Addr{}, ErrFull
}

// Next6 is the peer's IPv6 address: the IPv4 host number written with the same digits when
// the IPv4 prefix is /24 or longer (Python's look: host 12 gives the interface id 0x12), else the host number; when
// that is taken or not usable, the lowest free interface id from 2 up. An invalid s gives none.
func Next6(s6, s4 netip.Prefix, v4 netip.Addr, peers []Peer) (netip.Addr, error) {
	if !s6.IsValid() {
		return netip.Addr{}, nil
	}
	used := map[netip.Addr]bool{}
	for _, p := range peers {
		used[p.IPv6] = true
	}
	host := hostNumber(s4, v4)
	if s4.Bits() >= 24 {
		host = decimalAsHex(host)
	}
	if a, ok := withID(s6, host); ok && Usable6(s6, a) && !used[a] {
		return a, nil
	}
	for id := uint64(2); id < 1<<16; id++ {
		if a, ok := withID(s6, id); !ok {
			break
		} else if Usable6(s6, a) && !used[a] {
			return a, nil
		}
	}
	return netip.Addr{}, ErrFull
}

func hostNumber(s netip.Prefix, a netip.Addr) uint64 {
	b, m := a.As4(), s.Masked().Addr().As4()
	return uint64(b[0]-m[0])<<24 | uint64(b[1]-m[1])<<16 | uint64(b[2]-m[2])<<8 | uint64(b[3]-m[3])
}

// decimalAsHex reads n's decimal digits as hexadecimal (12 -> 0x12).
func decimalAsHex(n uint64) uint64 {
	var out, shift uint64
	for ; n > 0; n /= 10 {
		out |= (n % 10) << shift
		shift += 4
	}
	return out
}

// withID puts id into the low bits of s; false when it does not fit the host part.
func withID(s netip.Prefix, id uint64) (netip.Addr, bool) {
	hostBits := 128 - s.Bits()
	if hostBits < 64 && id >= 1<<hostBits {
		return netip.Addr{}, false
	}
	b := s.Masked().Addr().As16()
	for i := 15; i >= 8; i-- {
		b[i] |= byte(id)
		id >>= 8
	}
	return netip.AddrFrom16(b), true
}
