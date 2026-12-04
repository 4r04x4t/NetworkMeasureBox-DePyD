package uplink

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// Modes of network.wan_mode.
const (
	ModeSingle      = "single"
	ModeFailover    = "failover"
	ModeLoadBalance = "loadbalance" // read and shown; balancing is not built (as in Python)
)

// Keys are the [network] keys the uplink view reads.
var Keys = []string{"wan_interface", "wan2_interface", "wan_mode", "failover_timeout_sec", "detection_targets", "wan2_gateway"}

// WebKeys are the uplink keys the web may set through netd's timed net.set (package G5b): a
// change is undone after 300 s unless the owner confirms it, so a primary WAN or failover
// setting that cuts the owner off comes back by itself. failover_timeout_sec and
// detection_targets stay in root's file.
var WebKeys = []string{"wan_interface", "wan2_interface", "wan_mode", "wan2_gateway"}

// Config is the checked uplink settings.
type Config struct {
	Primary string        // network.wan_interface ("": not set)
	Backup  string        // network.wan2_interface ("": not set)
	Gateway netip.Addr    // network.wan2_gateway (invalid: the backup's own default route's)
	Mode    string        // network.wan_mode
	Timeout time.Duration // network.failover_timeout_sec
	Targets []netip.Addr  // the address literals of network.detection_targets (host names are skipped)
}

// Load checks the raw values by the settings' own rules; absent keys take their defaults.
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
		if text == "" && (k == "wan_interface" || k == "wan2_interface" || k == "wan2_gateway") {
			continue
		}
		res := value.Check(key, text)
		if !res.OK {
			return Config{}, fmt.Errorf("%s: invalid", k)
		}
		v[k] = res.Text
	}
	secs, err := strconv.ParseFloat(v["failover_timeout_sec"], 64)
	if err != nil {
		return Config{}, fmt.Errorf("failover_timeout_sec: %w", err)
	}
	c := Config{Primary: v["wan_interface"], Backup: v["wan2_interface"], Mode: v["wan_mode"],
		Timeout: time.Duration(secs * float64(time.Second))}
	if g := v["wan2_gateway"]; g != "" {
		if c.Gateway, err = netip.ParseAddr(g); err != nil {
			return Config{}, fmt.Errorf("wan2_gateway: %w", err)
		}
	}
	if c.Backup != "" && c.Backup == c.Primary {
		return Config{}, fmt.Errorf("wan2_interface: the same link as wan_interface")
	}
	for _, h := range strings.Split(v["detection_targets"], ",") {
		if a, err := netip.ParseAddr(strings.TrimSpace(h)); err == nil {
			c.Targets = append(c.Targets, a.Unmap())
		}
	}
	return c, nil
}
