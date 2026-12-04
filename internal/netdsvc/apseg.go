//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/firewall"
	"nmb/platform"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

// The access point's segment (brief N-07c): while router mode runs and the Wi-Fi plan has an
// access point on [wifi] manage, that interface is a second LAN segment - the firewall gives it
// the LAN's trust (RouterLinks.WLAN), it gets its own /24 next to the LAN's (the LAN's address
// with the third byte one up, or the next free one) and its own DHCP service. Bridging it into
// the LAN is not done: the LAN link may carry an address the owner set, which a bridge port
// would strand. The DNS forwarder serves the segment too (lan.json lists it), so with the forwarder
// published the access point's DHCP hands out the box's address on the segment; without it, the
// line's resolvers.

// apSegTries is how many /24 next to the LAN's are tried.
const apSegTries = 8

// WithAP gives router mode the access point: link names the interface while the plan has one
// ("" none), newDHCP makes its DHCP service (its own lease file).
func (m *ModeCtl) WithAP(link func() string, newDHCP NewDHCP) *ModeCtl {
	m.ap.apLink, m.ap.newAPDHCP = link, newDHCP
	return m
}

// withAP adds the access point to the router's links when it is planned and present.
func (a *applier) withAP(s *rtnl.Snapshot, rl *firewall.RouterLinks) *firewall.RouterLinks {
	if a.apLink == nil {
		return rl
	}
	name := a.apLink()
	if name == "" || !nft.ValidName(name) || !hasLink(s, name) || name == rl.LAN || name == rl.WAN || name == rl.DMZ || name == rl.PPP {
		return rl
	}
	out := *rl
	out.WLAN = name
	return &out
}

// apSubnet is the access point's address: the LAN's with the third byte one up (then the next
// ones), /24, on no other link of the box.
func apSubnet(s *rtnl.Snapshot, lan netip.Prefix, apIdx int32) (netip.Prefix, error) {
	if !lan.Addr().Is4() {
		return netip.Prefix{}, errors.New("ap: the LAN has no IPv4 address")
	}
	b := lan.Addr().As4()
	for i := 1; i <= apSegTries; i++ {
		c := b
		c[2] = b[2] + byte(i)
		p := netip.PrefixFrom(netip.AddrFrom4(c), 24)
		if !overlaps(s, p.Masked(), apIdx) && !lan.Masked().Overlaps(p.Masked()) {
			return p, nil
		}
	}
	return netip.Prefix{}, errors.New("ap: no free /24 next to the LAN")
}

func overlaps(s *rtnl.Snapshot, p netip.Prefix, except int32) bool {
	for _, ad := range s.Addrs {
		if ad.Link != except && ad.Prefix.Addr().Is4() && ad.Prefix.Masked().Overlaps(p) {
			return true
		}
	}
	return false
}

// ensureAP puts the access point's address on its link and runs its DHCP service; without an
// access point both go.
func (a *applier) ensureAP(ctx context.Context, s *rtnl.Snapshot, rl *firewall.RouterLinks) {
	if rl.WLAN == "" || a.plan == nil || a.cp == nil {
		a.dropAP(ctx)
		return
	}
	cfg, err := a.plan()
	idx := linkIndex(s, rl.WLAN)
	if err != nil || idx <= 0 {
		a.dropAP(ctx)
		return
	}
	p := netip.Prefix{}
	if a.apAddr != nil && a.apAddr.Link == rl.WLAN && !overlaps(s, a.apAddr.Prefix.Masked(), idx) && !cfg.Addr.Masked().Overlaps(a.apAddr.Prefix.Masked()) {
		p = a.apAddr.Prefix // keep it while it is still free
	} else if p, err = apSubnet(s, cfg.Addr, idx); err != nil {
		a.dropAP(ctx)
		a.wanLogf("netd_ap_subnet_in_use")
		return
	}
	want := ownAddr{Link: rl.WLAN, Prefix: p}
	if a.apAddr != nil && *a.apAddr != want {
		a.dropAP(ctx)
	}
	if _, found := addrOn(s, idx, p); !found {
		if err := a.cp.AddrAdd(ctx, idx, p); err != nil {
			a.wanLogf("netd_ap_address_failed")
			return
		}
	}
	a.apAddr = &want
	a.startAPDHCP(s, rl.WLAN, p, cfg.Lease)
}

func (a *applier) startAPDHCP(s *rtnl.Snapshot, link string, p netip.Prefix, lease time.Duration) {
	if a.newAPDHCP == nil {
		return
	}
	idx := linkIndex(s, link)
	mac := s.Links[idx].MAC
	if len(mac) != 6 {
		return
	}
	b := p.Addr().As4()
	start, end := b, b
	start[3], end[3] = 100, 200
	var dns []netip.Addr
	switch {
	case a.lanFile != "":
		dns = []netip.Addr{p.Addr()} // the box's forwarder on the segment, as on the LAN
	case a.dns != nil:
		dns = a.dns()
	}
	plan := dhcpd.Plan{Addr: p, Start: netip.AddrFrom4(start), End: netip.AddrFrom4(end), Lease: lease, DNS: dns}
	key := fmt.Sprintf("%s %v %x", link, plan, mac)
	if a.apDHCP != nil && a.apDHCP.key == key {
		return
	}
	a.stopAPDHCP()
	ctx, cancel := context.WithCancel(context.Background())
	r := &dhcpRun{srv: a.newAPDHCP(link, [6]byte(mac), plan), key: key, cancel: cancel, done: make(chan struct{})}
	go func() { r.srv.Run(ctx); close(r.done) }()
	a.apDHCP = r
}

func (a *applier) stopAPDHCP() {
	if a.apDHCP == nil {
		return
	}
	a.apDHCP.cancel()
	<-a.apDHCP.done
	a.apDHCP = nil
}

// dropAP stops the access point's DHCP service and removes its address.
func (a *applier) dropAP(ctx context.Context) {
	a.stopAPDHCP()
	if a.apAddr == nil || a.cp == nil {
		a.apAddr = nil
		return
	}
	if s := a.k.Current(); s != nil {
		if idx := linkIndex(s, a.apAddr.Link); idx != 0 {
			err := a.cp.AddrDel(ctx, idx, a.apAddr.Prefix)
			var pe *platform.Error
			if err != nil && !(errors.As(err, &pe) && pe.Code == "not_found") {
				return // kept: tried again at the next change
			}
		}
	}
	a.apAddr = nil
}
