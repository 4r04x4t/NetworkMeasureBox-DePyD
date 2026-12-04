package trace

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
)

// Request is one trace as the owner asks for it.
type Request struct {
	Target  string
	Method  string
	MaxHops int
	Family  string
}

// Refusal codes of a request (data; the page translates them).
var (
	ErrTarget   = errors.New("target")
	ErrMethod   = errors.New("method")
	ErrHops     = errors.New("max_hops")
	ErrFamily   = errors.New("ip_version")
	ErrResolve  = errors.New("resolve")
	ErrNoFamily = errors.New("no_address_of_family")
)

// Check validates r: a literal address (no zone, not unspecified or multicast) or a host name of
// letters, digits, '-' and '_' in dot-separated labels; a known method and family; hops within
// MinHops..MaxHops. Python also took a pasted URL; the page sends the bare name.
func (r Request) Check() error {
	switch {
	case !validTarget(r.Target):
		return ErrTarget
	case r.Method != MethodUDP && r.Method != MethodICMP:
		return ErrMethod
	case r.MaxHops < MinHops || r.MaxHops > MaxHops:
		return ErrHops
	case r.Family != FamilyAuto && r.Family != FamilyV4 && r.Family != FamilyV6:
		return ErrFamily
	}
	return nil
}

func validTarget(t string) bool {
	if a, err := netip.ParseAddr(t); err == nil {
		return usableAddr(a)
	}
	if t == "" || len(t) > maxTargetBytes {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(t, "."), ".") {
		if !validLabel(l) {
			return false
		}
	}
	return true
}

func validLabel(l string) bool {
	if l == "" || len(l) > maxLabelBytes || l[0] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// usableAddr: an address a trace may go to.
func usableAddr(a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast()
}

// Resolver gives the addresses of a host name; network is "ip", "ip4" or "ip6".
type Resolver func(ctx context.Context, network, host string) ([]netip.Addr, error)

// NetResolver is the system's resolver.
func NetResolver() Resolver {
	return func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, network, host)
	}
}

// destination is the address r's trace goes to: the literal, else the first usable answer of
// the resolver in r's family.
func destination(ctx context.Context, res Resolver, r Request) (netip.Addr, error) {
	if a, err := netip.ParseAddr(r.Target); err == nil {
		return a.Unmap(), familyOK(a, r.Family)
	}
	network := map[string]string{FamilyAuto: "ip", FamilyV4: "ip4", FamilyV6: "ip6"}[r.Family]
	list, err := res(ctx, network, r.Target)
	if err != nil {
		return netip.Addr{}, ErrResolve
	}
	for _, a := range list {
		a = a.Unmap()
		if usableAddr(a) && familyOK(a, r.Family) == nil {
			return a, nil
		}
	}
	return netip.Addr{}, ErrNoFamily
}

func familyOK(a netip.Addr, family string) error {
	if (family == FamilyV4 && !a.Unmap().Is4()) || (family == FamilyV6 && a.Unmap().Is4()) {
		return ErrNoFamily
	}
	return nil
}
