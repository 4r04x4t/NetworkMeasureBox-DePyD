package config

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/config/value"
)

// pskHexLen is the length of a raw WPA PSK in hex digits.
const (
	pskHexLen    = 64
	pskMinChars  = 8
	pskMaxChars  = 63
	sae3MaxChars = 128
)

// ruleChecks are the named checks of rules.json, with their keys in the rule's order.
func ruleChecks() map[string]func([]string) verdict {
	return map[string]func([]string) verdict{
		"dhcp_range_in_lan": func(a []string) verdict {
			return and(inLAN(a[0], a[2], a[3]), inLAN(a[1], a[2], a[3]))
		},
		"gateway_outside_range": gatewayOutside,
		"guaranteed_not_above_contract": func(a []string) verdict {
			if a[1] == "" || a[1] == "0" || a[1] == "0.0" {
				return vTrue
			}
			return lessEqual(a[0], a[1])
		},
		// the alternative "0" of the *_mb keys means no number (keys.json, KF-0294)
		"cap_needs_number": func(a []string) verdict { return of(a[0] != "cap" || (a[1] != "" && a[1] != "0")) },
		"raw_psk": func(a []string) verdict {
			return of(len(a[0]) == pskHexLen && strings.Trim(a[0], "0123456789abcdefABCDEF") == "")
		},
		"not_weak": func(a []string) verdict { return of(!slices.Contains(value.WeakValues(), a[0])) },
		"uses_ookla": func(a []string) verdict {
			return of(a[0] == "ookla" || (a[0] == "all" && strings.Contains(a[1], "ookla")))
		},
		"guest_psk_fits_security": guestPSKFits,
		"pf_ip_in_lan":            pfIPInLAN,
		"pf_no_overlap":           pfNoOverlap,
	}
}

// gatewayOutside: the gateway (a[0]) is below the range start (a[1]) or above its end (a[2]).
func gatewayOutside(a []string) verdict {
	g, errG := netip.ParseAddr(a[0])
	s, errS := netip.ParseAddr(a[1])
	e, errE := netip.ParseAddr(a[2])
	if errG != nil || errS != nil || errE != nil {
		return vUnknown
	}
	return of(g.Less(s) || e.Less(g))
}

func guestPSKFits(a []string) verdict {
	pw, sec := a[0], a[1]
	switch sec {
	case "open":
		return of(pw == "")
	case "wpa3":
		return of(len(pw) >= 1 && len(pw) <= sae3MaxChars)
	}
	return of((len(pw) >= pskMinChars && len(pw) <= pskMaxChars) || len(pw) == pskHexLen)
}

// inLAN: addr lies in the IPv4 network of gateway/mask.
func inLAN(addr, gateway, mask string) verdict {
	a, errA := netip.ParseAddr(addr)
	g, errG := netip.ParseAddr(gateway)
	m, errM := netip.ParseAddr(mask)
	if errA != nil || errG != nil || errM != nil || !a.Is4() || !g.Is4() || !m.Is4() {
		return vUnknown
	}
	x, y, z := a.As4(), g.As4(), m.As4()
	for i := range x {
		if x[i]&z[i] != y[i]&z[i] {
			return vFalse
		}
	}
	return vTrue
}

// pfIPInLAN: every port-forward rule's ip is a usable host of the LAN (O-F04-160).
func pfIPInLAN(a []string) verdict {
	if a[0] == "" || a[0] == "[]" {
		return vTrue
	}
	var rules []struct {
		IP string `json:"ip"`
	}
	g, errG := netip.ParseAddr(a[1])
	m, errM := netip.ParseAddr(a[2])
	if json.Unmarshal([]byte(a[0]), &rules) != nil || errG != nil || errM != nil || !g.Is4() || !m.Is4() {
		return vUnknown
	}
	result := vTrue
	for _, r := range rules {
		result = and(result, ipUsable(r.IP, g, m))
	}
	return result
}

// ipUsable: ip is in the network of g/m, not its network or broadcast address, not g itself.
func ipUsable(ip string, g, m netip.Addr) verdict {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is4() {
		return vUnknown
	}
	x, gw, mask := a.As4(), g.As4(), m.As4()
	host, all := true, true // host bits all zero (network), all one (broadcast)
	for i := range x {
		if x[i]&mask[i] != gw[i]&mask[i] {
			return vFalse
		}
		host = host && x[i]&^mask[i] == 0
		all = all && x[i]|mask[i] == 0xff
	}
	return of(!host && !all && a != g)
}
