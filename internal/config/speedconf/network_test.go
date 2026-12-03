//go:build !router

package speedconf

import "testing"

// [network] keys of root's file in one read: absent keys are not in the map, other sections
// never count, the last value of a key wins; a missing file is an empty map.
func TestSectionValues(t *testing.T) {
	src := confDir(t, "[web]\ngateway_ip = 1.1.1.1\n[network]\ngateway_ip = 10.0.0.1\ngateway_ip = 10.0.0.2\ndhcp_enabled = false\n")
	got, code := SectionValues(src, "network", []string{"gateway_ip", "dhcp_enabled", "gateway_netmask"})
	if code != "" || len(got) != 2 || got["gateway_ip"] != "10.0.0.2" || got["dhcp_enabled"] != "false" {
		t.Fatalf("%v %q", got, code)
	}
	got, code = SectionValues(confDir(t, ""), "network", []string{"gateway_ip"})
	if code != "" || len(got) != 0 {
		t.Fatalf("missing file: %v %q", got, code)
	}
}
