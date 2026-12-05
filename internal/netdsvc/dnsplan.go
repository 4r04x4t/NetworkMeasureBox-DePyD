//go:build !router

package netdsvc

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// The DNS forwarder's upstream choice (orchestrator 2026-12-04): dns_mode auto keeps the line's
// resolvers; custom uses dns_primary and dns_secondary. With dns_fallback_enabled the forwarder
// falls back to dns_fallback_servers when none of the chosen ones is usable. netd hands the
// choice to nmb-adblock in the LAN file it already publishes in router mode (lan.json), the only
// time the forwarder serves.

// DNSKeys are the [network] keys of the choice.
var DNSKeys = []string{"dns_mode", "dns_primary", "dns_secondary", "dns_fallback_enabled", "dns_fallback_servers"}

// DNSPlan is the checked choice.
type DNSPlan struct {
	Upstreams []netip.Addr // custom: primary, secondary; nil: the line's resolvers
	Fallback  []netip.Addr // nil: no fallback
}

// LoadDNS checks the raw values; absent keys take their defaults.
func LoadDNS(raw map[string]string) (DNSPlan, error) {
	t := schema.Load()
	v := map[string]string{}
	for _, k := range DNSKeys {
		key, ok := t.Lookup("network." + k)
		if !ok {
			return DNSPlan{}, fmt.Errorf("%s: not in the spec", k)
		}
		text, found := raw[k]
		if !found {
			text, _ = key.Effective()
		}
		if text == "" {
			continue
		}
		res := value.Check(key, text)
		if !res.OK {
			return DNSPlan{}, fmt.Errorf("%s: invalid", k)
		}
		v[k] = res.Text
	}
	var p DNSPlan
	if v["dns_mode"] == "custom" {
		for _, k := range []string{"dns_primary", "dns_secondary"} {
			if a, err := netip.ParseAddr(v[k]); err == nil {
				p.Upstreams = append(p.Upstreams, a)
			}
		}
		if len(p.Upstreams) == 0 {
			return DNSPlan{}, errors.New("dns_mode custom: dns_primary or dns_secondary is needed")
		}
	}
	if v["dns_fallback_enabled"] == "true" {
		for _, s := range strings.Split(v["dns_fallback_servers"], ",") {
			if a, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
				p.Fallback = append(p.Fallback, a)
			}
		}
	}
	return p, nil
}

func (n *netCtl) dnsPlan() (DNSPlan, error) {
	raw, _, err := netValues(n.root, n.store, DNSKeys)
	if err != nil {
		return DNSPlan{}, err
	}
	return LoadDNS(raw)
}

func addrStrings(as []netip.Addr) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.String())
	}
	return out
}
