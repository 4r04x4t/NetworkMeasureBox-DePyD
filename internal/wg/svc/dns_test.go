//go:build !router

package svc

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// SEC-FLOOD2: a new profile names the box's VPN address first while the forwarder serves the
// VPN link; otherwise (no file, no VPN segment, an address outside the VPN's subnet) only the
// owner's list.
func TestProfileDNS(t *testing.T) {
	dir := t.TempDir()
	s := &Service{LANFile: filepath.Join(dir, "lan.json")}
	set := Defaults()
	set.Subnet4 = netip.MustParsePrefix("10.66.0.1/24")
	if got := s.profileDNS(set); !slices.Equal(got, set.DNS) {
		t.Fatalf("no file: %v", got)
	}
	write := func(body string) {
		if err := os.WriteFile(s.LANFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"link":"lan0","addr":"192.168.50.1/24","segments":[{"link":"ap0","addr":"192.168.51.1/24"},{"link":"nmbwg0","addr":"10.66.0.1/24"}]}`)
	if got := s.profileDNS(set); len(got) != len(set.DNS)+1 || got[0] != netip.MustParseAddr("10.66.0.1") {
		t.Fatalf("with the VPN segment: %v", got)
	}
	write(`{"link":"lan0","addr":"192.168.50.1/24","segments":[{"link":"nmbwg0","addr":"10.99.0.1/24"}]}`)
	if got := s.profileDNS(set); !slices.Equal(got, set.DNS) {
		t.Fatalf("outside the subnet: %v", got)
	}
	write(`{"link":"lan0","addr":"192.168.50.1/24"}`)
	if got := s.profileDNS(set); !slices.Equal(got, set.DNS) {
		t.Fatalf("no VPN segment: %v", got)
	}
}
