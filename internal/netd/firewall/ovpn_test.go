//go:build !router

package firewall

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"nmb/internal/ovpn"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

var otun4 = netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 9, 0, 0}), 24)

func ovpnSnap(kind string) *rtnl.Snapshot {
	s := snap()
	s.Links[7] = rtnl.Link{Index: 7, Name: OVPNLink, Kind: kind, Alias: OVPNAlias}
	s.Addrs = append(s.Addrs, rtnl.Addr{Link: 7, Prefix: netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 9, 0, 1}), 24)})
	return s
}

// The names netd trusts are nmb-ovpn's.
func TestOVPNNamesMatchService(t *testing.T) {
	if OVPNLink != ovpn.Link || OVPNAlias != ovpn.LinkAlias || !slices.Equal(OVPNKinds, ovpn.LinkKinds) {
		t.Fatal("netd and nmb-ovpn disagree on the link")
	}
}

func TestOVPNValid(t *testing.T) {
	if !(OVPN{Port: 1194, Proto: "udp", Subnet4: otun4}).Valid() || !(OVPN{Port: 443, Proto: "tcp", Subnet4: otun4}).Valid() {
		t.Fatal("good inputs refused")
	}
	for _, o := range []OVPN{{Port: 1194, Proto: "icmp", Subnet4: otun4}, {Port: 22, Proto: "tcp", Subnet4: otun4},
		{Port: 1194, Proto: "udp", Subnet4: netip.MustParsePrefix("192.0.2.0/24")}} {
		if o.Valid() || (&Controller{}).SetOVPN(&o) {
			t.Errorf("%+v accepted", o)
		}
	}
	c := &Controller{}
	c.SetVPN(&VPN{Port: 51820, Subnet4: tun4})
	if c.SetOVPN(&OVPN{Port: 51820, Proto: "udp", Subnet4: otun4}) || c.SetOVPN(&OVPN{Port: 1194, Proto: "udp", Subnet4: tun4}) {
		t.Fatal("WireGuard's port or range given to OpenVPN")
	}
	if !c.SetOVPN(&OVPN{Port: 51820, Proto: "tcp", Subnet4: otun4}) {
		t.Fatal("tcp port equal to WireGuard's udp port refused")
	}
}

// Without lan_access the clients reach the internet but no private network; with it they do.
func TestOVPNTableLAN(t *testing.T) {
	for _, kind := range OVPNKinds {
		c, b, f := vpnCtl(false)
		c.SetOVPN(&OVPN{Port: 1194, Proto: "udp", Subnet4: otun4})
		c.Step(context.Background(), ovpnSnap(kind))
		txt := applied(b, TableOVPN)
		for _, want := range []string{`iifname "nmbovpn0" oifname "eth0" masquerade`, `iifname "nmbovpn0" ip daddr 192.168.0.0/16 drop`,
			`iifname "nmbovpn0" ip daddr 10.0.0.0/8 drop`, `iifname "nmbovpn0" ip6 daddr fc00::/7 drop`, `iifname "nmbovpn0" accept`,
			`iifname "nmbovpn0" oifname "nmbovpn0" drop`} {
			if !strings.Contains(txt, want) {
				t.Errorf("%s: nmb_ovpn lacks %q:\n%s", kind, want, txt)
			}
		}
		if strings.Index(txt, "ip daddr 10.0.0.0/8 drop") > strings.Index(txt, `iifname "nmbovpn0" accept`) {
			t.Error("the private drop comes after the accept")
		}
		if st := c.Status(); !f[nft.FwdIPv4] || st.OVPN == nil || st.OVPN.State != VPNActive {
			t.Fatalf("%+v", st.OVPN)
		}
		c.SetOVPN(&OVPN{Port: 1194, Proto: "udp", Subnet4: otun4, LAN: true})
		c.Step(context.Background(), ovpnSnap(kind))
		if strings.Contains(applied(b, TableOVPN), "daddr") {
			t.Error("lan_access on still drops the LAN")
		}
	}
}

// A foreign nmbovpn0 (no alias, or a kind OpenVPN never makes) gets nothing; a clear removes
// the table and forwarding.
func TestOVPNForeignAndClear(t *testing.T) {
	c, b, f := vpnCtl(false)
	c.SetOVPN(&OVPN{Port: 1194, Proto: "udp", Subnet4: otun4})
	s := ovpnSnap("tun")
	l := s.Links[7]
	l.Alias = ""
	s.Links[7] = l
	c.Step(context.Background(), s)
	if applied(b, TableOVPN) != "" || f[nft.FwdIPv4] {
		t.Fatal("a foreign nmbovpn0 got rules")
	}
	c.Step(context.Background(), ovpnSnap("wireguard"))
	if applied(b, TableOVPN) != "" {
		t.Fatal("a wireguard nmbovpn0 got rules")
	}
	c.Step(context.Background(), ovpnSnap("tun"))
	if _, _, ok := c.OVPNSegment(ovpnSnap("tun")); !ok {
		t.Fatal("no segment while active")
	}
	c.SetOVPN(nil)
	c.Step(context.Background(), ovpnSnap("tun"))
	if f[nft.FwdIPv4] || c.Status().OVPN != nil || b.removed == 0 {
		t.Fatal("clear left rules or forwarding")
	}
	if _, _, ok := c.OVPNSegment(ovpnSnap("tun")); ok {
		t.Fatal("segment after clear")
	}
}

// Enforcing: the OpenVPN port of its protocol, and SSH, web, DNS only from the clients, before
// the final drop; no blanket accept of the link.
func TestOVPNInputEnforced(t *testing.T) {
	c, b, _ := vpnCtl(true)
	c.SetOVPN(&OVPN{Port: 443, Proto: "tcp", Subnet4: otun4})
	c.SetRouter(&RouterLinks{LAN: "docker0", WAN: "eth0"})
	c.Step(context.Background(), ovpnSnap("ovpn"))
	for _, name := range []string{TableGuard, TableHost} {
		txt := applied(b, name)
		i, j := strings.Index(txt, `meta l4proto 6 th dport 443 accept`), strings.LastIndex(txt, "drop")
		if i < 0 || i > j || !strings.Contains(txt, `iifname "nmbovpn0" meta l4proto 17 th dport 53 accept`) ||
			!strings.Contains(txt, `iifname "nmbovpn0" meta l4proto 6 th dport 8080 accept`) {
			t.Errorf("%s:\n%s", name, txt)
		}
		if name == TableHost && strings.Contains(txt, `iifname "nmbovpn0" accept`) { // nmb_guard leaves the link to nmb_host
			t.Errorf("%s: blanket accept of the clients", name)
		}
	}
	if !strings.Contains(applied(b, TableNAT), `iifname "nmbovpn0" oifname != "nmbovpn0" accept`) {
		t.Error("router forward does not pass the clients")
	}
}

// A port forward on the OpenVPN port of its protocol is left out.
func TestOVPNPortForwardOff(t *testing.T) {
	c := &Controller{}
	c.SetOVPN(&OVPN{Port: 443, Proto: "tcp", Subnet4: otun4})
	if c.ovpnPort("tcp") != 443 || c.ovpnPort("udp") != 0 {
		t.Fatal(c.ovpnPort("tcp"))
	}
}
