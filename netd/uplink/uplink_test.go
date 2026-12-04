package uplink

import (
	"net/netip"
	"testing"
	"time"

	"nmb/platform/linux/rtnl"
)

const arphrdEther = 1

func eth(idx int32, n string, carrier bool) rtnl.Link {
	return rtnl.Link{Index: idx, Name: n, ARPType: arphrdEther, Flags: upFlag, Carrier: carrier, HasCarrier: true}
}

func def(idx int32, gw string, metric uint32) rtnl.Route {
	return rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: netip.MustParseAddr(gw), Link: idx, Metric: metric, Protocol: rtnl.ProtoNMB}
}

func snap() *rtnl.Snapshot {
	return &rtnl.Snapshot{
		Links: map[int32]rtnl.Link{2: eth(2, "eth0", true), 3: eth(3, "eth1", false), 4: eth(4, "wlan0", true),
			5: eth(5, "usb0", true), 9: {Index: 9, Name: "wg0", Kind: "wireguard", Flags: upFlag}},
		Addrs: []rtnl.Addr{{Link: 2, Prefix: netip.MustParsePrefix("192.0.2.10/24")},
			{Link: 4, Prefix: netip.MustParsePrefix("198.51.100.7/24")}, {Link: 9, Prefix: netip.MustParsePrefix("10.0.0.2/32")}},
		Routes: []rtnl.Route{def(2, "192.0.2.1", 50), def(4, "198.51.100.1", 600), def(5, "203.0.113.1", 900), def(9, "10.0.0.1", 1)},
	}
}

// G5a: roles, priority order, states, metrics and the active uplink.
func TestList(t *testing.T) {
	got := List(snap(), Config{Primary: "eth0", Backup: "eth1"})
	want := []struct {
		name, role, state string
		metric            int64 // -1: absent
		active            bool
	}{
		{"eth0", RolePrimary, StateUp, 50, true},
		{"eth1", RoleBackup, StateDown, -1, false},
		{"wlan0", RoleOther, StateUp, 600, false},
		{"usb0", RoleOther, StateNoAddress, 900, false},
	}
	if len(got) != len(want) {
		t.Fatalf("rows %+v", got)
	}
	for i, w := range want {
		g := got[i]
		m := int64(-1)
		if g.Metric != nil {
			m = int64(*g.Metric)
		}
		if g.Name != w.name || g.Role != w.role || g.State != w.state || m != w.metric || g.Active != w.active || g.Priority != i+1 {
			t.Errorf("row %d: %+v metric %d", i, g, m)
		}
	}
}

// G5a: a named link that is gone is not_found and never active; no settings: only route links.
func TestListMissing(t *testing.T) {
	got := List(snap(), Config{Primary: "ppp0"})
	if got[0].State != StateNotFound || got[0].Active || got[0].Metric != nil {
		t.Errorf("missing: %+v", got[0])
	}
	if got := List(snap(), Config{}); len(got) != 3 || got[0].Name != "eth0" || !got[0].Active {
		t.Errorf("unset: %+v", got)
	}
	if got := List(&rtnl.Snapshot{Links: map[int32]rtnl.Link{}}, Config{}); got == nil || len(got) != 0 {
		t.Errorf("empty: %+v", got)
	}
}

// G5a: settings checked by the schema; same link twice is refused; host names skipped.
func TestLoad(t *testing.T) {
	c, err := Load(map[string]string{"wan_interface": "eth0", "wan2_interface": "eth1", "wan_mode": "failover",
		"detection_targets": "1.1.1.1, example.net,2001:db8::1", "failover_timeout_sec": "20"})
	if err != nil || c.Mode != ModeFailover || c.Timeout != 20*time.Second || len(c.Targets) != 2 {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err := Load(nil); err != nil || c.Mode != ModeSingle || c.Timeout != 15*time.Second || len(c.Targets) != 3 {
		t.Errorf("defaults %+v %v", c, err)
	}
	for _, raw := range []map[string]string{{"wan_mode": "magic"}, {"wan_interface": "eth0", "wan2_interface": "eth0"},
		{"failover_timeout_sec": "0"}, {"wan_interface": "a/b"}} {
		if _, err := Load(raw); err == nil {
			t.Errorf("accepted %v", raw)
		}
	}
}
