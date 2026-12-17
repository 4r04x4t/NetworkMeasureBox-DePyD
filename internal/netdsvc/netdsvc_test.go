//go:build !router

package netdsvc

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/netd/uplink"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/tune"
)

func TestMain(m *testing.M) { host.Main(m) }

type fakeKernel struct {
	mu      sync.Mutex
	snap    *rtnl.Snapshot
	notices chan struct{}
	deleted []rtnl.Route
}

func (k *fakeKernel) Current() *rtnl.Snapshot {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.snap
}
func (k *fakeKernel) Notices() <-chan struct{} { return k.notices }
func (k *fakeKernel) RouteDelete(_ context.Context, r rtnl.Route, _ bool) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.deleted = append(k.deleted, r)
	next := *k.snap
	next.Routes = slices.DeleteFunc(slices.Clone(next.Routes), func(x rtnl.Route) bool {
		return x.Metric == r.Metric && x.Link == r.Link && x.Protocol == r.Protocol
	})
	k.snap = &next
	return nil
}
func (k *fakeKernel) RouteReplace(context.Context, rtnl.Route) error { return nil }

type fakeTuner struct{ sets []string }

func (f *fakeTuner) Apply(p []tune.Setting) tune.Applied {
	for _, s := range p {
		f.sets = append(f.sets, s.Name.String())
	}
	return tune.Applied{}
}
func (f *fakeTuner) Get(tune.Name) (string, error) { return "cubic", nil }

func snapshot() *rtnl.Snapshot {
	eth := rtnl.Link{Index: 2, Name: "eth0", ARPType: 1, Flags: 1, Carrier: true, ParentDev: "pci", MAC: net.HardwareAddr{2, 0, 0, 0, 0, 2}}
	wan := rtnl.Link{Index: 3, Name: "eth1", ARPType: 1, Flags: 1, Carrier: true, ParentDev: "pci"}
	def := func(idx int32, gw string, metric uint32, proto uint8) rtnl.Route {
		return rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
			Gateway: netip.MustParseAddr(gw), Link: idx, Metric: metric, Protocol: proto}
	}
	return &rtnl.Snapshot{Links: map[int32]rtnl.Link{2: eth, 3: wan},
		Addrs:  []rtnl.Addr{{Link: 2, Prefix: netip.MustParsePrefix("192.0.2.10/24")}},
		Routes: []rtnl.Route{def(2, "192.0.2.1", 100, 16), def(3, "198.51.100.1", 50, rtnl.ProtoNMB), def(3, "198.51.100.1", 60, 16)}}
}

// The loop tunes at start and per link, keeps the measuring link, removes only NMB's own dead
// default route after the hold and reports the foreign one.
func TestLoop(t *testing.T) {
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	k := &fakeKernel{snap: snapshot(), notices: make(chan struct{})}
	tn := &fakeTuner{}
	l := &Loop{Kernel: k, Tuner: tn, Clock: clk, Memory: tune.MemoryLow,
		Uplinks: func() (uplink.Config, error) { return uplink.Config{Primary: "eth1", Mode: uplink.ModeSingle}, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	k.notices <- struct{}{} // the first step ran
	clk.Advance(10 * time.Second)
	k.notices <- struct{}{}
	k.notices <- struct{}{} // the second step finished
	cancel()
	<-done
	st := l.Status()
	if st.Measuring.State != "ok" || st.Measuring.Link != "eth0" || st.Tune.Profile != tune.MemoryLow {
		t.Fatalf("status %+v", st)
	}
	if len(k.deleted) != 1 || k.deleted[0].Metric != 50 || st.Removed != 1 || len(st.Dead) != 1 || !st.Dead[0].Foreign {
		t.Fatalf("deleted %+v, status %+v", k.deleted, st)
	}
	checkLoopTuneAndUplinks(t, tn, st)
}

// checkLoopTuneAndUplinks: the link-down routes are ignored per link and for all; the uplink
// status names the primary; the resolver has no input yet.
func checkLoopTuneAndUplinks(t *testing.T, tn *fakeTuner, st Status) {
	t.Helper()
	if !slices.Contains(tn.sets, "net/ipv4/conf/eth1/ignore_routes_with_linkdown") ||
		!slices.Contains(tn.sets, "net/ipv4/conf/all/ignore_routes_with_linkdown") {
		t.Fatalf("tuning %v", tn.sets)
	}
	if u := st.Uplinks; u == nil || u.State != "ok" || len(u.Links) != 2 || u.Links[0].Name != "eth1" ||
		u.Links[0].Role != uplink.RolePrimary || !u.Links[0].Active || u.Links[0].State != uplink.StateNoAddress {
		t.Errorf("uplinks %+v", st.Uplinks)
	}
	if st.Resolver != "no_input" {
		t.Errorf("resolver %q", st.Resolver)
	}
}

// serve starts a server for the uids and returns its dial.
func serve(t *testing.T, ctx context.Context, uids []uint32) Dial {
	return serveMode(t, ctx, uids, nil)
}

// serveMode is serve with the mode verbs answered by fn.
func serveMode(t *testing.T, ctx context.Context, uids []uint32, fn func(context.Context, ModeRequest) ModeReply) Dial {
	sock := filepath.Join(t.TempDir(), "netd.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Listener: ln, PeerUIDs: uids, Clock: nmbclock.New(nil, nil), Mode: fn,
		Status: func() Status { return Status{Resolver: "no_input", Measuring: Measuring{State: "ok", Link: "eth0"}} }}
	go func() { _ = s.Serve(ctx) }()
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}
}

// The socket answers status to an allowed uid, nothing to another, and refuses other requests.
func TestServerRead(t *testing.T) {
	clk := nmbclock.New(nil, nil) // the socket deadlines are wall times
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	dial := serve(t, ctx, []uint32{me})
	st, err := Read(ctx, dial, clk)
	if err != nil || st.Measuring.Link != "eth0" {
		t.Fatalf("read %+v %v", st, err)
	}
	c, err := dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("route add\n"))
	b := make([]byte, 64)
	n, _ := c.Read(b)
	_ = c.Close()
	if !strings.Contains(string(b[:n]), "bad_request") {
		t.Fatalf("other request: %q", b[:n])
	}
	if _, err := Read(ctx, serve(t, ctx, []uint32{me + 1}), clk); err == nil {
		t.Fatal("a stranger got an answer")
	}
}

