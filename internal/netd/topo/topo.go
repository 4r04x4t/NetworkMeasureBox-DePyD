// Package topo is LAN passthrough and link aggregation in standalone mode (package GAPS-6 item
// 7; Python nmb/netd/lan_topology.py):
//
//	router ==[uplink port, or bond0 of selected ports]== NMB --[passthrough ports]-- LAN devices
//
// Aggregation joins the selected wired ports into bond0; passthrough bridges the uplink and the
// passthrough ports in br-pass, so the devices behind the box stay on the router's subnet and get
// its DHCP leases. The box's address lives on the top-most device (bridge > bond > port); the
// traffic gate and the cross-traffic count read the monitor device (the uplink, never the bridge:
// a bridge counts only frames for the box itself).
package topo

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The devices netd makes.
const (
	BondName    = "bond0"
	BridgeName  = "br-pass"
	BondAlias   = "nmb:lag"
	BridgeAlias = "nmb:passthrough"
)

// Keys are the [network] keys of the topology.
var Keys = []string{"lan_passthrough_enabled", "passthrough_ports", "lag_enabled", "lag_ports", "lag_mode", "lag_hash_policy"}

// The bond modes and hash policies by name (rtnl.BondParams numbers); broadcast is never offered.
var (
	modes  = map[string]uint8{"balance-rr": 0, "active-backup": 1, "balance-xor": 2, "802.3ad": 4, "balance-tlb": 5, "balance-alb": 6}
	hashes = map[string]uint8{"layer2": 0, "layer3+4": 1, "layer2+3": 2}
)

// Config is the checked request.
type Config struct {
	Passthrough bool
	Ports       []string // passthrough ports
	LAG         bool
	LAGPorts    []string
	Mode        uint8
	Hash        uint8
	Uplink      string // the wired uplink port when LAG is off
}

// Active says whether any topology is asked for.
func (c Config) Active() bool { return c.Passthrough || c.LAG }

// UplinkDevice carries the traffic towards the router.
func (c Config) UplinkDevice() string {
	if c.LAG {
		return BondName
	}
	return c.Uplink
}

// IPDevice holds the box's address.
func (c Config) IPDevice() string {
	if c.Passthrough {
		return BridgeName
	}
	return c.UplinkDevice()
}

// Monitor is the device whose counters include the forwarded traffic.
func (c Config) Monitor() string { return c.UplinkDevice() }

// Members are every port the topology takes (uplink side first).
func (c Config) Members() []string {
	up := []string{c.Uplink}
	if c.LAG {
		up = c.LAGPorts
	}
	if !c.Passthrough {
		return slices.Clone(up)
	}
	return slices.Concat(up, c.Ports)
}

// The refusal codes of Check (the settings page translates them).
const (
	CodeLAGPorts     = "lag_needs_two_ports"
	CodeLAGMode      = "lag_mode_unknown"
	CodeNoPorts      = "passthrough_needs_a_port"
	CodeNotWired     = "port_not_wired"
	CodeUplinkWired  = "uplink_not_wired"
	CodeOverlap      = "port_both_uplink_and_passthrough"
	CodeManaged      = "port_held_by_other_manager"
	CodeNoUplink     = "no_uplink"
	CodeStandalone   = "standalone_mode_only"
	CodeDuplicate    = "port_named_twice"
	errNotInSettings = "topo: not a key of the topology: "
)

// Load reads the raw [network] values (the stored and the file's; schema-checked by the caller)
// and the uplink port (network.wan_interface or the measuring link).
func Load(raw map[string]string, uplink string) (Config, error) {
	c := Config{Passthrough: raw["lan_passthrough_enabled"] == "true", LAG: raw["lag_enabled"] == "true", Uplink: uplink,
		Ports: list(raw["passthrough_ports"]), LAGPorts: list(raw["lag_ports"])}
	for k := range raw {
		if !slices.Contains(Keys, k) {
			return Config{}, errors.New(errNotInSettings + k)
		}
	}
	mode, hash := raw["lag_mode"], raw["lag_hash_policy"]
	if mode == "" {
		mode = "802.3ad"
	}
	if hash == "" {
		hash = "layer3+4"
	}
	var ok1, ok2 bool
	c.Mode, ok1 = modes[mode]
	c.Hash, ok2 = hashes[hash]
	if c.LAG && (!ok1 || !ok2) {
		return Config{}, fmt.Errorf("topo: %s", CodeLAGMode)
	}
	return c, nil
}

func list(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

// Check gives the refusal codes of c on this box: wired are its physical Ethernet ports,
// standalone whether standalone mode runs, held names the manager holding a port ("" none). A
// port held by another manager (netplan, systemd-networkd, NetworkManager) is refused: netd
// cannot move that manager's address to the bridge, so the box's management address would be
// stranded.
func Check(c Config, wired []string, standalone bool, held func(port string) string) []string {
	if !c.Active() {
		return nil
	}
	var out []string
	add := func(code string) {
		if !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	if !standalone {
		add(CodeStandalone)
	}
	if c.LAG && len(uniq(c.LAGPorts)) < 2 {
		add(CodeLAGPorts)
	}
	if c.Passthrough && len(c.Ports) == 0 {
		add(CodeNoPorts)
	}
	if !c.LAG && c.Uplink == "" {
		add(CodeNoUplink)
	}
	if !c.LAG && c.Uplink != "" && !slices.Contains(wired, c.Uplink) {
		add(CodeUplinkWired)
	}
	members := c.Members()
	if len(uniq(members)) != len(members) {
		add(overlapCode(c))
	}
	for _, p := range members {
		if p == "" {
			continue
		}
		if !slices.Contains(wired, p) {
			add(CodeNotWired)
		} else if held != nil && held(p) != "" {
			add(CodeManaged)
		}
	}
	return out
}

func overlapCode(c Config) string {
	up := []string{c.Uplink}
	if c.LAG {
		up = c.LAGPorts
	}
	for _, p := range c.Ports {
		if slices.Contains(up, p) {
			return CodeOverlap
		}
	}
	return CodeDuplicate
}

func uniq(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return slices.Compact(out)
}
