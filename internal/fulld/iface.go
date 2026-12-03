package fulld

import (
	"net"
	"net/netip"
	"sync"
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

// ifaceTable is the cached table; one per server.
type ifaceTable struct {
	clk  clock.Clock
	read func() map[netip.Addr]string

	mu  sync.Mutex
	at  clock.Mono
	set bool
	m   map[netip.Addr]string
}

func newIfaceTable(clk clock.Clock, read func() map[netip.Addr]string) *ifaceTable {
	return &ifaceTable{clk: clk, read: read}
}

// Lookup names the interface that holds local (server.InterfaceTrust.Lookup).
func (t *ifaceTable) Lookup(local netip.Addr) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clk.Mono()
	if !t.set || now.Sub(t.at) >= ifaceRefresh {
		t.m, t.at, t.set = t.read(), now, true
	}
	name, ok := t.m[local.Unmap().WithZone("")]
	return name, ok
}

// kernelAddrs reads every interface's addresses from the kernel; nil when the list cannot be
// read (an interface whose addresses cannot be read is left out).
func kernelAddrs() map[netip.Addr]string {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	m := map[netip.Addr]string{}
	for _, ifc := range ifs {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if p, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(p.IP); ok {
					m[ip.Unmap()] = ifc.Name
				}
			}
		}
	}
	return m
}
