package link

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/tune"
)

func TestMain(m *testing.M) { host.Main(m) }

const up = 1 // IFF_UP

func eth(idx int32, n string, carrier bool) rtnl.Link {
	return rtnl.Link{Index: idx, Name: n, ARPType: arphrdEther, Flags: up, Carrier: carrier, ParentDev: "pci"}
}

func addr(idx int32, p string) rtnl.Addr {
	return rtnl.Addr{Link: idx, Prefix: netip.MustParsePrefix(p)}
}

func def(idx int32, gw string, metric uint32, proto uint8) rtnl.Route {
	return rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: netip.MustParseAddr(gw), Link: idx, Metric: metric, Protocol: proto}
}

func snap() *rtnl.Snapshot {
	wg := rtnl.Link{Index: 9, Name: "wg0", Kind: "wireguard", ARPType: arphrdNone, Flags: up}
	return &rtnl.Snapshot{
		Links: map[int32]rtnl.Link{2: eth(2, "lan1", true), 3: eth(3, "eth1", true), 4: eth(4, "eth2", false), 9: wg},
		Addrs: []rtnl.Addr{addr(2, "192.0.2.10/24"), addr(3, "198.51.100.7/24"), addr(4, "203.0.113.9/24"),
			addr(9, "192.0.2.200/32"), {Link: 3, Prefix: netip.MustParsePrefix("2001:db8::7/64")}},
		Routes: []rtnl.Route{def(2, "192.0.2.1", 50, rtnl.ProtoNMB), def(9, "192.0.2.254", 1, 4)},
	}
}

