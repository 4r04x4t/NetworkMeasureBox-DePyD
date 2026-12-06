//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"nmb/internal/netd/firewall"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/netd/mode"
)

type memStore struct{ p *mode.Pending }

func (s *memStore) Load() (*mode.Pending, error) { return s.p, nil }
func (s *memStore) Save(p mode.Pending) error    { s.p = &p; return nil }
func (s *memStore) Clear() error                 { s.p = nil; return nil }

func netBed(t *testing.T, rootConf string) (*ModeCtl, string) {
	t.Helper()
	root, dir := t.TempDir(), t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil { // #nosec G302 -- a folder; a umask of 002 leaves it group-writable, refused as root's
		t.Fatal(err)
	}
	if rootConf != "" {
		if err := os.WriteFile(filepath.Join(root, "nmb.conf"), []byte(rootConf), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewModeCtl(nil, nil, nil, &memStore{}, "", func() int64 { return 1000 }, func(string, ...any) {}).
		WithNet(speedconf.Source{Folder: root, Owner: uint32(os.Getuid())}, filepath.Join(dir, "network.json"), filepath.Join(dir, "pending.json")) // #nosec G115 -- a uid fits
	return m, dir
}

func TestNetSetConfirmRevert(t *testing.T) {
	m, dir := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"gateway_ip": "10.9.0.1",
		"dhcp_range_start": "10.9.0.100", "dhcp_range_end": "10.9.0.200", "pppoe_password": "secret-pw"}}, now)
	if !a.Applied || a.ConfirmBy != 1300 {
		t.Fatalf("%+v", a)
	}
	g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now)
	if g.Values["gateway_ip"] != "10.9.0.1" || g.Values["pppoe_password"] != SecretSet || g.Pending != "c1" {
		t.Fatalf("get %+v", g)
	}
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c2", Values: map[string]string{"gateway_ip": "10.8.0.1"}}, now); a.Code != mode.CodePending {
		t.Fatalf("second while pending: %+v", a)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err != nil {
		t.Fatal("no pending record")
	}
	// not confirmed: back to the earlier values after 300 s
	m.netTick(ctx, now.Add(299*time.Second))
	if m.net.pending == nil {
		t.Fatal("reverted early")
	}
	m.netTick(ctx, now.Add(301*time.Second))
	if g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["gateway_ip"] != "" || g.Pending != "" {
		t.Fatalf("not reverted: %+v", g)
	}
	// confirmed: kept
	m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c3", Values: map[string]string{"dhcp_lease_time": "24h"}}, now)
	if a := m.netCall(ctx, NetRequest{Op: OpNetConfirm, ChangeID: "nope"}, now); a.Code != mode.CodeUnknownChange {
		t.Fatalf("%+v", a)
	}
	if a := m.netCall(ctx, NetRequest{Op: OpNetConfirm, ChangeID: "c3"}, now); !a.Applied {
		t.Fatalf("%+v", a)
	}
	m.netTick(ctx, now.Add(time.Hour))
	if g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["dhcp_lease_time"] != "24h" {
		t.Fatalf("confirmed value lost: %+v", g)
	}
}

func TestNetRefusals(t *testing.T) {
	m, _ := netBed(t, "[network]\ngateway_ip = 192.168.50.1\n")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	for _, c := range []struct {
		vals      map[string]string
		code, key string
	}{
		{map[string]string{"gateway_ip": "10.0.0.1"}, CodeLockedByFile, "gateway_ip"},
		{map[string]string{"mode": "mode_a"}, CodeBadValue, "mode"},
		{map[string]string{"lacp_rate": "x"}, CodeUnknownKey, "lacp_rate"},
		{map[string]string{"dhcp_range_start": "not an address"}, CodeBadValue, "dhcp_range_start"},
		{map[string]string{"wan_proto": "carrier-pigeon"}, CodeBadValue, "wan_proto"},
	} {
		a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: c.vals}, now)
		if a.Applied || a.Code != c.code || a.Key != c.key {
			t.Errorf("%v: %+v", c.vals, a)
		}
	}
	// each value good, the plan not: the DHCP range outside the LAN
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"dhcp_range_start": "10.1.1.1"}}, now); a.Code != mode.CodeInvalid {
		t.Fatalf("plan: %+v", a)
	}
	if g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["dhcp_range_start"] != "192.168.100.100" && g.Values["dhcp_range_start"] != "" {
		t.Fatalf("refused plan kept: %+v", g)
	}
	if g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["gateway_ip"] != "192.168.50.1" || len(g.Locked) != 1 {
		t.Fatalf("%+v", g)
	}
	// G5b: the uplink keys are the web's; the backup WAN must not be the primary
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"wan_mode": "sometimes"}}, now); a.Code != CodeBadValue || a.Key != "wan_mode" {
		t.Fatalf("wan_mode: %+v", a)
	}
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"wan_interface": "eth1", "wan2_interface": "eth1"}}, now); a.Code != mode.CodeInvalid {
		t.Fatalf("same WAN twice: %+v", a)
	}
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "bad id!", Values: map[string]string{"wan_proto": "dhcp"}}, now); a.Code != mode.CodeInvalid {
		t.Fatalf("%+v", a)
	}
}

