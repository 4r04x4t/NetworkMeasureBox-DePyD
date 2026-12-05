package lan

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"time"
)

// Python's range of the Wi-Fi share (netd/wifi_share.py _settings): the 100th to the 200th host
// of the subnet, or the last ones in a smaller subnet.
const (
	shareStartHost = 99
	shareEndHost   = 199
	sharePrefixMin = 8
	sharePrefixMax = 29
)

// SharePlan is the Wi-Fi share's LAN (wifi_share.address, package GAPS-LAST): the box's address
// with its prefix and the DHCP range Python derived from it, with lease. The address must be a
// host of its subnet; a prefix outside 8..29 is refused. An address inside the range is taken as
// Python took it: the range stays, and the DHCP pool never offers the box's own address
// (dhcpd.Pool.Self; Python's dnsmasq skipped it by its ping check).
func SharePlan(addr netip.Prefix, lease time.Duration) (Config, error) {
	if !addr.IsValid() || !addr.Addr().Is4() || addr.Bits() < sharePrefixMin || addr.Bits() > sharePrefixMax {
		return Config{}, errors.New("wifi_share.address: not an IPv4 address with a prefix of 8..29")
	}
	first := binary.BigEndian.Uint32(addr.Masked().Addr().AsSlice()) + 1
	hosts := uint32(1)<<(32-addr.Bits()) - 2
	start := first + min(shareStartHost, hosts-2)
	end := first + min(shareEndHost, hosts-1)
	c := Config{Addr: addr, DHCP: true, Start: addrOf(start), End: addrOf(end), Lease: lease}
	return c, c.checkSubnet()
}

func addrOf(n uint32) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], n)
	return netip.AddrFrom4(b)
}
