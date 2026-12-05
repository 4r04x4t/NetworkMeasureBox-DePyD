// Package wan is router mode's WAN plan in nmb-netd (package N-03 WAN; brief N-05 4.2, 4.3):
// how the WAN link gets its address. "dhcp" runs the built-in DHCPv4 client on the link,
// "static" sets network.wan_ip with network.wan_netmask and the default route through
// network.wan_gateway; "pppoe" runs the built-in PPPoE client with network.pppoe_user,
// network.pppoe_password (a secret: never printed) and network.pppoe_service_name. The values are read
// from root's file and checked by the settings' own rules and as a whole before anything is
// changed (N-05 4.3: an invalid mask or gateway is refused, never half applied).
package wan

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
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
var Keys = []string{"wan_proto", "wan_ip", "wan_netmask", "wan_gateway", "wan_mac", "pppoe_user", "pppoe_password", "pppoe_service_name", "pppoe_vlan"}

// Config is the checked WAN plan.
type Config struct {
	Proto   string
	Addr    netip.Prefix // static: the box's WAN address with its prefix
	Gateway netip.Addr   // static: the default route's next hop
	Account Account      // pppoe: the account
	MAC     MAC          // the WAN link's hardware address while router mode runs (zero: the link's own)
}

// MAC is a WAN hardware address; it prints as "set" or "unset" (network.wan_mac is personal).
type MAC [6]byte

// String is the printed form.
func (m MAC) String() string {
	if m == (MAC{}) {
		return "unset"
	}
	return fmt.Sprintf("set-%x", sha256.Sum256(m[:]))[:12] // stands for the value in a plan's key
}

// Account is the account of a PPPoE WAN. Its printed form never shows the user nor the password:
// Sum (a hash of both, for "did the plan change") stands for them.
type Account struct {
	User     Hidden
	Password Hidden
	Service  string
	Sum      [32]byte
}

// Hidden is a value that is printed as "set" or "unset" only.
type Hidden string

// String is the printed form.
func (h Hidden) String() string {
	if h == "" {
		return "unset"
	}
	return "set"
}

// GoString is the %#v form.
func (h Hidden) GoString() string { return h.String() }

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
	if m := v["wan_mac"]; m != "" {
		hw, err := net.ParseMAC(m)
		if err != nil || len(hw) != 6 || hw[0]&1 != 0 || MAC(hw) == (MAC{}) {
			return Config{}, errors.New("wan_mac: a unicast Ethernet address is needed")
		}
		c.MAC = MAC(hw)
	}
	switch c.Proto {
	case Static:
		return static(c, v)
	case PPPoE:
		return pppoe(c, v)
	}
	return c, nil
}

func pppoe(c Config, v map[string]string) (Config, error) {
	user, pass := v["pppoe_user"], v["pppoe_password"]
	switch {
	case user == "" || pass == "":
		return Config{}, errors.New("pppoe: pppoe_user and pppoe_password are needed")
	case len(user) > 255 || len(pass) > 255:
		return Config{}, errors.New("pppoe: user or password longer than 255 bytes")
	case v["pppoe_vlan"] != "" && v["pppoe_vlan"] != "0":
		return Config{}, errors.New("pppoe_vlan: a VLAN for PPPoE is not built yet")
	}
	c.Account = Account{User: Hidden(user), Password: Hidden(pass), Service: v["pppoe_service_name"],
		Sum: sha256.Sum256([]byte(user + "\x00" + pass + "\x00" + v["pppoe_service_name"]))}
	return c, nil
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
