//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
)

// routeKernel records the routes written.
type routeKernel struct {
	fakeKernel
	added []rtnl.Route
	fail  bool
}

func (k *routeKernel) RouteReplace(_ context.Context, r rtnl.Route) error {
	if k.fail {
		return errors.New("refused")
	}
	k.added = append(k.added, r)
	return nil
}

// wiredSnap: eth0 cabled with an address and a foreign default route of metric 100; eth1
// cabled without an address; eth2 without a cable; wlan0 with the lower foreign metric.
func wiredSnap() *rtnl.Snapshot {
	l := func(idx int32, name string, carrier bool) rtnl.Link {
		return rtnl.Link{Index: idx, Name: name, ARPType: 1, Flags: 1, Carrier: carrier}
	}
	def := func(idx int32, gw string, metric uint32, proto uint8) rtnl.Route {
		return rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
			Gateway: netip.MustParseAddr(gw), Link: idx, Metric: metric, Protocol: proto}
	}
	return &rtnl.Snapshot{
		Links: map[int32]rtnl.Link{2: l(2, "eth0", true), 3: l(3, "eth1", true), 4: l(4, "eth2", false), 5: l(5, "wlan0", true)},
		Addrs: []rtnl.Addr{{Link: 2, Prefix: netip.MustParsePrefix("192.0.2.10/24")},
			{Link: 5, Prefix: netip.MustParsePrefix("198.51.100.10/24")}},
		Routes: []rtnl.Route{def(2, "192.0.2.1", 100, 3), def(3, "192.0.2.1", 100, 3), def(5, "198.51.100.1", 600, 3)},
	}
}

// NETGAPS 2: the own wired route goes on the cabled port with an address only, via its foreign
// gateway with metric 50; once there it is not added again; Wi-Fi is never given it.
func TestWiredPriority(t *testing.T) {
	m, _ := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	snap := wiredSnap()
	k := &routeKernel{fakeKernel: fakeKernel{snap: snap}}
	m.ap.k = k
	a := m.netCall(ctx, NetRequest{Op: OpNetWired}, now)
	want := rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.0.2.1"),
		Link: 2, Metric: 50, Protocol: rtnl.ProtoNMB}
	if !a.Applied || !slices.Equal(a.Wired, []string{"eth0"}) || len(k.added) != 1 || !reflect.DeepEqual(k.added[0], want) {
		t.Fatalf("%+v %+v", a, k.added)
	}
	snap.Routes = append(snap.Routes, want)
	if a := m.netCall(ctx, NetRequest{Op: OpNetWired}, now); !a.Applied || len(a.Wired) != 0 || len(k.added) != 1 {
		t.Fatalf("again: %+v %+v", a, k.added)
	}
	checkPortSpeeds(t, m, now)
}

// checkPortSpeeds: the ports list carrier, the speed the kernel knows and the priority.
func checkPortSpeeds(t *testing.T, m *ModeCtl, now nmbclock.Mono) {
	t.Helper()
	ctx := context.Background()
	m.sysRead = func(p string) []byte {
		return map[string][]byte{"/sys/class/net/eth0/speed": []byte("1000\n"), "/sys/class/net/eth2/speed": []byte("-1\n")}[p]
	}
	p := m.netCall(ctx, NetRequest{Op: OpNetPorts}, now).Ports
	if len(p) != 3 || p[0].Name != "eth0" || !p[0].Carrier || p[0].Speed == nil || *p[0].Speed != 1000 || !p[0].Priority ||
		p[1].Speed != nil || p[1].Priority || p[2].Carrier || p[2].Speed != nil {
		t.Fatalf("ports %+v", p)
	}
}

// NETGAPS 2: refused without a kernel view, in router mode, and a failed write is no success.
func TestWiredRefusals(t *testing.T) {
	m, _ := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	if a := m.netCall(ctx, NetRequest{Op: OpNetWired}, now); a.Applied || a.Code != CodeUnsupported {
		t.Fatalf("no kernel: %+v", a)
	}
	k := &routeKernel{fakeKernel: fakeKernel{snap: wiredSnap()}, fail: true}
	m.ap.k = k
	if a := m.netCall(ctx, NetRequest{Op: OpNetWired}, now); a.Applied || a.Code != mode.CodeApplyFailed {
		t.Fatalf("write failed: %+v", a)
	}
	m.sw.Start(ctx, link.ModeRouter)
	k.fail = false
	if a := m.netCall(ctx, NetRequest{Op: OpNetWired}, now); a.Applied || a.Code != CodeRouterMode || len(k.added) != 0 {
		t.Fatalf("router mode: %+v %+v", a, k.added)
	}
	for _, name := range []string{"", ".", "..", "a/b", "../x"} {
		if _, ok := linkSpeed(func(string) []byte { return []byte("1000") }, name); ok {
			t.Errorf("%q read", name)
		}
	}
}
