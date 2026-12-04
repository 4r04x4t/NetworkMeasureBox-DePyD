//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	absvc "nmb/internal/adblock/svc"
	"os"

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
	switch {
	case a.lanFile != "":
		dns = []netip.Addr{cfg.Addr.Addr()} // the box's forwarder (brief N-12 4.1.4: decided by the mode)
	case a.dns != nil:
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

// WithLANFile publishes router mode's LAN at path for nmb-adblock, the LAN's DNS forwarder, and
// makes DHCP hand out the box's LAN address as the DNS server (brief N-12 4.1.1, 4.1.4).
func (m *ModeCtl) WithLANFile(path string) *ModeCtl {
	m.ap.lanFile = path
	return m
}

// publish writes {link, addr, upstreams, fallback, segments} while router mode runs with its LAN address, and removes the file
// otherwise; a world-readable file in netd's runtime folder, written atomically.
// servedLAN is the LAN address the forwarder serves while router mode runs: NMB's own, or the
// plan's address when the owner had already put it on the LAN link (ensureLAN uses it, never
// takes it over); nil otherwise.
func (a *applier) servedLAN() *ownAddr {
	if a.cur == nil {
		return nil
	}
	if a.lan != nil {
		return a.lan
	}
	if a.plan == nil || a.k == nil {
		return nil
	}
	cfg, err := a.plan()
	s := a.k.Current()
	if err != nil || s == nil {
		return nil
	}
	if idx := linkIndex(s, a.cur.LAN); idx != 0 {
		if _, found := addrOn(s, idx, cfg.Addr); found {
			return &ownAddr{Link: a.cur.LAN, Prefix: cfg.Addr}
		}
	}
	return nil
}

// maxPublishedSegments is nmb-adblock's bound: a longer list is no list.
const maxPublishedSegments = absvc.MaxSegments

// segment is one more LAN segment in the published file.
type segment struct {
	Link string `json:"link"`
	Addr string `json:"addr"`
}

func (a *applier) publish() {
	if a.lanFile == "" {
		return
	}
	at := a.servedLAN()
	if at == nil {
		_ = os.Remove(a.lanFile)
		return
	}
	out := struct {
		Link      string    `json:"link"`
		Addr      string    `json:"addr"`
		Upstreams []string  `json:"upstreams,omitempty"` // dns_mode custom (dnsplan.go)
		Fallback  []string  `json:"fallback,omitempty"`
		Segments  []segment `json:"segments,omitempty"` // the access point's and the VPN's segments
	}{Link: at.Link, Addr: at.Prefix.String()}
	if a.apAddr != nil && a.apAddr.Link != at.Link {
		out.Segments = []segment{{Link: a.apAddr.Link, Addr: a.apAddr.Prefix.String()}}
	}
	for _, v := range a.vpnSegs { // the VPNs' clients (vpnseg.go), within the forwarder's bound
		if v.Link != at.Link && len(out.Segments) < maxPublishedSegments {
			out.Segments = append(out.Segments, v)
		}
	}
	if a.dnsPlan != nil {
		if p, err := a.dnsPlan(); err == nil {
			out.Upstreams, out.Fallback = addrStrings(p.Upstreams), addrStrings(p.Fallback)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	tmp := a.lanFile + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil && os.Chmod(tmp, 0o644) == nil { // #nosec G302 -- read by nmb-adblock (UMask=0077); no secret
		_ = os.Rename(tmp, a.lanFile)
	}
}
