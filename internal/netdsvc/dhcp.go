//go:build !router

package netdsvc

import (
	"context"
	"fmt"
	"net/netip"

	"nmb/internal/netd/dhcpd"
	"nmb/platform/linux/rtnl"
)

// DHCPServer is the LAN's DHCP service (dhcpd.Service; a fake in tests).
type DHCPServer interface {
	Run(ctx context.Context)
	Status() dhcpd.Status
}

// NewDHCP makes the service for one LAN link and plan.
type NewDHCP func(link string, mac [6]byte, p dhcpd.Plan) DHCPServer

type dhcpRun struct {
	srv    DHCPServer
	key    string
	cancel context.CancelFunc
	done   chan struct{}
}

// WithDHCP gives router mode its LAN DHCP server (package N-03 part 5); dns gives the servers
// handed to clients.
func (m *ModeCtl) WithDHCP(mk NewDHCP, dns func() []netip.Addr) *ModeCtl {
	m.ap.newDHCP, m.ap.dns = mk, dns
	return m
}

// startDHCP serves the plan's range on the LAN link while router mode runs; a changed plan or
// link restarts it. DHCP is optional for the switch (brief N-03 3.3 step 9 is required only when
// dhcp_enabled, and a refusal by the probe is the service's status, not a failed switch).
func (a *applier) startDHCP(s *rtnl.Snapshot, link string) {
	if a.plan == nil || a.newDHCP == nil {
		return
	}
	cfg, err := a.plan()
	idx := linkIndex(s, link)
	mac := s.Links[idx].MAC
	if err != nil || !cfg.DHCP || len(mac) != 6 {
		a.stopDHCP()
		return
	}
	var dns []netip.Addr
	if a.dns != nil {
		dns = a.dns()
	}
	p := dhcpd.Plan{Addr: cfg.Addr, Start: cfg.Start, End: cfg.End, Lease: cfg.Lease, DNS: dns}
	key := fmt.Sprintf("%s %v %x", link, p, mac)
	if a.dhcp != nil && a.dhcp.key == key {
		return
	}
	a.stopDHCP()
	ctx, cancel := context.WithCancel(context.Background())
	r := &dhcpRun{srv: a.newDHCP(link, [6]byte(mac), p), key: key, cancel: cancel, done: make(chan struct{})}
	go func() { r.srv.Run(ctx); close(r.done) }()
	a.dhcp = r
}

func (a *applier) stopDHCP() {
	if a.dhcp == nil {
		return
	}
	a.dhcp.cancel()
	<-a.dhcp.done
	a.dhcp = nil
}

func (a *applier) dhcpStatus() *dhcpd.Status {
	if a.dhcp == nil {
		return nil
	}
	st := a.dhcp.srv.Status()
	return &st
}
