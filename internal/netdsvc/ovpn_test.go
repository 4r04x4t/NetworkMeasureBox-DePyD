//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/firewall"
	ovpnsvc "nmb/internal/ovpn/svc"
	"nmb/internal/testbed/clock"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
)

var otun4 = netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 9, 0, 0}), 24) // not a documentation block

func ovpnSnapshot() *rtnl.Snapshot {
	s := snapshot()
	s.Links[10] = rtnl.Link{Index: 10, Name: firewall.OVPNLink, Kind: "tun", Alias: firewall.OVPNAlias}
	s.Addrs = append(s.Addrs, rtnl.Addr{Link: 10, Prefix: netip.PrefixFrom(otun4.Addr().Next(), 24)})
	return s
}

func ovpnCtl() (*firewall.Controller, *fwBackend, *fwd) {
	be, f := &fwBackend{tables: map[string]bool{}}, &fwd{}
	return &firewall.Controller{Backend: be, Forward: f, Enforce: func() (bool, string) { return false, "off" },
		Conns: func(context.Context, []uint16) ([]sockdiag.Conn, error) { return nil, nil }}, be, f
}

// The verbs are nmb-ovpn's forms.
func TestOVPNVerbsMatchService(t *testing.T) {
	if OpOVPNSet != ovpnsvc.OpOVPNSet || OpOVPNClear != ovpnsvc.OpOVPNClear {
		t.Fatal("verb names differ")
	}
}

// nmb-ovpn's own client over the socket: set applies nmb_ovpn and forwarding, the answer reads
// as active; a WireGuard-held or reserved port is refused; clear removes it. The nmb-ovpn uid
// gets nothing else, and the WireGuard uid gets no OpenVPN verb.
func TestOVPNSocketWithServiceClient(t *testing.T) {
	ctl, be, f := ovpnCtl()
	l := &Loop{Kernel: &fakeKernel{snap: ovpnSnapshot(), notices: make(chan struct{})}, Tuner: &fakeTuner{},
		Clock: clock.New(time.Unix(1700000000, 0), time.UTC), Firewall: ctl}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	serve := func(ovpnUIDs, vpnUIDs []uint32) string {
		sock := filepath.Join(t.TempDir(), "netd.sock")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Listener: ln, OVPNUIDs: ovpnUIDs, OVPN: l.OVPNCall, VPNUIDs: vpnUIDs, VPN: l.VPNCall,
			Clock: nmbclock.New(nil, nil), Status: func() Status { return Status{} }}
		go func() { _ = s.Serve(ctx) }()
		return sock
	}
	cl := ovpnsvc.NetdSocketClient{Path: serve([]uint32{me}, nil)}
	r := ovpnsvc.NetdRequest{Op: ovpnsvc.OpOVPNSet, Port: 1194, Proto: "udp", Subnet4: otun4}
	if a := cl.Report(ctx, r); a.State != firewall.VPNActive || !a.Forwarding || !be.tables[firewall.TableOVPN] || !f.on {
		t.Fatalf("set: %+v", a)
	}
	if a := cl.Report(ctx, ovpnsvc.NetdRequest{Op: ovpnsvc.OpOVPNSet, Port: 22, Proto: "tcp", Subnet4: otun4}); a.State != "refused" {
		t.Fatalf("port 22: %+v", a)
	}
	if a := cl.Report(ctx, ovpnsvc.NetdRequest{Op: ovpnsvc.OpOVPNClear}); a.State != "off" || be.tables[firewall.TableOVPN] || f.on {
		t.Fatalf("clear: %+v", a)
	}
	wgOnly := ovpnsvc.NetdSocketClient{Path: serve(nil, []uint32{me})}
	if a := wgOnly.Report(ctx, r); a.State != "refused" || be.tables[firewall.TableOVPN] {
		t.Fatalf("the WireGuard uid set OpenVPN: %+v", a)
	}
}

// lan.json holds the OpenVPN segment (the box's tunnel address) while router mode serves a LAN
// and nmb_ovpn is verified, and loses it when the server is cleared.
func TestOVPNSegmentPublished(t *testing.T) {
	ctl, _, _ := ovpnCtl()
	k := &fakeKernel{snap: ovpnSnapshot(), notices: make(chan struct{})}
	file := filepath.Join(t.TempDir(), "lan.json")
	m := &ModeCtl{ap: &applier{fw: ctl, k: k, lanFile: file, cur: &firewall.RouterLinks{LAN: "eth0", WAN: "eth1"},
		lan: &ownAddr{Link: "eth0", Prefix: netip.MustParsePrefix("192.0.2.10/24")}}}
	l := &Loop{Kernel: k, Firewall: ctl, Mode: m}
	read := func() []segment {
		var out struct{ Segments []segment }
		b, err := os.ReadFile(file) // #nosec G304 -- the test's own file
		if err != nil || json.Unmarshal(b, &out) != nil {
			t.Fatalf("lan.json: %v", err)
		}
		return out.Segments
	}
	ctl.SetOVPN(&firewall.OVPN{Port: 1194, Proto: "udp", Subnet4: otun4})
	ctl.Step(context.Background(), k.snap)
	l.publishSegments()
	if s := read(); len(s) != 1 || s[0].Link != firewall.OVPNLink || s[0].Addr != "10.9.0.1/24" {
		t.Fatalf("segments %+v", s)
	}
	ctl.SetOVPN(nil)
	ctl.Step(context.Background(), k.snap)
	l.publishSegments()
	if s := read(); len(s) != 0 {
		t.Fatalf("segment after clear: %+v", s)
	}
}
