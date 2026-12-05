package firewall

import (
	"context"
	"strings"
	"testing"
	"time"

	tclock "nmb/internal/testbed/clock"
	"nmb/platform/linux/nft"
)

// countingBackend is fakeBackend with counters.
type countingBackend struct {
	fakeBackend
	counts map[string]nft.Counts
}

func (c *countingBackend) Counters(_ context.Context, table string) (map[string]nft.Counts, error) {
	if table != TableFlood {
		return map[string]nft.Counts{}, nil
	}
	return c.counts, nil
}

// SEC-FLOOD: the rule build. Router mode guards every uplink, never a LAN; the bounds come from
// the settings; echo comes before anything that could accept; the forward chain limits only
// forwarded ports; standalone guards only the box's own services and is off by default.
func TestFloodModel(t *testing.T) {
	links := []Link{{Name: "lan0", Role: RoleLAN}, {Name: "wan0", Role: RoleUplink}, {Name: "ppp0", Role: RoleUplink}}
	if FloodModel(links, DefaultFlood(), false) != nil {
		t.Error("standalone filter on by default")
	}
	cfg := DefaultFlood()
	cfg.SynPerSource, cfg.EchoRate = 7, 3
	tb := FloodModel(links, cfg, true)
	if tb == nil || tb.Name != TableFlood || len(tb.Chains) != 2 || tb.Chains[0].Priority >= nft.PrioFilter-5 {
		t.Fatalf("router table %+v", tb)
	}
	checkRouterFloodText(t, tb)
	if FloodModel([]Link{{Name: "lan0", Role: RoleLAN}}, DefaultFlood(), true) != nil {
		t.Error("a flood table without an uplink")
	}
	checkHostFilter(t, links)
}

// checkRouterFloodText: the router table's rules on the uplinks, none on the LAN, every one
// dropping and counting.
func checkRouterFloodText(t *testing.T, tb *nft.Table) {
	t.Helper()
	text := nft.Text(*tb)
	for _, want := range []string{`iifname "wan0" ct state 0x1 counter comment "invalid" drop`,
		`iifname "ppp0" icmp type 8 limit rate over 3/second burst 6 packets counter comment "echo" drop`,
		`icmpv6 type 128 limit rate over 3/second`,
		`update @syn4 { ip saddr limit rate over 7/second burst 14 packets }`,
		`update @syn6 { ip6 saddr limit rate over 7/second`,
		`ct status 0x20 ct state 0x8 add @conn4 { ip saddr ct count over 300 }`,
		"set syn4 { type ipv4_addr; size 65535; flags dynamic,timeout; timeout 60s; }"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, `"lan0"`) {
		t.Error("a LAN rule in the flood table")
	}
	for _, r := range tb.Chains[0].Rules {
		if r.Stmt != nft.Drop || r.Counter == "" {
			t.Errorf("rule %s: every flood rule drops and counts", nft.RuleText(r))
		}
	}
}

// checkHostFilter: standalone guards only the box's own services, the same at every step.
func checkHostFilter(t *testing.T, links []Link) {
	t.Helper()
	cfg := FloodConfig{HostFilter: true, WGPort: 51820}
	h := FloodModel(links, cfg, false)
	if h == nil || h.Chains[0].Priority <= nft.PrioFilter || len(h.Chains) != 1 {
		t.Fatalf("host filter %+v", h)
	}
	ht := nft.Text(*h)
	if !strings.Contains(ht, "th dport 8080") || !strings.Contains(ht, "th dport 5201") || !strings.Contains(ht, "th dport 51820") ||
		strings.Contains(ht, "icmp") || strings.Contains(ht, "iifname") {
		t.Errorf("host filter text:\n%s", ht)
	}
	if nft.Text(*FloodModel(links, cfg, false)) != ht {
		t.Error("the host filter is not the same twice (applied again at every step)")
	}
}

// SEC-FLOOD: the alert rises when the drop rate jumps to a flood, not for a steady low level,
// and clears when the rate falls; the counters reach the status.
func TestFloodAlert(t *testing.T) {
	clk := tclock.New(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), time.UTC)
	be := &countingBackend{counts: map[string]nft.Counts{}}
	c := &Controller{Backend: be, Clock: clk, Flood: DefaultFlood}
	c.router = &RouterLinks{LAN: "lan0", WAN: "wan0"}
	links := []Link{{Name: "lan0", Role: RoleLAN}, {Name: "wan0", Role: RoleUplink}}
	total := uint64(0)
	stepWith := func(perMin uint64) *FloodStatus {
		clk.Advance(time.Minute)
		total += perMin
		be.counts = map[string]nft.Counts{CountSynSrc: {Packets: total}}
		c.floodStep(context.Background(), links)
		return c.st.Flood
	}
	stepWith(0)
	for range 5 {
		if f := stepWith(300); f.Alert || f.State != FloodActive {
			t.Fatalf("steady low level: %+v", f)
		}
	}
	if f := stepWith(60000); !f.Alert || f.Alerts != 1 || f.PerMin != 60000 || f.Counters[CountSynSrc] != total {
		t.Fatalf("flood: %+v", f)
	}
	if f := stepWith(50000); !f.Alert || f.Alerts != 1 {
		t.Fatalf("still a flood, one alert: %+v", f)
	}
	if f := stepWith(100); f.Alert {
		t.Fatalf("not cleared: %+v", f)
	}
	if f := stepWith(70000); !f.Alert || f.Alerts != 2 {
		t.Fatalf("second flood: %+v", f)
	}
}
