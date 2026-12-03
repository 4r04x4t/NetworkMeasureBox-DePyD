package lan

import (
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestDefaults(t *testing.T) {
	c, err := Load(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr.String() != "192.168.100.1/24" || !c.DHCP || c.Start.String() != "192.168.100.100" || c.End.String() != "192.168.100.200" || c.Lease != 12*time.Hour {
		t.Fatalf("%+v", c)
	}
}

// KF-0247: the prefix comes from the settings.
func TestPrefixFromSettings(t *testing.T) {
	c, err := Load(map[string]string{"gateway_ip": "10.1.0.1", "gateway_netmask": "255.255.254.0", "dhcp_range_start": "10.1.1.10",
		"dhcp_range_end": "10.1.1.250", "dhcp_lease_time": "infinite", "dhcp_enabled": "yes"})
	if err != nil || c.Addr.Bits() != 23 || c.Lease != 0 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestRefused(t *testing.T) {
	for _, raw := range []map[string]string{
		{"gateway_netmask": "255.255.255.254"}, {"gateway_netmask": "255.0.255.0"}, {"gateway_ip": "192.168.100.0"},
		{"gateway_ip": "192.168.100.255"}, {"dhcp_range_start": "192.168.101.10"}, {"dhcp_range_start": "192.168.100.210"},
		{"gateway_ip": "192.168.100.150"}, {"gateway_ip": "8.8.8.8"}, {"dhcp_lease_time": "1s"}, {"gateway_ip": "x"},
	} {
		if c, err := Load(raw); err == nil {
			t.Errorf("%v accepted: %+v", raw, c)
		}
	}
	if _, err := Load(map[string]string{"gateway_ip": "192.168.100.150", "dhcp_enabled": "false"}); err != nil {
		t.Errorf("no DHCP: the range is not checked: %v", err)
	}
}
