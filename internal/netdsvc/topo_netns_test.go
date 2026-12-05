//go:build !router

package netdsvc

import (
	"context"
	"testing"
	"time"

	"nmb/internal/netd/topo"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/rtnl"
)

// On a real kernel namespace (GAPS-6 item 7): bond0 of two uplink ports and br-pass of the bond
// and a passthrough port are made as asked, and the teardown removes both and frees the ports.
func TestTopoInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, router, pc := b.Node("box"), b.Node("router"), b.Node("pc")
		b.Cable(box, "eth0", router, "r0")
		b.Cable(box, "eth1", router, "r1")
		b.Cable(box, "eth2", pc, "p0")
		var be *rtnl.Backend
		if err := box.Do(func() (err error) { be, err = rtnl.Open(); return err }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = be.Close() }()
		ctx := tier.RealDeadline(t, 20*time.Second)
		m := &ModeCtl{ap: &applier{}, topoK: be}
		cfg := topo.Config{Passthrough: true, Ports: []string{"eth2"}, LAG: true, LAGPorts: []string{"eth0", "eth1"},
			Mode: 1, Hash: 1}
		if err := m.topoLinks(ctx, cfg); err != nil {
			t.Fatalf("build: %v", err)
		}
		m.topo = &topoRun{cfg: cfg}
		want := map[string]string{"eth0": topo.BondName, "eth1": topo.BondName, topo.BondName: topo.BridgeName, "eth2": topo.BridgeName}
		checkMasters(ctx, t, be, want)
		bond, _ := be.LinkByName(ctx, topo.BondName)
		br, _ := be.LinkByName(ctx, topo.BridgeName)
		if bond.Kind != "bond" || br.Kind != "bridge" || !bond.Owned() || !br.Owned() {
			t.Fatalf("kinds %q %q owned %v %v", bond.Kind, br.Kind, bond.Owned(), br.Owned())
		}
		m.topoTeardown(ctx)
		for _, n := range []string{topo.BondName, topo.BridgeName} {
			if _, err := be.LinkByName(ctx, n); !rtnl.IsNotFound(err) {
				t.Fatalf("%s left: %v", n, err)
			}
		}
		checkMasters(ctx, t, be, map[string]string{"eth0": "", "eth1": "", "eth2": ""})
	})
}

// checkMasters: each link's master is the named one ("" none).
func checkMasters(ctx context.Context, t *testing.T, be *rtnl.Backend, want map[string]string) {
	t.Helper()
	links, err := be.Links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	name := map[int32]string{}
	for _, l := range links {
		name[l.Index] = l.Name
	}
	for _, l := range links {
		if w, ok := want[l.Name]; ok && name[l.Master] != w {
			t.Errorf("%s: master %q, want %q", l.Name, name[l.Master], w)
		}
	}
}
