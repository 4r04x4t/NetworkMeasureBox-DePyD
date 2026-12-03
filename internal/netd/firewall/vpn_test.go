package firewall

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

type keyFwd map[string]bool

func (f keyFwd) Set(key string, on bool) error { f[key] = on; return nil }

// The tunnel ranges are not documentation blocks: built from bytes.
var (
	tun4 = netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 8, 0, 0}), 24)
	tun6 = netip.PrefixFrom(netip.AddrFrom16([16]byte{0xfd, 0x42, 0, 0x42, 0, 0x42}), 64)
)

func vpnSnap() *rtnl.Snapshot {
	s := snap()
	s.Links[6] = rtnl.Link{Index: 6, Name: VPNLink, Kind: "wireguard", Alias: VPNAlias}
	return s
}

func vpnCtl(enforce bool) (*Controller, *fakeBackend, keyFwd) {
	b, f := &fakeBackend{}, keyFwd{}
	ra := map[string]int{"eth0": 0, "wg0": 0, "bad name": 0}
	c := &Controller{Backend: b, Forward: f, Conns: conns("192.0.2.10:22"),
		Enforce:  func() (bool, string) { return enforce, "off" },
		AcceptRA: func(l string) (int, bool) { v, ok := ra[l]; return v, ok }}
	return c, b, f
}

func applied(b *fakeBackend, name string) string {
	for i := len(b.applied) - 1; i >= 0; i-- {
		for _, t := range b.applied[i] {
			if t.Name == name {
				return nft.Text(t)
			}
		}
	}
	return ""
}

// Valid: the reserved ports, private v4 and ULA v6 of the brief's sizes.
func TestVPNValid(t *testing.T) {
	ok := VPN{Port: 51820, Subnet4: tun4, Subnet6: tun6}
	if !ok.Valid() || !(VPN{Port: 51820, Subnet4: tun4}).Valid() {
		t.Fatal("good inputs refused")
	}
	for _, v := range []VPN{{Port: 22, Subnet4: tun4}, {Port: 8080, Subnet4: tun4}, {Port: 0, Subnet4: tun4},
		{Port: 1, Subnet4: netip.MustParsePrefix("192.0.2.0/24")}, {Port: 1, Subnet4: tun4, Subnet6: netip.MustParsePrefix("2001:db8::/64")},
		{Port: 1, Subnet4: netip.PrefixFrom(tun4.Addr(), 8)}} {
		if v.Valid() || (&Controller{}).SetVPN(&v) {
			t.Errorf("%+v accepted", v)
		}
	}
}

// T-FW-INPUT-1: with the firewall off, nmb_vpn alone: the clients go out masqueraded on the
// uplink, never to each other, nothing new reaches them; forwarding on after the verify, IPv6
// too when the uplinks keep their adverts (KF-0017, KF-0158).
func TestVPNTableWithoutEnforce(t *testing.T) {
	c, b, f := vpnCtl(false)
	c.SetVPN(&VPN{Port: 51820, Subnet4: tun4, Subnet6: tun6})
	c.Step(context.Background(), vpnSnap())
	txt := applied(b, TableVPN)
	for _, want := range []string{`iifname "nmbwg0" oifname "eth0" masquerade`, `iifname "nmbwg0" oifname "nmbwg0" drop`,
		`iifname "nmbwg0" accept`, `oifname "nmbwg0" drop`, `iifname "eth0" oifname != "eth0" drop`} {
		if !strings.Contains(txt, want) {
			t.Errorf("nmb_vpn lacks %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, `oifname "docker0" masquerade`) || applied(b, TableHost) != "" {
		t.Error("masquerade towards a foreign link, or host tables with the firewall off")
	}
	st := c.Status()
	if !f[nft.FwdIPv4] || !f[nft.FwdIPv6] || st.VPN == nil || st.VPN.State != VPNActive || !st.VPN.Forwarding6 || !st.Forwarding {
		t.Fatalf("%+v %+v %v", st, st.VPN, f)
	}
}

// KF-0158: an uplink with accept_ra 1 keeps IPv6 forwarding off and says why; unverified rules
// switch forwarding off; the link's loss or a clear removes nmb_vpn.
func TestVPNForwardingRules(t *testing.T) {
	c, b, f := vpnCtl(false)
	c.AcceptRA = func(string) (int, bool) { return 1, true }
	c.SetVPN(&VPN{Port: 51820, Subnet4: tun4, Subnet6: tun6})
	c.Step(context.Background(), vpnSnap())
	if st := c.Status(); f[nft.FwdIPv6] || !f[nft.FwdIPv4] || st.VPN.Reason6 != VPNRAUnsafe {
		t.Fatalf("v6 with accept_ra 1: %+v %v", st.VPN, f)
	}
	b.diff = "lost"
	c.Step(context.Background(), vpnSnap())
	if f[nft.FwdIPv4] || c.Status().VPN.State != VPNVerifyFail {
		t.Fatal("forwarding stayed on with unverified rules")
	}
	b.diff = ""
	c.Step(context.Background(), snap()) // the link is gone
	if st := c.Status(); f[nft.FwdIPv4] || st.VPN.State != VPNNoLink || b.removed == 0 {
		t.Fatalf("no link: %+v", st.VPN)
	}
	c.Step(context.Background(), vpnSnap())
	c.SetVPN(nil)
	c.Step(context.Background(), vpnSnap())
	if st := c.Status(); f[nft.FwdIPv4] || st.VPN != nil {
		t.Fatalf("after clear: %+v", st)
	}
}

// A foreign link named nmbwg0 (no alias) is never trusted or given rules.
func TestVPNForeignLink(t *testing.T) {
	c, b, _ := vpnCtl(true)
	s := snap()
	s.Links[6] = rtnl.Link{Index: 6, Name: VPNLink, Kind: "wireguard"}
	c.SetVPN(&VPN{Port: 51820, Subnet4: tun4})
	c.Step(context.Background(), s)
	if applied(b, TableVPN) != "" || strings.Contains(applied(b, TableHost), `iifname "nmbwg0" accept`) {
		t.Fatal("a foreign nmbwg0 got the VPN's rules")
	}
}

// T-FW-INPUT-2: enforcing, the box opens the WireGuard port and trusts the VPN link before the
// final drops; router mode's forward chain passes the clients.
func TestVPNInputEnforced(t *testing.T) {
	c, b, _ := vpnCtl(true)
	c.SetVPN(&VPN{Port: 51821, Subnet4: tun4})
	c.SetRouter(&RouterLinks{LAN: "docker0", WAN: "eth0"})
	c.Step(context.Background(), vpnSnap())
	for _, name := range []string{TableGuard, TableHost} {
		txt := applied(b, name)
		i, j := strings.Index(txt, `meta l4proto 17 th dport 51821 accept`), strings.LastIndex(txt, "drop")
		if i < 0 || !strings.Contains(txt, `iifname "nmbwg0" accept`) || i > j {
			t.Errorf("%s:\n%s", name, txt)
		}
	}
	if !strings.Contains(applied(b, TableNAT), `iifname "nmbwg0" oifname != "nmbwg0" accept`) {
		t.Errorf("router forward lacks the VPN:\n%s", applied(b, TableNAT))
	}
	if strings.Contains(applied(b, TableGuard), `iifname "nmbwg0" drop`) {
		t.Error("the VPN link is policed as an uplink")
	}
}
