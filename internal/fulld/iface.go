//go:build !router

package fulld

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// The kernel's address-to-interface table for the general web server's trust (package S-02w;
// server.InterfaceTrust, briefs S-01g Q1 and S-01h D5(a)): which interface holds a local
// address. It is read with net.Interfaces and each one's Addrs (netlink RTM_GETLINK and
// RTM_GETADDR dumps on a NETLINK_ROUTE socket, which reads only: changing an address or a link
// needs CAP_NET_ADMIN, which the daemon does not hold) and kept for ifaceRefresh, so a
// connection costs no dump; an address that came or went is seen within that time. A read that
// fails leaves the table empty: every address but the loopback is then unknown, which the
// server treats as untrusted (fail closed).

// ifaceRefresh is how long one read of the table is used.
const ifaceRefresh = 10 * time.Second

// An address that two or more interfaces hold (the same address on two links) names no one
// interface: Lookup answers it as unknown, which the server treats as untrusted, whether or not
// any of them is listed (fail closed). Trust follows the connection's destination address, not
// the link the packet came in on (the weak-host model: a peer on an untrusted link that sends to
// the address of a trusted interface is treated as on that interface; brief S-02 notes).

// ifaceTable is the cached table; one per server.
type ifaceTable struct {
	clk  clock.Clock
	read func() (map[netip.Addr][]string, error)
	// failed is told the reason of a read that failed: once, and again only after a read that
	// worked (so a lasting fault is one journal line, not one per connection).
	failed   func(reason string)
	reported bool

	mu  sync.Mutex
	at  clock.Mono
	set bool
	m   map[netip.Addr][]string
}

func newIfaceTable(clk clock.Clock, read func() (map[netip.Addr][]string, error), failed func(string)) *ifaceTable {
	if failed == nil {
		failed = func(string) {}
	}
	return &ifaceTable{clk: clk, read: read, failed: failed}
}

// The events and reasons of a failed read of the address table.
const (
	EventIfaceReadFailed = "web_interfaces_unreadable"
	msgIfaceReadFailed   = "the interface address list cannot be read: only the loopback is trusted"
	reasonNotPermitted   = "not_permitted" // EPERM or EACCES: a filter (seccomp, systemd's RestrictAddressFamilies)
	reasonFamily         = "family_not_supported"
	reasonReadFailed     = "read_failed"
)

// readReason is the reason code of a failed read.
func readReason(err error) string {
	switch {
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return reasonNotPermitted
	case errors.Is(err, syscall.EAFNOSUPPORT):
		return reasonFamily
	}
	return reasonReadFailed
}

// Lookup names the one interface that holds local (server.InterfaceTrust.Lookup).
func (t *ifaceTable) Lookup(local netip.Addr) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clk.Mono()
	if !t.set || now.Sub(t.at) >= ifaceRefresh {
		m, err := t.read()
		t.m, t.at, t.set = m, now, true
		switch {
		case err != nil && !t.reported:
			t.reported = true
			t.failed(readReason(err))
		case err == nil:
			t.reported = false
		}
	}
	names := t.m[local.Unmap().WithZone("")]
	if len(names) != 1 {
		return "", false
	}
	return names[0], true
}

// linkAddrs is one interface's name and addresses, as the kernel gives them.
type linkAddrs struct {
	name  string
	addrs []net.Addr
}

// kernelAddrs reads every interface's addresses from the kernel; nil and the error when the
// list cannot be read.
func kernelAddrs() (map[netip.Addr][]string, error) { return addrTable(kernelLinks) }

// kernelLinks is net.Interfaces with each one's Addrs; an interface whose addresses cannot be
// read is left out (its addresses are then unknown: untrusted).
func kernelLinks() ([]linkAddrs, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]linkAddrs, 0, len(ifs))
	for _, ifc := range ifs {
		if addrs, err := ifc.Addrs(); err == nil {
			out = append(out, linkAddrs{name: ifc.Name, addrs: addrs})
		}
	}
	return out, nil
}

// addrTable turns the links into the address table; nil and the error when links fails (fail
// closed).
func addrTable(links func() ([]linkAddrs, error)) (map[netip.Addr][]string, error) {
	ls, err := links()
	if err != nil {
		return nil, err
	}
	m := map[netip.Addr][]string{}
	for _, l := range ls {
		for _, a := range l.addrs {
			if ip, _, ok := ipNetOf(a); ok {
				m[ip] = append(m[ip], l.name)
			}
		}
	}
	return m, nil
}

// ipNetOf is an interface address's IP (unmapped) and prefix length; ok false when it is not
// an IP network.
func ipNetOf(a net.Addr) (netip.Addr, int, bool) {
	p, ok := a.(*net.IPNet)
	if !ok {
		return netip.Addr{}, 0, false
	}
	ip, ok := netip.AddrFromSlice(p.IP)
	if !ok {
		return netip.Addr{}, 0, false
	}
	ones, _ := p.Mask.Size()
	return ip.Unmap(), ones, true
}
