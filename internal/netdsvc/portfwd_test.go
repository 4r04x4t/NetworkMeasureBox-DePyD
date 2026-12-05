//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"io"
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
	"nmb/platform/linux/sockdiag"
)

var fwdLAN = netip.MustParsePrefix("198.51.100.1/26")

func fwdLoop(t *testing.T, file string, router bool) (*Loop, *firewall.Controller) {
	t.Helper()
	be, f := &fwBackend{tables: map[string]bool{}}, &fwd{}
	ctl := &firewall.Controller{Backend: be, Forward: f, Enforce: func() (bool, string) { return false, "off" },
		Conns: func(context.Context, []uint16) ([]sockdiag.Conn, error) { // the owner on eth0 (the LAN)
			return []sockdiag.Conn{{Local: netip.MustParseAddrPort("192.0.2.10:22")}}, nil
		}}
	if router && !ctl.SetRouter(&firewall.RouterLinks{LAN: "eth0", WAN: "eth1"}) {
		t.Fatal("router links")
	}
	l := &Loop{Kernel: &fakeKernel{snap: snapshot(), notices: make(chan struct{})}, Tuner: &fakeTuner{},
		Clock: clock.New(time.Unix(1700000000, 0), time.UTC), Firewall: ctl, ForwardsFile: file,
		LAN: func() netip.Prefix { return fwdLAN }}
	ctl.LAN = l.lanPrefix
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return l, ctl
}

func rule(port uint16, to string) firewall.PortForward {
	return firewall.PortForward{Proto: firewall.ProtoTCP, Port: port, To: netip.MustParseAddr(to), ToPort: 80}
}

// firewall.forward.set: refused outside router mode, refused for a port the box uses or a host
// outside the LAN (with the rule's index), taken and kept in router mode; an empty list always.
func TestLoopForward(t *testing.T) {
	file := filepath.Join(t.TempDir(), "port_forwards.json")
	ctx := context.Background()
	s, _ := fwdLoop(t, "", false)
	if a := s.ForwardCall(ctx, ForwardRequest{Op: OpForwardSet, Rules: []firewall.PortForward{rule(8443, "198.51.100.10")}}); a.Applied || a.Code != CodeNotRouter {
		t.Fatalf("standalone: %+v", a)
	}
	l, _ := fwdLoop(t, file, true)
	for _, c := range []struct {
		r    []firewall.PortForward
		code string
		i    int
	}{
		{[]firewall.PortForward{rule(8443, "198.51.100.10"), rule(22, "198.51.100.10")}, "port_in_use", 1},
		{[]firewall.PortForward{rule(8443, "203.0.113.10")}, "not_in_lan", 0},
		{[]firewall.PortForward{rule(8443, "198.51.100.1")}, "not_in_lan", 0},
	} {
		if a := l.ForwardCall(ctx, ForwardRequest{Op: OpForwardSet, Rules: c.r}); a.Applied || a.Code != c.code || a.Index != c.i {
			t.Errorf("%v: %+v", c.r, a)
		}
	}
	a := l.ForwardCall(ctx, ForwardRequest{Op: OpForwardSet, Rules: []firewall.PortForward{rule(8443, "198.51.100.10")}})
	if !a.Applied || a.Active != 1 || a.Code != "" {
		t.Fatalf("router: %+v", a)
	}
	var kept []firewall.PortForward
	if b, err := os.ReadFile(file); err != nil || json.Unmarshal(b, &kept) != nil || len(kept) != 1 { // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		t.Fatalf("file: %v %v", kept, err)
	}
	if a := l.ForwardCall(ctx, ForwardRequest{Op: OpForwardSet}); !a.Applied || a.Active != 0 {
		t.Fatalf("clear: %+v", a)
	}
}

// The kept list comes back at start.
func TestForwardsKept(t *testing.T) {
	file := filepath.Join(t.TempDir(), "port_forwards.json")
	b, _ := json.Marshal([]firewall.PortForward{rule(8443, "198.51.100.10"), rule(8444, "203.0.113.10")}) // the second outside the live LAN
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l, _ := fwdLoop(t, file, true)
	_ = l.VPNCall(context.Background(), VPNRequest{Op: OpVPNClear}) // a step in Run after the load
	if st := l.Status().Firewall; st == nil || st.PortForwards != 1 || len(st.ForwardsOff) != 1 || st.ForwardsOff[0] != (firewall.ForwardOff{Index: 1, Reason: firewall.OffLAN}) {
		t.Fatalf("not loaded or not checked: %+v", l.Status().Firewall)
	}
}

// A kept file with a member twice is not taken.
func TestForwardsFileDuplicate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "port_forwards.json")
	dup := `[{"proto":"tcp","port":8443,"port":22,"to":"198.51.100.10","to_port":80}]`
	if err := os.WriteFile(file, []byte(dup), 0o600); err != nil {
		t.Fatal(err)
	}
	l, _ := fwdLoop(t, file, true)
	_ = l.VPNCall(context.Background(), VPNRequest{Op: OpVPNClear})
	if st := l.Status().Firewall; st == nil || st.PortForwards != 0 || len(st.ForwardsOff) != 0 {
		t.Fatalf("duplicate member taken: %+v", st)
	}
}

// The socket: nmbd's uid may send the verb; the VPN uid may not; unknown members and an
// over-long list are refused.
func TestServerForwardGate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	var got int
	ask := func(peer, vpnPeer []uint32, line string) string {
		sock := filepath.Join(t.TempDir(), "s")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Listener: ln, PeerUIDs: peer, VPNUIDs: vpnPeer, Clock: nmbclock.New(nil, nil),
			Forward: func(context.Context, ForwardRequest) ForwardReply {
				got++
				return ForwardReply{Applied: true, Index: -1}
			}}
		go func() { _ = s.Serve(ctx) }()
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = c.Write([]byte(line + "\n"))
		b, _ := io.ReadAll(io.LimitReader(c, 512))
		return string(b)
	}
	set := `{"op":"firewall.forward.set","rules":[{"proto":"tcp","port":8443,"to":"198.51.100.10","to_port":443}]}`
	if out := ask([]uint32{me}, nil, set); !strings.Contains(out, `"applied":true`) || got != 1 {
		t.Fatalf("nmbd: %q", out)
	}
	rules := strings.Repeat(`{"proto":"tcp","port":1,"to":"198.51.100.10","to_port":1},`, firewall.MaxForwards+1)
	for _, line := range []string{`{"op":"firewall.forward.set","rules":[],"x":1}`, `{"op":"firewall.forward.set","op":"firewall.forward.set","rules":[]}`,
		`{"op":"firewall.forward.set","rules":[{"proto":"tcp","port":8443,"port":22,"to":"198.51.100.10","to_port":443}]}`, `{"op":"firewall.forward.set","rules":[` + strings.TrimSuffix(rules, ",") + `]}`} {
		if out := ask([]uint32{me}, nil, line); !strings.Contains(out, "bad_request") {
			t.Errorf("%q for %.60s", out, line)
		}
	}
	if out := ask(nil, []uint32{me}, set); !strings.Contains(out, "bad_request") || got != 1 {
		t.Errorf("vpn uid: %q", out)
	}
}