// T-N01-30..-33: the measuring link (brief 3.3).
func TestMeasuringLink(t *testing.T) {
	s := snap()
	cases := []struct {
		name string
		in   Input
		want Result
	}{
		{"pin", Input{Pin: "eth2"}, Result{State: StateOK, Link: "eth2"}},
		{"pin missing", Input{Pin: "eth7"}, Result{State: StateNotFound}},
		{"wired by ifindex", Input{}, Result{State: StateOK, Link: "lan1"}},
		{"wired, WAN first", Input{WAN: "eth1"}, Result{State: StateOK, Link: "eth1"}},
		{"no carrier never wired", Input{WAN: "eth2", SharedLAN: "lan1", Pick: PickEthernet},
			Result{State: StateOK, Link: "eth1"}},
		{"wifi missing", Input{Pick: PickWiFi, WiFi: "wlan0"}, Result{State: StateNotFound}},
		{"router WAN down", Input{Mode: ModeRouter, RouterWAN: "ppp0"}, Result{State: StateNotFound}},
		{"router WAN", Input{Mode: ModeRouter, RouterWAN: "eth2"}, Result{State: StateOK, Link: "eth2"}},
	}
	for _, c := range cases {
		c.in.Snap = s
		got := MeasuringLink(c.in)
		if got.State != c.want.State || got.Link != c.want.Link {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if r := MeasuringLink(Input{Snap: s, Pin: "eth1"}); !r.SourceV6.IsValid() || r.RouteLink != "wg0" {
		t.Errorf("sources: %+v", r)
	}
	if r := MeasuringLink(Input{Snap: s, Mode: ModeRouter, RouterWAN: "x"}); r.Reason != "router_wan_down" {
		t.Errorf("router reason: %+v", r)
	}
}

// T-N01-34: link-local IPv4 is no address (NF-N01-1); a VPN link is never chosen (N01-R03).
func TestMeasuringNoAddressAndVPN(t *testing.T) {
	ll := netip.AddrFrom4([4]byte{169, 254, 3, 4})
	s := &rtnl.Snapshot{Links: map[int32]rtnl.Link{2: eth(2, "eth0", true),
		9: {Index: 9, Name: "wg0", Kind: "wireguard", Flags: up}},
		Addrs:  []rtnl.Addr{{Link: 2, Prefix: netip.PrefixFrom(ll, 16)}, addr(9, "192.0.2.5/32")},
		Routes: []rtnl.Route{def(9, "192.0.2.6", 0, 4)}}
	if r := MeasuringLink(Input{Snap: s, Pin: "eth0"}); r.State != StateNoAddress {
		t.Errorf("link-local: %+v", r)
	}
	if r := MeasuringLink(Input{Snap: s}); r.State != StateNone || r.Reason != "no_link" {
		t.Errorf("vpn chosen: %+v", r)
	}
	if r := MeasuringLink(Input{Snap: s, WAN: "eth0"}); r.State != StateNoAddress || r.Link != "eth0" {
		t.Errorf("wan without address: %+v", r)
	}
}

// T-N01-35: one NMB route per link with the policy's metric; foreign routes untouched (NF-N01-5).
func TestMetricPlan(t *testing.T) {
	s := &rtnl.Snapshot{Routes: []rtnl.Route{def(2, "192.0.2.1", 50, rtnl.ProtoNMB),
		def(2, "192.0.2.1", 100, rtnl.ProtoNMB), def(2, "192.0.2.1", 100, 16)}}
	rm := MetricPlan(s, []Want{{Link: 2, Role: RoleWired}})
	if len(rm) != 1 || rm[0].Metric != 100 || !rm[0].Owned() {
		t.Fatalf("plan %+v", rm)
	}
	for role, m := range map[string]uint32{RoleWired: 50, RoleWiFi: 600, RoleUSBFallback: 900} {
		if got, _ := Metric(role); got != m {
			t.Errorf("%s: %d", role, got)
		}
	}
}

type fakeRoutes struct {
	deleted, replaced []rtnl.Route
	err               error
}

func (f *fakeRoutes) RouteDelete(_ context.Context, r rtnl.Route, _ bool) error {
	f.deleted = append(f.deleted, r)
	return f.err
}
func (f *fakeRoutes) RouteReplace(_ context.Context, r rtnl.Route) error {
	f.replaced = append(f.replaced, r)
	return f.err
}

func deadSnap() *rtnl.Snapshot {
	return &rtnl.Snapshot{Links: map[int32]rtnl.Link{2: eth(2, "eth0", true), 3: eth(3, "eth1", true)},
		Addrs: []rtnl.Addr{addr(3, "198.51.100.7/24")},
		Routes: []rtnl.Route{def(2, "192.0.2.1", 50, rtnl.ProtoNMB), def(2, "192.0.2.1", 100, 16),
			def(3, "198.51.100.1", 60, rtnl.ProtoNMB)}}
}

// T-N01-50..-53: dead routes after the hold, own removed, foreign reported (brief 3.5).
func TestReaperHold(t *testing.T) {
	c := clock.New(time.Unix(1700000000, 0), time.UTC)
	p := NewReaper(nil)
	s := deadSnap()
	if d := p.Scan(s, c.Mono()); len(d) != 0 {
		t.Fatalf("dead before hold: %+v", d)
	}
	c.Advance(9 * time.Second)
	if d := p.Scan(s, c.Mono()); len(d) != 0 {
		t.Fatalf("dead at 9 s: %+v", d)
	}
	c.Advance(time.Second)
	d := p.Scan(s, c.Mono())
	if len(d) != 2 || !d[0].Remove || d[1].Remove || !d[1].Foreign {
		t.Fatalf("dead: %+v", d)
	}
	w := &fakeRoutes{}
	rm := p.Reap(context.Background(), w, d, c.Mono(), nil)
	if len(rm) != 1 || len(w.deleted) != 1 || w.deleted[0].Metric != 50 {
		t.Fatalf("reaped %+v %+v", rm, w.deleted)
	}
	p.Managed = func(int32) bool { return true }
	if d := p.Scan(s, c.Mono()); !d[1].Remove {
		t.Errorf("managed foreign not removed: %+v", d[1])
	}
}

// T-N01-54: an address that comes back resets the hold (a lease renewal).
func TestReaperReset(t *testing.T) {
	c := clock.New(time.Unix(1700000000, 0), time.UTC)
	p := NewReaper(nil)
	s := deadSnap()
	p.Scan(s, c.Mono())
	c.Advance(8 * time.Second)
	ok := *s
	ok.Addrs = append(ok.Addrs, addr(2, "192.0.2.10/24"))
	p.Scan(&ok, c.Mono())
	c.Advance(8 * time.Second)
	if d := p.Scan(s, c.Mono()); len(d) != 0 {
		t.Fatalf("hold not reset: %+v", d)
	}
}

// T-N01-55: linkdown is not dead while the sysctl is on (NF-N01-4); it is for own routes when
// the sysctl failed.
func TestReaperLinkdown(t *testing.T) {
	c := clock.New(time.Unix(1700000000, 0), time.UTC)
	r := def(3, "198.51.100.1", 60, rtnl.ProtoNMB)
	r.Flags = rtnl.RouteLinkDown
	s := &rtnl.Snapshot{Links: map[int32]rtnl.Link{3: eth(3, "eth1", false)},
		Addrs: []rtnl.Addr{addr(3, "198.51.100.7/24")}, Routes: []rtnl.Route{r}}
	for _, failed := range []bool{false, true} {
		p := NewReaper(nil)
		p.Linkdown = failed
		p.Scan(s, c.Mono())
		c.Advance(DeadHold)
		if d := p.Scan(s, c.Mono()); (len(d) == 1) != failed {
			t.Errorf("sysctl failed=%v: %+v", failed, d)
		}
	}
}

// T-N01-56: a multipath route loses only its dead hop (NF-N01-3); failures warn once per 10 min.
func TestReaperMultipath(t *testing.T) {
	c := clock.New(time.Unix(1700000000, 0), time.UTC)
	r := rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
		Protocol: rtnl.ProtoNMB, Hops: []rtnl.Hop{{Link: 2, Gateway: netip.MustParseAddr("192.0.2.1")},
			{Link: 3, Gateway: netip.MustParseAddr("198.51.100.1")}}}
	s := &rtnl.Snapshot{Addrs: []rtnl.Addr{addr(3, "198.51.100.7/24")}, Routes: []rtnl.Route{r}}
	p := NewReaper(nil)
	p.Scan(s, c.Mono())
	c.Advance(DeadHold)
	d := p.Scan(s, c.Mono())
	w := &fakeRoutes{}
	p.Reap(context.Background(), w, d, c.Mono(), nil)
	if len(w.replaced) != 1 || len(w.replaced[0].Hops) != 1 || w.replaced[0].Hops[0].Link != 3 {
		t.Fatalf("replace %+v", w.replaced)
	}
	w.err = errors.New("refused")
	warns := 0
	for i := 0; i < 3; i++ {
		p.Reap(context.Background(), w, d, c.Mono(), func(Dead, error) { warns++ })
		c.Advance(time.Minute)
	}
	if warns != 1 {
		t.Errorf("warns %d", warns)
	}
}

// T-N01-40..-42: the composer's order, limits and one write per change (N01-R06).
func TestCompose(t *testing.T) {
	a := netip.MustParseAddr
	in := ResolverIn{RouteLink: 3, Learned: []Learned{
		{Link: 5, Metric: 600, Servers: []netip.Addr{a("203.0.113.53")}},
		{Link: 3, Metric: 50, Servers: []netip.Addr{a("2001:db8::53"), netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}), a("192.0.2.53")},
			Search: []string{"example.net", "bad name", strings.Repeat("a", 250)}}}}
	r := Compose(in)
	if len(r.Servers) != 2 || r.Servers[0] != a("192.0.2.53") || r.Dropped != 1 {
		t.Fatalf("no v6 default: %+v", r)
	}
	in.HasV6Def = true
	r = Compose(in)
	if len(r.Servers) != 3 || r.Servers[2] != a("2001:db8::53") || len(r.Search) != 1 {
		t.Fatalf("v6 default: %+v", r)
	}
	in.Custom = []netip.Addr{a("198.51.100.53")}
	if r := Compose(in); len(r.Servers) != 1 || r.Servers[0] != a("198.51.100.53") {
		t.Fatalf("custom: %+v", r)
	}
	in.Blocker = a("127.0.0.53")
	in.Override = []netip.Addr{a("192.0.2.99")}
	if r := Compose(in); r.Servers[0] != a("192.0.2.99") {
		t.Fatalf("override: %+v", r)
	}
	w := &fakeResolver{}
	cp := &Composer{W: w}
	for i := 0; i < 3; i++ {
		if _, err := cp.Apply(in); err != nil {
			t.Fatal(err)
		}
	}
	if w.n != 1 || !strings.Contains(string(w.last), "nameserver 192.0.2.99\n") {
		t.Fatalf("writes %d %q", w.n, w.last)
	}
}

