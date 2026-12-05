//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netdsvc"
)

// fakeNetd records the reports in order with the kernel's calls.
type fakeNetd struct {
	k    *fakeKernel
	sets []*Settings
}

func (n *fakeNetd) Report(_ context.Context, set *Settings) Forwarding {
	n.sets = append(n.sets, set)
	if n.k != nil {
		n.k.calls = append(n.k.calls, "netd")
	}
	if set == nil {
		return Forwarding{State: "off"}
	}
	return Forwarding{State: "active", Forwarding: true}
}

func withNetd(t *testing.T) (*Service, *fakeKernel, *fakeNetd) {
	t.Helper()
	s, k, _ := newSvc(t)
	n := &fakeNetd{k: k}
	s.Netd = n
	return s, k, n
}

// T-FW-INPUT-1 (nmb-wg side): start reports the port and ranges after the read-back; stop
// tells netd first, then deletes the link; the status carries netd's answer.
func TestNetdReports(t *testing.T) {
	s, k, n := withNetd(t)
	if rep := s.Call(context.Background(), Request{Verb: "start"}); !rep.OK {
		t.Fatal(rep.Code)
	}
	if len(n.sets) != 1 || n.sets[0] == nil || n.sets[0].Port != DefaultPort || k.calls[len(k.calls)-1] != "netd" {
		t.Fatalf("start: %+v %v", n.sets, k.calls)
	}
	if st := s.Status(context.Background()); st.Forwarding.State != "active" || !st.Forwarding.Forwarding {
		t.Fatalf("%+v", st.Forwarding)
	}
	k.calls = nil
	_ = s.Call(context.Background(), Request{Verb: "stop"})
	if n.sets[len(n.sets)-1] != nil || k.calls[0] != "netd" || k.count("delete") != 1 {
		t.Fatalf("stop order: %v", k.calls)
	}
	s.Reconcile(context.Background())
	if n.sets[len(n.sets)-1] != nil {
		t.Fatal("reconcile reported a link that is gone")
	}
}

// KF-0021: a link left running while off is still reported (its port stays open).
func TestNetdRunningWhileOff(t *testing.T) {
	s, _, n := withNetd(t)
	_ = s.Call(context.Background(), Request{Verb: "start"})
	set := s.Store.Settings()
	set.Enabled = false
	_ = s.Store.SaveSettings(set)
	s.Reconcile(context.Background())
	if last := n.sets[len(n.sets)-1]; last == nil {
		t.Fatal("a running link was reported gone")
	}
}

func change(port uint16, sub4, sub6 string) Change {
	return Change{Port: port, Subnet4: sub4, Subnet6: sub6, DNS: []string{"192.0.2.53"}}
}

// Settings: a new port is set in place and read back; netd hears it; reserved ports and bad
// values refused.
func TestSetSettingsPort(t *testing.T) {
	s, k, n := withNetd(t)
	_ = s.Call(context.Background(), Request{Verb: "start"})
	sub4, sub6 := DefaultSubnet4.String(), DefaultSubnet6.String()
	if ok, code := s.SetSettings(context.Background(), change(51821, sub4, sub6)); !ok || code != "" || k.dev.ListenPort != 51821 || k.count("delete") != 0 {
		t.Fatalf("port: %v %q %d", ok, code, k.dev.ListenPort)
	}
	if n.sets[len(n.sets)-1].Port != 51821 {
		t.Fatal("netd not told the new port")
	}
	for _, c := range []Change{change(22, sub4, sub6), change(8080, sub4, sub6)} {
		if _, code := s.SetSettings(context.Background(), c); code != CodePort {
			t.Errorf("%d: %q", c.Port, code)
		}
	}
	zoned := netip.AddrFrom16([16]byte{0xfe, 0x80, 15: 1}).WithZone("eth0").String()
	for _, c := range []Change{change(1, "192.0.2.1/24", sub6), change(1, sub4, "2001:db8::1/64"), change(1, "x", ""), {Port: 1, Subnet4: sub4, DNS: []string{zoned}}} {
		if _, code := s.SetSettings(context.Background(), c); code != CodeInvalid {
			t.Errorf("%+v: %q", c, code)
		}
	}
}

// New ranges with peers are refused (4.1); without peers the link is made again.
func TestSetSettingsRanges(t *testing.T) {
	s, k, _ := withNetd(t)
	_ = s.Call(context.Background(), Request{Verb: "start"})
	add(t, s, "phone")
	other := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 9, 0, 1}), 24).String() // built from bytes: not a documentation block
	if _, code := s.SetSettings(context.Background(), change(51820, other, DefaultSubnet6.String())); code != CodePeersExist {
		t.Fatalf("ranges with peers: %q", code)
	}
	if _, code := s.Delete(context.Background(), "phone"); code != "" {
		t.Fatal(code)
	}
	if ok, code := s.SetSettings(context.Background(), change(51820, other, "")); !ok || code != "" || k.count("delete") != 1 || len(k.addrs) != 1 || k.addrs[0].String() != other {
		t.Fatalf("new range: %v %q %v", ok, code, k.addrs)
	}
	if got := s.Store.Settings(); got.Subnet6.IsValid() || got.DNS[0].String() != "192.0.2.53" || !got.Enabled {
		t.Fatalf("%+v", got)
	}
}

// changeOf is strict: unknown members and more than four DNS servers are refused.
func TestChangeOf(t *testing.T) {
	for _, raw := range []string{``, `{"port":1,"x":1}`, `{"dns":["a","b","c","d","e"]}`, `{} {}`} {
		if _, ok := changeOf(json.RawMessage(raw)); ok {
			t.Errorf("%s read", raw)
		}
	}
}

// The client speaks netd's own verb: a real netdsvc.Server with the VPN uid admits it, and the
// answer is read back into Forwarding.
func TestNetdClientAgainstServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sock := filepath.Join(t.TempDir(), "netd.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	var got netdsvc.VPNRequest
	srv := &netdsvc.Server{Listener: ln, VPNUIDs: []uint32{me}, Clock: nmbclock.New(nil, nil),
		VPN: func(_ context.Context, r netdsvc.VPNRequest) netdsvc.VPNReply {
			got = r
			return netdsvc.VPNReply{Applied: true, Forwarding: true}
		}}
	go func() { _ = srv.Serve(ctx) }()
	set := Defaults()
	f := NetdSocketClient{Path: sock}.Report(ctx, &set)
	if f.State != "off" || !f.Forwarding || got.Op != netdsvc.OpVPNSet || got.Port != DefaultPort || got.Subnet4 != DefaultSubnet4.Masked() || got.Subnet6 != DefaultSubnet6.Masked() {
		t.Fatalf("%+v %+v", f, got)
	}
	if f := (NetdSocketClient{Path: filepath.Join(t.TempDir(), "none")}).Report(ctx, nil); f.State != "unreachable" {
		t.Fatalf("%+v", f)
	}
}

// A port the kernel refuses puts the previous settings back.
func TestSetSettingsRollback(t *testing.T) {
	s, k, _ := withNetd(t)
	_ = s.Call(context.Background(), Request{Verb: "start"})
	k.failCfg = errors.New("busy")
	if ok, code := s.SetSettings(context.Background(), change(51821, DefaultSubnet4.String(), DefaultSubnet6.String())); ok || code == "" {
		t.Fatal("a refused port was reported applied")
	}
	if s.Store.Settings().Port != DefaultPort {
		t.Fatal("settings not put back")
	}
}