func TestMemTotal(t *testing.T) {
	if got := MemTotal([]byte("MemFree: 1 kB\nMemTotal:  524288 kB\n")); got != 512<<20 {
		t.Fatalf("got %d", got)
	}
	if MemTotal([]byte("MemTotal: x kB\n")) != 0 || MemTotal(nil) != 0 {
		t.Fatal("bad input gave a value")
	}
}

// The unit grants CAP_NET_ADMIN and nothing more, as a non-root user.
func TestUnit(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "systemd", "nmb-netd.service")) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "[") {
			keys = append(keys, l)
		}
	}
	for _, want := range []string{"ExecStart=/usr/bin/nmb-netd --serve", "User=nmb-netd", "NoNewPrivileges=yes",
		"CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_BIND_SERVICE CAP_NET_RAW", "AmbientCapabilities=CAP_NET_ADMIN CAP_NET_BIND_SERVICE CAP_NET_RAW",
		"ProtectSystem=strict", "RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6 AF_PACKET AF_PPPOX", "SystemCallFilter=@system-service",
		"PrivateDevices=yes", "DevicePolicy=closed", "DeviceAllow=/dev/ppp rw", "BindPaths=-/dev/ppp",
		"RuntimeDirectory=" + filepath.Base(filepath.Dir(SocketPath))} {
		if !slices.Contains(keys, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	if slices.Contains(keys, "User=root") {
		t.Error("runs as root")
	}
}

// G5b: a failover route an earlier netd left is removed when failover is off; the foreign
// default routes stay.
func TestFailoverOffRemovesLeftRoute(t *testing.T) {
	s := snapshot()
	s.Routes = append(s.Routes, rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: netip.MustParseAddr("198.51.100.1"), Link: 3, Metric: 10, Protocol: rtnl.ProtoNMB})
	k := &fakeKernel{snap: s}
	l := &Loop{Kernel: k, Clock: clock.New(time.Unix(1700000000, 0), time.UTC),
		Uplinks: func() (uplink.Config, error) { return uplink.Config{Primary: "eth0", Mode: uplink.ModeSingle}, nil },
		Echo:    func(string, netip.Addr, time.Duration) error { t.Error("checked while off"); return nil }}
	l.failoverTick(context.Background(), k.Current())
	l.failoverTick(context.Background(), k.Current())
	if len(k.deleted) != 1 || k.deleted[0].Metric != 10 || l.fo.view.State != uplink.FailoverOff {
		t.Fatalf("deleted %+v view %+v", k.deleted, l.fo.view)
	}
}

func TestIdleConfirmTicksSkipStep(t *testing.T) {
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	k := &fakeKernel{snap: snapshot(), notices: make(chan struct{})}
	var uplinks atomic.Int32
	stepped := make(chan struct{}, 16)
	l := &Loop{Kernel: k, Tuner: &fakeTuner{}, Clock: clk, Memory: tune.MemoryLow,
		Uplinks: func() (uplink.Config, error) {
			uplinks.Add(1)
			stepped <- struct{}{}
			return uplink.Config{Primary: "eth1", Mode: uplink.ModeSingle}, nil
		},
		Echo: func(string, netip.Addr, time.Duration) error { return nil }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	<-stepped
	if err := clk.BlockUntilPending(2, time.Second); err != nil {
		t.Fatal(err)
	}
	for range 15 {
		clk.Advance(ConfirmCheck)
		runtime.Gosched()
	}
	k.notices <- struct{}{}
	<-stepped
	if got := uplinks.Load(); got != 2 {
		t.Fatalf("15 idle confirm ticks triggered %d extra steps (want 2 total incl notice)", got)
	}
	clk.Advance(Backstop)
	<-stepped
	cancel()
	<-done
}