type fakeResolver struct {
	n    int
	last []byte
}

func (f *fakeResolver) ResolverSet(b []byte) error { f.n++; f.last = b; return nil }

// T-N01-43: the mode candidate's precedence and 4 s debounce on Mono.
func TestModeCandidate(t *testing.T) {
	c := clock.New(time.Unix(1700000000, 0), time.UTC)
	var m ModeCandidate
	auto := ModeRouter
	in := ModeIn{Auto: func() (string, error) { return auto, nil }}
	if got := m.Step(in, c.Mono()); got.Ready || got.Mode != ModeRouter {
		t.Fatalf("first %+v", got)
	}
	c.Advance(3 * time.Second)
	auto = ModeBridge
	m.Step(in, c.Mono())
	c.Advance(3 * time.Second)
	if got := m.Step(in, c.Mono()); got.Ready {
		t.Fatalf("ready after a change: %+v", got)
	}
	c.Advance(time.Second)
	if got := m.Step(in, c.Mono()); !got.Ready || got.Mode != ModeBridge {
		t.Fatalf("not ready: %+v", got)
	}
	in.Passthrough = true
	if got := m.Step(in, c.Mono()); got.Mode != ModeStandalone || got.Ready {
		t.Fatalf("passthrough %+v", got)
	}
	in = ModeIn{Current: ModeRouter, Auto: func() (string, error) { return "", errors.New("x") }}
	if got := m.Step(in, c.Mono()); got.Mode != ModeRouter || got.Reason != "auto_failed" {
		t.Fatalf("failed auto %+v", got)
	}
}

