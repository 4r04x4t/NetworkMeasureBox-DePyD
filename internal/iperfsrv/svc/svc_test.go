//go:build !router

package svc

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/iperfsrv"
	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/netdsvc"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeNetd records what netd was told.
type fakeNetd struct {
	mu   sync.Mutex
	told []bool
}

func (f *fakeNetd) report(_ context.Context, open bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.told = append(f.told, open)
	if open {
		return ctlproto.FirewallOpen
	}
	return ctlproto.FirewallClosed
}

func (f *fakeNetd) last() (bool, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.told) == 0 {
		return false, 0
	}
	return f.told[len(f.told)-1], len(f.told)
}

// newService is a service on a loopback port of its own, state in dir.
func newService(t *testing.T, dir string, nd *fakeNetd, listenErr error) (*Service, *string) {
	t.Helper()
	clk := clock.New(nil, nil)
	addr := new(string)
	v := &Service{Clock: clk, Store: Store{Dir: dir}, Netd: nd.report,
		Server: iperfsrv.New(iperfsrv.Deps{Clock: clk, CPU: iperfsrv.ProcessCPU, Allowed: func(a netip.Addr) bool { return iperfsrv.LANPeer(a, nil) }}),
		Listen: func(ctx context.Context) (net.Listener, error) {
			if listenErr != nil {
				return nil, listenErr
			}
			var lc net.ListenConfig
			ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
			if err == nil {
				*addr = ln.Addr().String()
			}
			return ln, err
		}}
	ctx, cancel := context.WithCancel(context.Background())
	v.Start(ctx)
	done := make(chan struct{})
	go func() { v.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return v, addr
}

// G3C-12: off by default (nothing listens, netd told closed); on listens, tells netd open and
// serves a test; the state is kept (0600).
func TestOnServes(t *testing.T) {
	dir := t.TempDir()
	nd := &fakeNetd{}
	v, addr := newService(t, dir, nd, nil)
	if st := v.Status(); st.State != ctlproto.StateOff || st.Listening || st.Firewall != ctlproto.FirewallClosed || st.Port != 5201 {
		t.Fatalf("default: %+v", st)
	}
	if open, _ := nd.last(); open {
		t.Fatal("netd told open while off")
	}
	rep := v.Call(ctlproto.Request{Verb: ctlproto.VerbSet, State: ctlproto.StateOn})
	if !rep.OK || !rep.Status.Listening || rep.Status.Firewall != ctlproto.FirewallOpen {
		t.Fatalf("on: %+v", rep)
	}
	if _, err := ownClient(*addr); err != nil {
		t.Fatalf("a test against the server: %v", err)
	}
	if st := settled(v); st.Tests != 1 || st.LastCode != "done" {
		t.Errorf("counts %+v", st)
	}
	if fi, err := os.Stat(filepath.Join(dir, stateName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file %v %v", fi, err)
	}
}

// G3C-12b: on is kept across a restart; off closes the port at once and tells netd.
func TestKeptAndOff(t *testing.T) {
	dir := t.TempDir()
	if err := (Store{Dir: dir}).Save(true); err != nil {
		t.Fatal(err)
	}
	nd := &fakeNetd{}
	v, addr := newService(t, dir, nd, nil)
	if st := v.Status(); st.State != ctlproto.StateOn || !st.Listening {
		t.Fatalf("after a restart: %+v", st)
	}
	rep := v.Call(ctlproto.Request{Verb: ctlproto.VerbSet, State: ctlproto.StateOff})
	if open, _ := nd.last(); !rep.OK || rep.Status.Listening || open {
		t.Fatalf("off: %+v", rep)
	}
	if c, err := net.DialTimeout("tcp", *addr, time.Second); err == nil {
		_ = c.Close()
		t.Fatal("the port still answers after off")
	}
	if (Store{Dir: dir}).Load() {
		t.Error("off was not kept")
	}
}

// G3C-13: a port that cannot be opened is listen_failed, netd stays closed; bad requests and
// a damaged state file are refused or read as off.
func TestRefusals(t *testing.T) {
	dir := t.TempDir()
	nd := &fakeNetd{}
	v, _ := newService(t, dir, nd, errors.New("address in use"))
	rep := v.Call(ctlproto.Request{Verb: ctlproto.VerbSet, State: ctlproto.StateOn})
	if open, _ := nd.last(); rep.OK || rep.Code != "listen_failed" || open {
		t.Fatalf("%+v", rep)
	}
	for _, r := range []ctlproto.Request{{Verb: "set_state", State: "maybe"}, {Verb: "status", State: "on"}, {Verb: "x"}} {
		if v.Call(r).Code != "invalid" {
			t.Errorf("%+v taken", r)
		}
	}
	for _, body := range []string{`{"format":"nmb-iperf3/1","on":true,"x":1}`, `{"on":true}`, `{"format":"nmb-iperf3/1","on":"yes"}`} {
		_ = os.WriteFile(filepath.Join(dir, stateName), []byte(body), 0o600)
		if (Store{Dir: dir}).Load() {
			t.Errorf("on from %s", body)
		}
	}
	if _, ok := ctlproto.Decode([]byte(`{"verb":"status","extra":1}`)); ok {
		t.Error("an unknown member was taken")
	}
}

// G3C-14: the control socket answers its peers only (SO_PEERCRED).
func TestCtlGate(t *testing.T) {
	v, _ := newService(t, t.TempDir(), &fakeNetd{}, nil)
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	for _, tc := range []struct {
		peers []uint32
		ok    bool
	}{{[]uint32{me}, true}, {[]uint32{me + 1}, false}} {
		sock := filepath.Join(t.TempDir(), "ctl.sock")
		ln, err := Listen(sock)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = ServeCtl(ctx, ln, tc.peers, v); close(done) }()
		rep, err := ctlproto.Call(ctx, sock, ctlproto.Request{Verb: ctlproto.VerbStatus}, time.Now().Add(5*time.Second))
		if (err == nil && rep.OK) != tc.ok {
			t.Errorf("peers %v: %+v %v", tc.peers, rep, err)
		}
		cancel()
		<-done
	}
}

// G3C-15: netd's answers map to the page's firewall states.
func TestFirewallState(t *testing.T) {
	for want, in := range map[string]struct {
		r   netdsvc.Iperf3Reply
		err error
	}{
		ctlproto.FirewallOpen:        {netdsvc.Iperf3Reply{Applied: true, Open: true, Enforce: true}, nil},
		ctlproto.FirewallNotEnforced: {netdsvc.Iperf3Reply{Applied: true, Open: true}, nil},
		ctlproto.FirewallClosed:      {netdsvc.Iperf3Reply{Applied: true}, nil},
		ctlproto.FirewallRefused:     {netdsvc.Iperf3Reply{Code: "unsupported"}, nil},
		ctlproto.FirewallUnreachable: {netdsvc.Iperf3Reply{}, errors.New("no socket")},
	} {
		if got := firewallState(in.r, in.err); got != want {
			t.Errorf("%+v %v: %s, want %s", in.r, in.err, got, want)
		}
	}
	if firewallState(netdsvc.Iperf3Reply{}, netdsvc.ErrRefused) != ctlproto.FirewallRefused {
		t.Error("refused")
	}
}

// TestHarnessUnit runs under nmb-iperf3.service's own sandbox (tools/unit-harness.sh, as user
// nmb-iperf3): the box's networks are readable (net.InterfaceAddrs over netlink), the state
// folder is writable, and a whole test runs over the server on loopback.
func TestHarnessUnit(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_UNIT_HARNESS") // tools/unit-harness.sh
	if len(iperfsrv.LocalPrefixes()) == 0 {
		t.Fatal("no network of the box is readable under the sandbox")
	}
	v, addr := newService(t, t.TempDir(), &fakeNetd{}, nil)
	if rep := v.Call(ctlproto.Request{Verb: ctlproto.VerbSet, State: ctlproto.StateOn}); !rep.OK {
		t.Fatalf("%+v", rep)
	}
	for _, rev := range []bool{false, true} {
		m, err := runClient(*addr, rev)
		if err != nil || len(m.Server.Streams) != 2 {
			t.Fatalf("reverse=%v: %v %+v", rev, err, m.Server)
		}
	}
	t.Logf("served %+v", v.Status())
}

func ownClient(addr string) (client.Measurement, error) { return runClient(addr, false) }

func runClient(addr string, reverse bool) (client.Measurement, error) {
	cfg := client.Config{Address: addr, Reverse: reverse, Streams: 2, Duration: time.Second, BlockSize: 64 << 10,
		RecvBuffer: 64 << 10, MaxResults: 64 << 10, ClientVersion: "NetworkMeasureBox/test"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	random := func(p []byte) error { _, err := rand.Read(p); return err }
	return client.Run(ctx, cfg, client.Deps{Dial: (&net.Dialer{}).DialContext, Clock: clock.New(nil, nil), Random: random})
}

// settled is the status once the server has ended its side (after the client's).
func settled(v *Service) ctlproto.Status {
	for i := 0; i < 100 && v.Status().Running; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	return v.Status()
}
