//go:build !router

package wan

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

const (
	ProtoDHCP   = "dhcp"
	ProtoStatic = "static"
	ProtoPPPoE  = "pppoe"
)

// BackupPlan describes the secondary/backup WAN configuration (wan2_* keys).
type BackupPlan struct {
	Interface    string
	Proto        string
	StaticIP     netip.Prefix
	Gateway      netip.Addr
	PPPoEUser    string
	PPPoEPass    string
	PPPoEService string
}

// ParseBackup parses and validates backup WAN settings from [network] keys.
func ParseBackup(vals map[string]string) (BackupPlan, error) {
	ifc := strings.TrimSpace(vals["wan2_interface"])
	if ifc == "" {
		return BackupPlan{}, nil
	}
	proto := strings.ToLower(strings.TrimSpace(vals["wan2_proto"]))
	if proto == "" {
		proto = ProtoDHCP
	}
	p := BackupPlan{Interface: ifc, Proto: proto}
	switch proto {
	case ProtoDHCP:
		return p, nil
	case ProtoStatic:
		ipStr := strings.TrimSpace(vals["wan2_ip"])
		pfxStr := strings.TrimSpace(vals["wan2_prefix"])
		gwStr := strings.TrimSpace(vals["wan2_gateway"])
		ip, err := netip.ParseAddr(ipStr)
		if err != nil || !ip.Is4() {
			return BackupPlan{}, fmt.Errorf("wan2: invalid static IP %q", ipStr)
		}
		bits, err := strconv.Atoi(pfxStr)
		if err != nil || bits < 1 || bits > 32 {
			return BackupPlan{}, fmt.Errorf("wan2: invalid prefix %q", pfxStr)
		}
		gw, err := netip.ParseAddr(gwStr)
		if err != nil || !gw.Is4() {
			return BackupPlan{}, fmt.Errorf("wan2: invalid gateway %q", gwStr)
		}
		p.StaticIP = netip.PrefixFrom(ip, bits)
		p.Gateway = gw
		return p, nil
	case ProtoPPPoE:
		p.PPPoEUser = strings.TrimSpace(vals["wan2_pppoe_user"])
		p.PPPoEPass = vals["wan2_pppoe_password"]
		p.PPPoEService = strings.TrimSpace(vals["wan2_pppoe_service_name"])
		if p.PPPoEUser == "" || p.PPPoEPass == "" {
			return BackupPlan{}, errors.New("wan2: pppoe user and password required")
		}
		return p, nil
	default:
		return BackupPlan{}, fmt.Errorf("wan2: unsupported proto %q", proto)
	}
}
