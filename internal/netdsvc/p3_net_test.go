//go:build !router

package netdsvc

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/netd/ipv6lan"
)

func TestP3NetPlanners(t *testing.T) {
	dir := t.TempDir()
	conf := "[network]\nlag_mode = 802.3ad\nlag_interfaces = eth0,eth1\nwan2_interface = eth2\nwan2_proto = static\nwan2_ip = 198.51.100.10\nwan2_prefix = 24\nwan2_gateway = 198.51.100.1\n"
	if err := os.WriteFile(filepath.Join(dir, speedconf.FileName), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	src := speedconf.Source{Folder: dir, Owner: uint32(os.Getuid())} // #nosec G115 -- non-negative uid
	lp, err := ReadLAGPlan(src)
	if err != nil || !lp.Enabled || lp.Bond != "bond0" || len(lp.Interfaces) != 2 {
		t.Fatalf("lag plan: %+v err=%v", lp, err)
	}
	bp, err := ReadBackupWANPlan(src)
	if err != nil || bp.Proto != "static" || bp.Gateway.String() != "198.51.100.1" {
		t.Fatalf("backup plan: %+v err=%v", bp, err)
	}
	lan, gw, err := PlanLANIPv6(ipv6lan.PrefixLease{Prefix: netip.MustParsePrefix("2001:db8:abcd::/56")}, 2)
	if err != nil || lan.String() != "2001:db8:abcd:2::/64" || gw.String() != "2001:db8:abcd:2::1" {
		t.Fatalf("ipv6 lan=%s gw=%s err=%v", lan, gw, err)
	}
}