// A change left pending by a restart is undone at the next start.
func TestNetRestoreAtStart(t *testing.T) {
	m, _ := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"wan_proto": "dhcp"}}, now)
	m2 := NewModeCtl(nil, nil, nil, &memStore{}, "", func() int64 { return 0 }, func(string, ...any) {}).
		WithNet(m.net.root, m.net.store.file, m.net.store.pending)
	m2.net.restoreAtStart()
	if g := m2.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["wan_proto"] != "" {
		t.Fatalf("%+v", g)
	}
}

func TestLoadDNS(t *testing.T) {
	p, err := LoadDNS(nil)
	if err != nil || p.Upstreams != nil || len(p.Fallback) != 4 {
		t.Fatalf("defaults: %+v %v", p, err)
	}
	p, err = LoadDNS(map[string]string{"dns_mode": "custom", "dns_primary": "203.0.113.1", "dns_secondary": "", "dns_fallback_enabled": "false"})
	if err != nil || len(p.Upstreams) != 1 || p.Upstreams[0].String() != "203.0.113.1" || p.Fallback != nil {
		t.Fatalf("custom: %+v %v", p, err)
	}
	if _, err := LoadDNS(map[string]string{"dns_mode": "custom", "dns_primary": "", "dns_secondary": ""}); err == nil {
		t.Fatal("custom without a server accepted")
	}
	if _, err := LoadDNS(map[string]string{"dns_primary": "not an address"}); err == nil {
		t.Fatal("bad address accepted")
	}
}

// The published LAN file carries the owner's choice for nmb-adblock.
func TestPublishCarriesDNS(t *testing.T) {
	m, dir := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"dns_mode": "custom", "dns_primary": "203.0.113.1"}}, now); !a.Applied {
		t.Fatalf("%+v", a)
	}
	m.ap.lanFile = filepath.Join(dir, "lan.json")
	m.ap.cur, m.ap.lan = &firewall.RouterLinks{LAN: "lan0", WAN: "wan0"}, &ownAddr{Link: "lan0", Prefix: netip.MustParsePrefix("192.168.100.1/24")}
	m.ap.publish()
	b, err := os.ReadFile(m.ap.lanFile) // #nosec G304 -- the test's own file
	if err != nil || !strings.Contains(string(b), `"upstreams":["203.0.113.1","8.8.8.8"]`) || !strings.Contains(string(b), `"fallback":["1.1.1.1"`) || strings.Contains(string(b), "segments") {
		t.Fatalf("%s %v", b, err)
	}
	m.ap.apAddr = &ownAddr{Link: "wlan0", Prefix: netip.MustParsePrefix("192.168.101.1/24")}
	m.ap.publish()
	if b, err = os.ReadFile(m.ap.lanFile); err != nil || !strings.Contains(string(b), `"segments":[{"link":"wlan0","addr":"192.168.101.1/24"}]`) { // #nosec G304 -- the test's own file
		t.Fatalf("%s %v", b, err)
	}
}

func TestNetScenarioDeadlineAndRevert(t *testing.T) {
	m, _ := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	v := map[string]string{"dhcp_lease_time": "24h"}
	for _, r := range []NetRequest{
		{ChangeID: "c1", DeadlineS: 2700},         // a long confirm time only for the self test
		{ChangeID: "selftest-1", DeadlineS: 2701}, // over 45 min
		{ChangeID: "selftest-1", DeadlineS: 59},   // under the minimum
	} {
		r.Op, r.Values = OpNetSet, v
		if a := m.netCall(ctx, r, now); a.Applied || a.Code != mode.CodeInvalid {
			t.Fatalf("%+v: %+v", r, a)
		}
	}
	a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "selftest-2", DeadlineS: 2700, Values: v}, now)
	if !a.Applied || a.ConfirmBy != 1000+2700 {
		t.Fatalf("%+v", a)
	}
	m.netTick(ctx, now.Add(44*time.Minute))
	if m.net.pending == nil {
		t.Fatal("reverted before 45 min")
	}
	if a := m.netCall(ctx, NetRequest{Op: OpNetRevert, ChangeID: "other"}, now); a.Code != mode.CodeUnknownChange {
		t.Fatalf("%+v", a)
	}
	if a := m.netCall(ctx, NetRequest{Op: OpNetRevert, ChangeID: "selftest-2"}, now); !a.Applied {
		t.Fatalf("%+v", a)
	}
	if g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["dhcp_lease_time"] != "" || g.Pending != "" {
		t.Fatalf("not reverted: %+v", g)
	}
	// the 45-minute watchdog itself
	m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "selftest-3", DeadlineS: 2700, Values: v}, now)
	m.netTick(ctx, now.Add(2701*time.Second))
	if g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now); g.Values["dhcp_lease_time"] != "" || g.Pending != "" {
		t.Fatalf("watchdog did not restore: %+v", g)
	}
}
