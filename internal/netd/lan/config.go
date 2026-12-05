// Package lan is router mode's LAN plan in nmb-netd (package N-03 part 4): the box's LAN
// address with its prefix (network.gateway_ip, network.gateway_netmask; KF-0247: the prefix
// comes from the settings, never a fixed /24) and the DHCP server's range and lease
// (network.dhcp_*), read from root's file and checked by the settings' own rules before
// anything is changed.
package lan

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// Keys are the keys of [network] the LAN plan reads.
var Keys = []string{"gateway_ip", "gateway_netmask", "dhcp_enabled", "dhcp_range_start", "dhcp_range_end", "dhcp_lease_time"}

// Config is the checked LAN plan.
type Config struct {
	Addr       netip.Prefix // the box's address with the LAN's prefix
	DHCP       bool
	Start, End netip.Addr
	Lease      time.Duration // 0: infinite
}

// Load checks the raw values (absent keys take their defaults) and the plan as a whole: prefix
// 8..30, the address a host of its subnet, the range inside the subnet, start <= end, and the
// box's own address outside the range.
func Load(raw map[string]string) (Config, error) {
	v, err := values(raw)
	if err != nil {
		return Config{}, err
	}
	gw, mask := netip.MustParseAddr(v["gateway_ip"]), netip.MustParseAddr(v["gateway_netmask"])
	bits := maskBits(mask)
	if bits < 8 || bits > 30 {
		return Config{}, errors.New("gateway_netmask: prefix outside 8..30")
	}
	c := Config{Addr: netip.PrefixFrom(gw, bits), DHCP: v["dhcp_enabled"] == "true",
		Start: netip.MustParseAddr(v["dhcp_range_start"]), End: netip.MustParseAddr(v["dhcp_range_end"])}
	if c.Lease, err = lease(v["dhcp_lease_time"]); err != nil {
		return Config{}, err
	}
	return c, c.check()
}

func values(raw map[string]string) (map[string]string, error) {
	t := schema.Load()
	out := map[string]string{}
	for _, k := range Keys {
		key, ok := t.Lookup("network." + k)
		if !ok {
			return nil, fmt.Errorf("%s: not in the spec", k)
		}
		text, found := raw[k]
		if !found {
			if text, ok = key.Effective(); !ok {
				return nil, fmt.Errorf("%s: no default", k)
			}
		}
		res := value.Check(key, text)
		if !res.OK {
			return nil, fmt.Errorf("%s: invalid", k)
		}
		out[k] = res.Text
	}
	return out, nil
}

func maskBits(m netip.Addr) int {
	if !m.Is4() {
		return -1
	}
	b := m.As4()
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	bits := 0
	for n&(1<<31) != 0 {
		bits++
		n <<= 1
	}
	if n != 0 {
		return -1 // not contiguous
	}
	return bits
}

func lease(s string) (time.Duration, error) {
	if s == "infinite" {
		return 0, nil
	}
	units := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}
	mult, body := time.Second, s
	if u, ok := units[s[len(s)-1]]; ok {
		mult, body = u, s[:len(s)-1]
	}
	n, err := strconv.ParseInt(strings.TrimSpace(body), 10, 32)
	if err != nil {
		return 0, errors.New("dhcp_lease_time: invalid")
	}
	return time.Duration(n) * mult, nil
}

func (c Config) check() error {
	if err := c.checkSubnet(); err != nil {
		return err
	}
	if c.DHCP && !c.Addr.Addr().Less(c.Start) && !c.End.Less(c.Addr.Addr()) {
		return errors.New("dhcp_range: holds the box's own address")
	}
	return nil
}

// checkSubnet is check without the own-address rule: the address a host of its subnet, the
// range inside the subnet and in order.
func (c Config) checkSubnet() error {
	net := c.Addr.Masked()
	last := broadcast(c.Addr)
	switch {
	case c.Addr.Addr() == net.Addr() || c.Addr.Addr() == last:
		return errors.New("gateway_ip: the subnet's own or broadcast address")
	case !c.DHCP:
		return nil
	case !net.Contains(c.Start) || !net.Contains(c.End) || c.Start == net.Addr() || c.End == last:
		return errors.New("dhcp_range: outside the LAN's subnet")
	case c.End.Less(c.Start):
		return errors.New("dhcp_range: end before start")
	}
	return nil
}

// broadcast is the last address of the prefix.
func broadcast(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	n := binary.BigEndian.Uint32(b[:]) | (uint32(1)<<(32-p.Bits()) - 1)
	binary.BigEndian.PutUint32(b[:], n)
	return netip.AddrFrom4(b)
}
