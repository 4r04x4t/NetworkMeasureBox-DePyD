//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/firewall"
	"nmb/internal/testbed/clock"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
)

var tun4 = netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 8, 0, 0}), 24) // not a documentation block

// vpnLoop runs a loop with the firewall over a snapshot holding NMB's WireGuard link.
func vpnLoop(t *testing.T) (*Loop, *fwBackend, *fwd) {
	t.Helper()
	snap := snapshot()
	snap.Links[9] = rtnl.Link{Index: 9, Name: firewall.VPNLink, Kind: "wireguard", Alias: firewall.VPNAlias}
	be, f := &fwBackend{tables: map[string]bool{}}, &fwd{}
	ctl := &firewall.Controller{Backend: be, Forward: f, Enforce: func() (bool, string) { return false, "off" },
		Conns: func(context.Context, []uint16) ([]sockdiag.Conn, error) { return nil, nil }}
	l := &Loop{Kernel: &fakeKernel{snap: snap, notices: make(chan struct{})}, Tuner: &fakeTuner{},
		Clock: clock.New(time.Unix(1700000000, 0), time.UTC), Firewall: ctl}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return l, be, f
}

// vpn.set through the loop: nmb_vpn applied, forwarding on, the answer says so; vpn.clear
// removes it; invalid inputs change nothing.
func TestLoopVPN(t *testing.T) {
	l, be, f := vpnLoop(t)
	ctx := context.Background()
	a := l.VPNCall(ctx, VPNRequest{Op: OpVPNSet, Port: 51820, Subnet4: tun4})
	if !a.Applied || a.VPN == nil || a.VPN.State != firewall.VPNActive || !a.Forwarding || !be.tables[firewall.TableVPN] || !f.on {
		t.Fatalf("set: %+v %+v", a, a.VPN)
	}
	if a := l.VPNCall(ctx, VPNRequest{Op: OpVPNSet, Port: 22, Subnet4: tun4}); a.Applied || a.Code != "invalid" || !be.tables[firewall.TableVPN] {
		t.Fatalf("port 22 taken: %+v", a)
	}
	a = l.VPNCall(ctx, VPNRequest{Op: OpVPNClear})
	if !a.Applied || a.VPN != nil || be.tables[firewall.TableVPN] || f.on {
		t.Fatalf("clear: %+v", a)
	}
}

// The socket: the VPN uid gets the VPN verbs only; nmbd's uid gets no VPN verb; unknown members
// are refused.
func TestServerVPNGate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	var got []VPNRequest
	vpn := func(_ context.Context, r VPNRequest) VPNReply {
		got = append(got, r)
		return VPNReply{Applied: true}
	}
	ask := func(peer, vpnPeer []uint32, line string) string {
		sock := filepath.Join(t.TempDir(), "netd.sock")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Listener: ln, PeerUIDs: peer, VPNUIDs: vpnPeer, VPN: vpn, Clock: nmbclock.New(nil, nil),
			Status: func() Status { return Status{Resolver: "no_input"} },
			Mode:   func(context.Context, ModeRequest) ModeReply { return ModeReply{Applied: true} }}
		go func() { _ = s.Serve(ctx) }()
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = c.Write([]byte(line + "\n"))
		b := make([]byte, 512)
		n, _ := c.Read(b)
		return string(b[:n])
	}
	set := `{"op":"vpn.set","port":51820,"subnet4":"` + tun4.String() + `"}`
	if out := ask(nil, []uint32{me}, set); !strings.Contains(out, `"applied":true`) || len(got) != 1 || got[0].Subnet4 != tun4 {
		t.Fatalf("vpn uid: %q %+v", out, got)
	}
	for _, line := range []string{"status", `{"op":"mode.set","mode":"standalone","change_id":"x"}`, `{"op":"vpn.set","port":1,"x":1}`} {
		if out := ask(nil, []uint32{me}, line); !strings.Contains(out, "bad_request") {
			t.Errorf("vpn uid got %q for %s", out, line)
		}
	}
	if out := ask([]uint32{me}, nil, set); !strings.Contains(out, "bad_request") || len(got) != 1 {
		t.Fatalf("nmbd's uid sent a VPN verb: %q", out)
	}
	var r VPNRequest
	if json.Unmarshal([]byte(set), &r) != nil || r.Port != 51820 {
		t.Fatal("form")
	}
}
