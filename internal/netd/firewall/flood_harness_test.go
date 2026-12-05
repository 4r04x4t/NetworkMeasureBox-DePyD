//go:build linux && !router

package firewall

import (
	"context"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	"nmb/platform/linux/nft"
)

// TestHarnessFlood (package SEC-FLOOD2) runs only from tools/flood-harness.sh: as user nmb-netd
// under the [Service] settings of packaging/systemd/nmb-netd.service (its capabilities, the
// system call filter, NoNewPrivileges, ProtectSystem), in a namespace of its own with the links
// wan0 and lan0. It loads, verifies, counts and removes both forms of the flood table there, so
// the sets, meters, connlimit and counters are proven under the real unit's sandbox.
func TestHarnessFlood(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_FLOOD_HARNESS") // tools/flood-harness.sh
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := nft.Open()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = c.Close() }()
	links := []Link{{Name: "wan0", Role: RoleUplink}, {Name: "lan0", Role: RoleLAN}}
	cfg := DefaultFlood()
	cfg.HostFilter, cfg.WGPort = true, 51820
	for _, form := range []struct {
		name   string
		router bool
	}{{"router", true}, {"standalone", false}} {
		tb := FloodModel(links, cfg, form.router)
		if tb == nil {
			t.Fatalf("%s: no table", form.name)
		}
		if err := c.Apply(ctx, []nft.Table{*tb}); err != nil {
			t.Fatalf("%s: apply: %v", form.name, err)
		}
		if d, err := c.Verify(ctx, *tb); d != "" || err != nil {
			t.Fatalf("%s: verify: %q %v", form.name, d, err)
		}
		got, err := c.Counters(ctx, TableFlood)
		if err != nil || len(got) == 0 {
			t.Fatalf("%s: counters %v %v", form.name, got, err)
		}
		if err := c.Remove(ctx, []string{TableFlood}); err != nil {
			t.Fatalf("%s: remove: %v", form.name, err)
		}
		t.Logf("%s: loaded, verified, %d counters read, removed", form.name, len(got))
	}
}