// T-N01-44: memory_profile by RAM, 512 MiB boundary.
func TestMemoryProfile(t *testing.T) {
	for _, c := range []struct {
		set  string
		ram  uint64
		want string
	}{{"auto", 256 << 20, tune.MemoryLow}, {"auto", 512 << 20, tune.MemoryLow},
		{"auto", 513 << 20, tune.MemoryStandard}, {"auto", 0, tune.MemoryStandard},
		{tune.MemoryLow, 8 << 30, tune.MemoryLow}} {
		if got := MemoryProfile(c.set, c.ram); got != c.want {
			t.Errorf("%s %d: %s", c.set, c.ram, got)
		}
	}
}

type fakeTuner struct {
	applied [][]tune.Setting
	fail    bool
}

func (f *fakeTuner) Apply(p []tune.Setting) tune.Applied {
	f.applied = append(f.applied, p)
	if f.fail {
		return tune.Applied{Failed: []tune.Failure{{Name: p[0].Name, Code: "permission"}}}
	}
	return tune.Applied{}
}
func (f *fakeTuner) Get(tune.Name) (string, error) { return "reno cubic bbr", nil }

// T-N01-57: Required and Basic at start, a failed Required flags linkdown removal.
func TestStartTune(t *testing.T) {
	f := &fakeTuner{}
	if _, failed := StartTune(f, tune.MemoryLow); failed || len(f.applied) != 2 {
		t.Fatalf("start %v %d", failed, len(f.applied))
	}
	if last := f.applied[1]; last[len(last)-1].Value != "bbr" {
		t.Errorf("bbr not chosen: %+v", last[len(last)-1])
	}
	f.fail = true
	if _, failed := StartTune(f, tune.MemoryLow); !failed {
		t.Error("required failure not flagged")
	}
	LinkTune(f, "eth0")
	if n := f.applied[len(f.applied)-1][0].Name.String(); n != "net/ipv4/conf/eth0/ignore_routes_with_linkdown" {
		t.Errorf("per link %s", n)
	}
}
