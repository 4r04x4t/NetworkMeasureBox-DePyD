package firewall

import (
	"net/netip"
	"strings"
	"testing"

	"nmb/internal/testbed/reserved"
	"nmb/platform/linux/nft"
)

func lanHost(n int) netip.Addr { return reserved.IPv4(reserved.BlockISP, n) }

func lan24() netip.Prefix { return netip.PrefixFrom(lanHost(1), 24) }

// The forwards become one dnat rule per uplink in nmb_nat's prerouting chain; the forward
// chain stays as it was; no list, no chain.
func TestPortForwardModel(t *testing.T) {
	r := RouterLinks{LAN: "docker0", WAN: "eth0", PPP: "ppp0"}
	fs := []PortForward{{Proto: ProtoTCP, Port: 8443, To: lanHost(10), ToPort: 443}, {Proto: ProtoUDP, Port: 27015, To: lanHost(11), ToPort: 27015}}
	txt := ""
	for _, tb := range RouterModel(Roles(snap()), []string{"eth0"}, r, fs...) {
		txt += nft.Text(tb)
	}
	for _, up := range []string{"eth0", "ppp0"} {
		for _, want := range []string{
			`iifname "` + up + `" meta nfproto ipv4 meta l4proto 6 th dport 8443 dnat ip to ` + lanHost(10).String() + `:443`,
			`iifname "` + up + `" meta nfproto ipv4 meta l4proto 17 th dport 27015 dnat ip to ` + lanHost(11).String() + `:27015`} {
			if !strings.Contains(txt, want) {
				t.Errorf("model lacks %q", want)
			}
		}
	}
	if !strings.Contains(txt, "type nat hook prerouting priority -100") {
		t.Error("no prerouting chain")
	}
	if strings.Contains(routerText(r), "prerouting") {
		t.Error("a chain without forwards")
	}
}

func TestCheckForwards(t *testing.T) {
	ok := PortForward{Proto: ProtoTCP, Port: 8443, To: lanHost(10), ToPort: 443}
	if i, code := CheckForwards([]PortForward{ok}, lan24(), 51820); code != "" {
		t.Fatal(i, code)
	}
	cases := map[string]func(f *PortForward){
		"invalid":     func(f *PortForward) { f.Proto = "sctp" },
		"port_in_use": func(f *PortForward) { f.Port = PortSSH },
		"not_in_lan":  func(f *PortForward) { f.To = wanHost() },
	}
	for want, change := range cases {
		f := ok
		change(&f)
		if _, code := CheckForwards([]PortForward{f}, lan24(), 51820); code != want {
			t.Errorf("%s: got %q", want, code)
		}
	}
	for _, bad := range []PortForward{{Proto: ProtoUDP, Port: 51820, To: lanHost(10), ToPort: 1}, {Proto: ProtoUDP, Port: 68, To: lanHost(10), ToPort: 1},
		{Proto: ProtoTCP, Port: 80, To: lanHost(10), ToPort: 1}, {Proto: ProtoTCP, Port: 1, To: lanHost(10), ToPort: 0}} {
		if _, code := CheckForwards([]PortForward{bad}, lan24(), 51820); code == "" {
			t.Errorf("%+v taken", bad)
		}
	}
	for _, a := range []netip.Addr{lanHost(1), lan24().Masked().Addr(), bcast(), netip.IPv6Loopback()} {
		f := ok
		f.To = a
		if _, code := CheckForwards([]PortForward{f}, lan24(), 0); code != "not_in_lan" {
			t.Errorf("%v: %q", a, code)
		}
	}
	if _, code := CheckForwards([]PortForward{ok, ok}, lan24(), 0); code != "duplicate" {
		t.Errorf("duplicate: %q", code)
	}
	long := make([]PortForward, MaxForwards+1)
	if _, code := CheckForwards(long, lan24(), 0); code != "too_many" {
		t.Errorf("too many: %q", code)
	}
}

// TestActiveForwards: the controller takes only a valid list and turns each forward off for
// the reason that applies (no LAN, the VPN's port, a LAN that moved).
func TestActiveForwards(t *testing.T) {
	ok := PortForward{Proto: ProtoTCP, Port: 8443, To: lanHost(10), ToPort: 443}
	c := &Controller{}
	if c.SetForwards([]PortForward{ok, ok}) || !c.SetForwards([]PortForward{ok}) || len(c.Forwards()) != 1 {
		t.Error("controller list")
	}
	o := ok
	o.Proto = ProtoUDP
	c.forwards = []PortForward{ok, o}
	if on, off := c.activeForwards(); len(on) != 0 || len(off) != 2 || off[0].Reason != OffNoLAN {
		t.Errorf("no LAN: %v %v", on, off)
	}
	lan := lan24()
	c.LAN = func() netip.Prefix { return lan }
	if on, off := c.activeForwards(); len(on) != 2 || len(off) != 0 {
		t.Errorf("LAN: %v %v", on, off)
	}
	c.vpn = &VPN{Port: 8443}
	if on, off := c.activeForwards(); len(on) != 1 || len(off) != 1 || off[0] != (ForwardOff{1, OffVPNPort}) {
		t.Errorf("the VPN's port forwarded: %v %v", on, off)
	}
	lan = netip.PrefixFrom(wanHost(), 24) // the LAN moved: no target is in it now
	if on, off := c.activeForwards(); len(on) != 0 || off[0] != (ForwardOff{0, OffLAN}) {
		t.Errorf("LAN moved: %v %v", on, off)
	}
}

func wanHost() netip.Addr { return reserved.IPv4(reserved.BlockBoxWAN, 9) }

func bcast() netip.Addr {
	b := lanHost(1).As4()
	b[3] = 255
	return netip.AddrFrom4(b)
}
