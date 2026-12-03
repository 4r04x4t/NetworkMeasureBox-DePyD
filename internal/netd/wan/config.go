// Package wan is router mode's WAN plan in nmb-netd (package N-03 WAN; brief N-05 4.2, 4.3):
// how the WAN link gets its address. "dhcp" runs the built-in DHCPv4 client on the link,
// "static" sets network.wan_ip with network.wan_netmask and the default route through
// network.wan_gateway; "pppoe" is not built yet and leaves the link alone. The values are read
// from root's file and checked by the settings' own rules and as a whole before anything is
// changed (N-05 4.3: an invalid mask or gateway is refused, never half applied).
package wan

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// The protocols.
const (
	DHCP   = "dhcp"
	Static = "static"
	PPPoE  = "pppoe"
)

// Keys are the keys of [network] the WAN plan reads.
var Keys = []string{"wan_proto", "wan_ip", "wan_netmask", "wan_gateway"}

// Config is the checked WAN plan.
type Config struct {
	Proto   string
	Addr    netip.Prefix // static: the box's WAN address with its prefix
	Gateway netip.Addr   // static: the default route's next hop
}

// Load checks the raw values; absent keys take their defaults.
func Load(raw map[string]string) (Config, error) {
	t := schema.Load()
	v := map[string]string{}
	for _, k := range Keys {
		key, ok := t.Lookup("network." + k)
		if !ok {
			return Config{}, fmt.Errorf("%s: not in the spec", k)
		}
		text, found := raw[k]
		if !found {
			text, _ = key.Effective()
		}
		if text == "" && k != "wan_proto" {
			continue // an empty address: not set
		}
		res := value.Check(key, text)
		if !res.OK {
			return Config{}, fmt.Errorf("%s: invalid", k)
		}
		v[k] = res.Text
	}
	c := Config{Proto: v["wan_proto"]}
	if c.Proto != Static {
		return c, nil
	}
	return static(c, v)
}

func static(c Config, v map[string]string) (Config, error) {
	ip, err1 := netip.ParseAddr(v["wan_ip"])
	mask, err2 := netip.ParseAddr(v["wan_netmask"])
	gw, err3 := netip.ParseAddr(v["wan_gateway"])
	if err1 != nil || err2 != nil || err3 != nil || !ip.Is4() || !gw.Is4() {
		return Config{}, errors.New("static: wan_ip, wan_netmask and wan_gateway are needed")
	}
	bits := maskBits(mask)
	if bits < 8 || bits > 30 {
		return Config{}, errors.New("wan_netmask: prefix outside 8..30")
	}
	c.Addr, c.Gateway = netip.PrefixFrom(ip, bits), gw
	net, last := c.Addr.Masked(), broadcast(c.Addr)
	switch {
	case !ip.IsGlobalUnicast() || ip == net.Addr() || ip == last:
		return Config{}, errors.New("wan_ip: not a host address of its subnet")
	case !net.Contains(gw) || gw == ip || gw == net.Addr() || gw == last:
		return Config{}, errors.New("wan_gateway: not another host of the WAN subnet")
	}
	return c, nil
}

func maskBits(m netip.Addr) int {
	if !m.Is4() {
		return -1
	}
	b := m.As4()
	n := binary.BigEndian.Uint32(b[:])
	bits := 0
	for n&(1<<31) != 0 {
		bits++
		n <<= 1
	}
	if n != 0 {
		return -1
	}
	return bits
}

func broadcast(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	n := binary.BigEndian.Uint32(b[:]) | (uint32(1)<<(32-p.Bits()) - 1)
	binary.BigEndian.PutUint32(b[:], n)
	return netip.AddrFrom4(b)
}
