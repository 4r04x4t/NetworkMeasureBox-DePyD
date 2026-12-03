package wan

import (
	"fmt"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestLoad(t *testing.T) {
	c, err := Load(nil)
	if err != nil || c.Proto != DHCP {
		t.Fatalf("default: %+v %v", c, err)
	}
	c, err = Load(map[string]string{"wan_proto": "static", "wan_ip": "192.0.2.10", "wan_netmask": "255.255.255.0", "wan_gateway": "192.0.2.1"})
	if fmt.Sprint(c, err) != "{static 192.0.2.10/24 192.0.2.1} <nil>" {
		t.Fatalf("%v %v", c, err)
	}
	for _, raw := range []map[string]string{
		{"wan_proto": "static"},
		{"wan_proto": "static", "wan_ip": "192.0.2.10", "wan_netmask": "255.0.255.0", "wan_gateway": "192.0.2.1"},
		{"wan_proto": "static", "wan_ip": "192.0.2.10", "wan_netmask": "255.255.255.0", "wan_gateway": "198.51.100.1"},
		{"wan_proto": "static", "wan_ip": "192.0.2.10", "wan_netmask": "255.255.255.0", "wan_gateway": "192.0.2.10"},
		{"wan_proto": "static", "wan_ip": "192.0.2.255", "wan_netmask": "255.255.255.0", "wan_gateway": "192.0.2.1"},
		{"wan_proto": "static", "wan_ip": "192.0.2.10", "wan_netmask": "255.255.255.255", "wan_gateway": "192.0.2.1"},
		{"wan_proto": "carrier-pigeon"},
		{"wan_proto": "static", "wan_ip": "x", "wan_netmask": "255.255.255.0", "wan_gateway": "192.0.2.1"},
	} {
		if c, err := Load(raw); err == nil {
			t.Errorf("%v: accepted %+v", raw, c)
		}
	}
	if c, err := Load(map[string]string{"wan_proto": "pppoe"}); err != nil || c.Proto != PPPoE {
		t.Fatal(c, err)
	}
}
