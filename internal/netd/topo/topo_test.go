package topo

import (
	"slices"
	"testing"
)

var wired = []string{"eth0", "eth1", "eth2", "eth3"}

func TestDevices(t *testing.T) {
	c := Config{Passthrough: true, Ports: []string{"eth2"}, LAG: true, LAGPorts: []string{"eth0", "eth1"}}
	if c.IPDevice() != BridgeName || c.Monitor() != BondName || !slices.Equal(c.Members(), []string{"eth0", "eth1", "eth2"}) {
		t.Fatalf("%v %v %v", c.IPDevice(), c.Monitor(), c.Members())
	}
	c = Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "eth0"}
	if c.IPDevice() != BridgeName || c.Monitor() != "eth0" {
		t.Fatal("passthrough alone")
	}
	c = Config{LAG: true, LAGPorts: []string{"eth0", "eth1"}}
	if c.IPDevice() != BondName || c.Monitor() != BondName {
		t.Fatal("aggregation alone")
	}
}

func TestCheck(t *testing.T) {
	none := func(string) string { return "" }
	cases := []struct {
		name string
		c    Config
		sa   bool
		held func(string) string
		want []string
	}{
		{"off", Config{}, false, none, nil},
		{"ok passthrough", Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "eth0"}, true, none, nil},
		{"ok both", Config{Passthrough: true, Ports: []string{"eth2"}, LAG: true, LAGPorts: []string{"eth0", "eth1"}}, true, none, nil},
		{"router mode", Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "eth0"}, false, none, []string{CodeStandalone}},
		{"one lag port", Config{LAG: true, LAGPorts: []string{"eth0", "eth0"}}, true, none, []string{CodeLAGPorts, CodeDuplicate}},
		{"no port", Config{Passthrough: true, Uplink: "eth0"}, true, none, []string{CodeNoPorts}},
		{"overlap", Config{Passthrough: true, Ports: []string{"eth0"}, Uplink: "eth0"}, true, none, []string{CodeOverlap}},
		{"wifi uplink", Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "wlan0"}, true, none, []string{CodeUplinkWired, CodeNotWired}},
		{"no uplink", Config{Passthrough: true, Ports: []string{"eth1"}}, true, none, []string{CodeNoUplink}},
		{"held", Config{Passthrough: true, Ports: []string{"eth1"}, Uplink: "eth0"}, true,
			func(p string) string { return map[string]string{"eth0": "netplan"}[p] }, []string{CodeManaged}},
	}
	for _, c := range cases {
		if got := Check(c.c, wired, c.sa, c.held); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v want %v", c.name, got, c.want)
		}
	}
}

func TestLoad(t *testing.T) {
	c, err := Load(map[string]string{"lan_passthrough_enabled": "true", "passthrough_ports": "eth1, eth2", "lag_enabled": "true", // #nosec G101 -- a refusal code, not a credential
		"lag_ports": "eth0,eth3", "lag_mode": "active-backup", "lag_hash_policy": "layer2"}, "eth0")
	if err != nil || !c.Passthrough || !slices.Equal(c.Ports, []string{"eth1", "eth2"}) || c.Mode != 1 || c.Hash != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := Load(map[string]string{"lag_enabled": "true", "lag_mode": "broadcast"}, ""); err == nil {
		t.Fatal("broadcast taken")
	}
	if _, err := Load(map[string]string{"gateway_ip": "1.2.3.4"}, ""); err == nil {
		t.Fatal("a foreign key taken")
	}
	if c, _ := Load(map[string]string{}, "eth0"); c.Active() || c.Mode != 4 || c.Hash != 1 {
		t.Fatalf("defaults %+v", c)
	}
}
