//go:build !router

package server_test

import (
	"net/netip"
	"testing"
	"time"

	"nmb/internal/web/server"
)

// Package S-01h, the default login's peers and networks (D5(a)); the rest is in
// credentials_test.go.

// TestDefaultOnlyPrivatePeer (D5(a)): which peers take the default on a trusted network.
func TestDefaultOnlyPrivatePeer(t *testing.T) {
	ifaces := map[string]string{"203.0.113.1": "tailscale0", "203.0.113.2": "eth1", "203.0.113.3": "wg0"}
	b := defaultBed(t, func(c *server.Config) {
		c.Trust = trustEverything
		c.Interface = func(local netip.AddrPort) (string, bool) {
			name := ifaces[local.Addr().String()]
			return name, name == "wg0"
		}
	})
	type peerCase struct {
		peer, local string
		ok          bool
	}
	cases := []peerCase{
		{"127.0.0.1", "203.0.113.2", true}, {"::1", "203.0.113.2", true}, {"10.1.2.3", "203.0.113.2", true},
		{"172.16.0.9", "203.0.113.2", true}, {"172.31.255.1", "203.0.113.2", true}, {"192.168.0.9", "203.0.113.2", true},
		{"fc00::9", "203.0.113.2", true}, {"fd12::1", "203.0.113.2", true}, {"fe80::1", "203.0.113.2", true},
		{"::ffff:192.168.1.5", "203.0.113.2", true}, {"::ffff:10.0.0.1", "203.0.113.2", true},
		{"100.64.0.0", "203.0.113.1", true}, {"100.127.255.255", "203.0.113.1", true}, {"::ffff:100.64.0.1", "203.0.113.1", true},
		{"100.64.0.1", "203.0.113.3", true},  // listed in trusted_interfaces
		{"100.64.0.1", "203.0.113.2", false}, // eth1: neither tailscale* nor listed
		{"100.63.255.255", "203.0.113.1", false}, {"100.128.0.0", "203.0.113.1", false}, {"192.0.2.1", "203.0.113.2", false},
		{"::ffff:192.0.2.1", "203.0.113.2", false}, {"2001:db8::1", "203.0.113.2", false}, {"198.51.100.9", "203.0.113.1", false},
	}
	for i, c := range cases {
		failed := b.login.Stats().Failed
		remote := netip.AddrPortFrom(netip.MustParseAddr(c.peer), uint16(1000+i)).String() // #nosec G115 -- small test index
		r := req{local: c.local + ":80", remote: remote, host: c.local}
		_, a := b.signInAs(r, "admin")
		if c.ok {
			want(t, c.peer+" via "+c.local, a, 200, "")
			continue
		}
		want(t, c.peer+" via "+c.local, a, 401, server.CodeBadCredentials)
		if b.login.Stats().Failed != failed+1 {
			t.Fatalf("%s: the refused default was not counted", c.peer)
		}
		b.clk.Advance(time.Minute) // keep the global pause away
	}
}

// TestCGNATNeedsTailscaleInterface (D5(a), RFC 6598): 100.64/10 on a trusted interface that is
// neither tailscale* nor listed is refused; the address alone never counts.
func TestCGNATNeedsTailscaleInterface(t *testing.T) {
	for _, c := range []struct {
		iface  string
		listed bool
		ok     bool
	}{{"eth0", false, false}, {"", false, false}, {"tailscale0", false, true}, {"tailscale1", false, true}, {"eth0", true, true},
		{"xtailscale0", false, false}} {
		if got := server.DefaultPeer(netip.MustParseAddr("100.64.0.1"), c.iface, c.listed); got != c.ok {
			t.Errorf("%q listed %v: %v", c.iface, c.listed, got)
		}
	}
	b := defaultBed(t, func(c *server.Config) {
		c.Trust = trustEverything
		c.Interface = func(netip.AddrPort) (string, bool) { return "eth0", false }
	})
	_, a := b.signInAs(req{local: "203.0.113.2:80", remote: "100.64.0.1:5000", host: "203.0.113.2"}, "admin")
	want(t, "CGNAT on eth0", a, 401, server.CodeBadCredentials)
	nilIface := defaultBed(t, func(c *server.Config) { c.Trust = trustEverything })
	_, a = nilIface.signInAs(req{local: "203.0.113.2:80", remote: "100.64.0.1:5000", host: "203.0.113.2"}, "admin")
	want(t, "CGNAT without an interface source", a, 401, server.CodeBadCredentials)
}

// TestDefaultRefusedUntrustedNetwork (D5(a)): on a network that is not trusted the default is
// never taken, even while the first start lets the login route through.
func TestDefaultRefusedUntrustedNetwork(t *testing.T) {
	b := defaultBed(t, func(c *server.Config) { c.Trust = trustOf })
	far := req{local: untrusted, remote: "192.168.1.9:5", host: "192.0.2.1"}
	_, a := b.signInAs(far, "admin")
	want(t, "untrusted network", a, 403, server.CodeUntrustedNetwork)
	b.first.Store(true)
	_, a = b.signInAs(far, "admin")
	want(t, "untrusted network, first start open", a, 401, server.CodeBadCredentials)
}

// TestInterfaceTrust: Trust and Interface come from one table (re-check note on D5(a)).
func TestInterfaceTrust(t *testing.T) {
	it := server.InterfaceTrust{Listed: []string{"br-lan", "tailscale0"}, Lookup: func(a netip.Addr) (string, bool) {
		n, ok := map[string]string{"192.0.2.10": "br-lan", "198.51.100.10": "tailscale0", "203.0.113.40": "wan"}[a.String()]
		return n, ok
	}}
	for _, c := range []struct {
		local  string
		trust  server.Network
		name   string
		listed bool
	}{{"127.0.0.1:80", server.NetTrusted, "", false}, {"192.0.2.10:80", server.NetTrusted, "br-lan", true},
		{"198.51.100.10:80", server.NetTrusted, "tailscale0", true}, {"203.0.113.40:80", server.NetUntrusted, "wan", false},
		{"198.51.100.99:80", server.NetUnknown, "", false}, {"[fe80::1%br-lan]:80", server.NetTrusted, "br-lan", true},
		{"[::ffff:192.0.2.10]:80", server.NetTrusted, "br-lan", true}} {
		ap := netip.MustParseAddrPort(c.local)
		name, listed := it.Interface(ap)
		if it.Trust(ap) != c.trust || name != c.name || listed != c.listed {
			t.Errorf("%s: trust %v name %q listed %v", c.local, it.Trust(ap), name, listed)
		}
	}
}
