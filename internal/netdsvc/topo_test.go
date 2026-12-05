//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/topo"
	fake "nmb/internal/testbed/clock"
	"nmb/platform/linux/rtnl"
)

// fakeTopo records the kernel calls; fail makes one call name fail.
type fakeTopo struct {
	links map[string]rtnl.Link
	calls []string
	fail  string
}

func (f *fakeTopo) did(c string) error {
	f.calls = append(f.calls, c)
	if c == f.fail {
		return errors.New("refused")
	}
	return nil
}
func (f *fakeTopo) add(name string) {
	f.links[name] = rtnl.Link{Index: int32(len(f.links) + 10), Name: name} // #nosec G115 -- a handful of test links
}
func (f *fakeTopo) LinkCreate(_ context.Context, kind, name, _ string) error {
	if err := f.did("create " + kind); err != nil {
		return err
	}
	f.add(name)
	return nil
}
func (f *fakeTopo) LinkCreateBond(_ context.Context, name, _ string, _ rtnl.BondParams) error {
	if err := f.did("create bond"); err != nil {
		return err
	}
	f.add(name)
	return nil
}
func (f *fakeTopo) LinkSetMaster(_ context.Context, i, m int32) error {
	return f.did("master " + f.name(i) + ">" + f.name(m))
}
func (f *fakeTopo) LinkSetUp(_ context.Context, i int32, up bool) error {
	if up {
		return f.did("up " + f.name(i))
	}
	return f.did("down " + f.name(i))
}
func (f *fakeTopo) LinkByName(_ context.Context, n string) (rtnl.Link, error) {
	l, ok := f.links[n]
	if !ok {
		return rtnl.Link{}, errors.New("no link")
	}
	return l, nil
}
func (f *fakeTopo) LinkDeleteOwned(_ context.Context, i int32, kind string) error {
	n := f.name(i)
	delete(f.links, n)
	return f.did("delete " + kind + " " + n)
}
func (f *fakeTopo) name(i int32) string {
	for n, l := range f.links {
		if l.Index == i {
			return n
		}
	}
	return "?"
}

func topoBed() (*ModeCtl, *fakeTopo) {
	f := &fakeTopo{links: map[string]rtnl.Link{}}
	for _, n := range []string{"eth0", "eth1", "eth2"} {
		f.add(n)
	}
	return &ModeCtl{ap: &applier{}, topoK: f}, f
}

func TestTopoBuildAndTeardown(t *testing.T) {
	m, f := topoBed()
	cfg := topo.Config{Passthrough: true, Ports: []string{"eth2"}, LAG: true, LAGPorts: []string{"eth0", "eth1"}}
	m.topoBuild(context.Background(), cfg, "k", clock.Mono{})
	want := []string{"create bond", "down eth0", "master eth0>bond0", "up eth0", "down eth1", "master eth1>bond0", "up eth1",
		"up bond0", "create bridge", "down bond0", "master bond0>br-pass", "up bond0", "down eth2", "master eth2>br-pass",
		"up eth2", "up br-pass"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %v", f.calls)
	}
	v := m.topoView()
	if v.State != TopoBuilding || v.IPDev != "br-pass" || v.Monitor != "bond0" {
		t.Fatalf("%+v", v)
	}
	f.calls = nil
	m.topoTeardown(context.Background())
	if m.topo != nil || !slices.Contains(f.calls, "delete bridge br-pass") || !slices.Contains(f.calls, "delete bond bond0") ||
		!slices.Contains(f.calls, "up eth2") {
		t.Fatalf("teardown %v", f.calls)
	}
}

// A failed step removes what was made and says so.
func TestTopoBuildFailureRollsBack(t *testing.T) {
	m, f := topoBed()
	f.fail = "master eth1>br-pass"
	m.topoBuild(context.Background(), topo.Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "eth0"}, "k", clock.Mono{})
	if v := m.topoView(); v.State != TopoFailed || !slices.Contains(f.calls, "delete bridge br-pass") {
		t.Fatalf("%+v %v", v, f.calls)
	}
}

// No address on the bridge within the wait: rolled back.
func TestTopoNoAddressRollsBack(t *testing.T) {
	m, f := topoBed()
	clk := fake.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)
	t0 := clk.Mono()
	m.topoBuild(context.Background(), topo.Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "eth0"}, "k", t0)
	m.topoWatch(context.Background(), t0.Add(time.Second))
	if m.topoView().State != TopoBuilding {
		t.Fatal("rolled back too early")
	}
	m.topoWatch(context.Background(), t0.Add(topoLinkWait))
	if v := m.topoView(); v.State != TopoRolledBack || v.Codes[0] != "no_address" || !slices.Contains(f.calls, "delete bridge br-pass") {
		t.Fatalf("%+v %v", v, f.calls)
	}
}

func TestHeldWired(t *testing.T) {
	root := fstest.MapFS{
		"run/systemd/netif/links/2": {Data: []byte("ADMIN_STATE=configured\n")},
		"run/systemd/netif/links/3": {Data: []byte("ADMIN_STATE=unmanaged\n")},
		"run/netplan/eth4.conf":     {},
	}
	h := heldWired(root)
	if h("eth0", 2) != "systemd-networkd" || h("eth1", 3) != "" || h("eth4", 9) != "netplan" || h("eth5", 7) != "" {
		t.Fatal("held")
	}
}
