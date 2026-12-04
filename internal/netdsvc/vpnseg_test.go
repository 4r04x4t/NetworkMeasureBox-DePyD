//go:build !router

package netdsvc

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nmb/internal/netd/firewall"
	"nmb/platform/linux/rtnl"
)

// SEC-FLOOD2: NMB's WireGuard link and its IPv4 address go into the LAN file's segments while
// router mode serves a LAN; a foreign link of that name never does; the file follows the link.
func TestVPNSegmentPublished(t *testing.T) {
	dir := t.TempDir()
	a := &applier{lanFile: filepath.Join(dir, "lan.json"), cur: &firewall.RouterLinks{LAN: "lan0", WAN: "wan0"},
		lan: &ownAddr{Link: "lan0", Prefix: netip.MustParsePrefix("192.168.50.1/24")}}
	snap := func(alias string) *rtnl.Snapshot {
		return &rtnl.Snapshot{Links: map[int32]rtnl.Link{7: {Index: 7, Name: firewall.VPNLink, Kind: "wireguard", Alias: alias}},
			Addrs: []rtnl.Addr{{Link: 7, Prefix: netip.MustParsePrefix("fd00:6e6d::1/64")}, {Link: 7, Prefix: netip.MustParsePrefix("10.66.0.1/24")}}}
	}
	read := func() []segment {
		var f struct {
			Segments []segment `json:"segments"`
		}
		b, err := os.ReadFile(a.lanFile)
		if err != nil || json.Unmarshal(b, &f) != nil {
			t.Fatalf("lan file: %v", err)
		}
		return f.Segments
	}
	a.refreshVPN(snap(firewall.VPNAlias))
	if s := read(); len(s) != 1 || s[0] != (segment{Link: firewall.VPNLink, Addr: "10.66.0.1/24"}) {
		t.Fatalf("segments %+v", s)
	}
	a.refreshVPN(snap("someone:else"))
	if s := read(); len(s) != 0 {
		t.Fatalf("a foreign link published: %+v", s)
	}
	// a second VPN (as OpenVPN will add) and the access point: all within the bound
	old := VPNLinks
	defer func() { VPNLinks = old }()
	VPNLinks = append(slices.Clone(old), VPNLinkSpec{Name: "nmbovpn0", Kind: "tun", Alias: "nmb:openvpn"})
	a.apAddr = &ownAddr{Link: "ap0", Prefix: netip.MustParsePrefix("192.168.51.1/24")}
	two := snap(firewall.VPNAlias)
	two.Links[8] = rtnl.Link{Index: 8, Name: "nmbovpn0", Kind: "tun", Alias: "nmb:openvpn"}
	two.Addrs = append(two.Addrs, rtnl.Addr{Link: 8, Prefix: netip.MustParsePrefix("10.67.0.1/24")})
	a.refreshVPN(two)
	if s := read(); len(s) != 3 || s[0].Link != "ap0" || s[1].Link != firewall.VPNLink || s[2] != (segment{Link: "nmbovpn0", Addr: "10.67.0.1/24"}) {
		t.Fatalf("ap and two VPNs: %+v", s)
	}
}
