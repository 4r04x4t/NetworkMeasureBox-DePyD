package schema

import (
	"net/netip"
	"strconv"
	"strings"
)

// The vectors of keys/ and rules/ describe the behaviour of the reader and the store (C-01a,
// C-01b), which this package does not have. What can be checked here is checked: that every
// name, code, channel and rule a vector uses exists, that the expected values fit the table,
// and, for the rules made only of comparisons, that the vector's merged values really break
// the rule it names (a small model of rules.json, not the store's rule engine).

// iniValues reads the simple files of the vectors: "[section]" and "key = value" lines.
func iniValues(text string) map[string]string {
	out := map[string]string{}
	section := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && section != "" {
			out[section+"."+strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return out
}

// merged is the defaults of the table under the file's values and then the changes.
func merged(tab *Table, layers ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range tab.Keys() {
		if k.HasDefault {
			out[k.Name] = k.Default
		}
	}
	for _, l := range layers {
		for k, v := range l {
			out[k] = v
		}
	}
	return out
}

// verdict of a rule or a condition: true, false, or unknown (a named check this model lacks).
type verdict int

const (
	vFalse verdict = iota
	vTrue
	vUnknown
)

func cond(c Cond, v map[string]string) verdict {
	if c.Check != "" {
		check, ok := checks()[c.Check]
		if !ok {
			return vUnknown // pf_no_overlap and pf_not_box_port need C-01a's parser and N-11's ports
		}
		args := make([]string, len(c.Keys))
		for i, k := range c.Keys {
			args[i] = v[k]
		}
		return check(args)
	}
	a := v[c.Key]
	switch c.Op {
	case "eq":
		return of(strings.EqualFold(a, c.Value))
	case "ne":
		return of(!strings.EqualFold(a, c.Value))
	case "set":
		return of(a != "" && a != "[]")
	case "ne_key":
		return of(a != v[c.Other])
	case "le":
		return lessEqual(a, v[c.Other])
	}
	return vUnknown
}

func of(b bool) verdict {
	if b {
		return vTrue
	}
	return vFalse
}

func lessEqual(a, b string) verdict {
	if x, err := netip.ParseAddr(a); err == nil {
		if y, err := netip.ParseAddr(b); err == nil {
			return of(x.Compare(y) <= 0)
		}
	}
	x, errA := strconv.ParseFloat(a, 64)
	y, errB := strconv.ParseFloat(b, 64)
	if errA != nil || errB != nil {
		return vUnknown
	}
	return of(x <= y)
}

// broken says whether values break the rule: every when holds and a require does not.
func broken(r Rule, v map[string]string) verdict {
	for _, c := range r.When {
		switch cond(c, v) {
		case vFalse:
			return vFalse
		case vUnknown:
			return vUnknown
		}
	}
	result := vFalse
	for _, c := range r.Require {
		switch cond(c, v) {
		case vFalse:
			return vTrue
		case vUnknown:
			result = vUnknown
		}
	}
	return result
}

func ruleByID(tab *Table, id string) (Rule, bool) {
	for _, r := range tab.Rules() {
		if r.ID == id {
			return r, true
		}
	}
	return Rule{}, false
}

// checks are the named checks of rules.json this model can decide, with their keys in order.
func checks() map[string]func([]string) verdict {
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
			return of(len(a[0]) == 64 && strings.Trim(a[0], "0123456789abcdefABCDEF") == "")
		},
		"not_weak": func(a []string) verdict { return of(a[0] != "NetworkMeasureBox123") },
		"uses_ookla": func(a []string) verdict {
			return of(a[0] == "ookla" || (a[0] == "all" && strings.Contains(a[1], "ookla")))
		},
		"guest_psk_fits_security": guestPSKFits,
		"pf_ip_in_lan":            pfIPInLAN,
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
		return of(len(pw) >= 1 && len(pw) <= 128)
	}
	return of((len(pw) >= 8 && len(pw) <= 63) || len(pw) == 64)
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

func and(a, b verdict) verdict {
	switch {
	case a == vFalse || b == vFalse:
		return vFalse
	case a == vUnknown || b == vUnknown:
		return vUnknown
	}
	return vTrue
}
