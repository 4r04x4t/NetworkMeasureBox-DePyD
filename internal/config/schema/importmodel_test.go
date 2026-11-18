package schema

import (
	"encoding/json"
	"net/netip"
	"slices"
	"sort"
	"strings"
)

// importModel runs the import algorithm of O-F04-168/179 on the model: the keys of the text the
// channel may write and that no other code refused are applied; every refuse rule broken on the
// merged result refuses each applied key it names (the first such rule in rules.json's order
// names the code); then again with those keys dropped, until nothing changes (at most one round
// per rule). A rule broken by the current file alone refuses nothing, since the import changed
// none of its keys. ok is false when a rule over an applied key has a verdict the model cannot
// decide.
func importModel(tab *Table, current, applied map[string]string) (refused map[string]string, ok bool) {
	refused = map[string]string{}
	left := map[string]string{}
	for k, v := range applied {
		left[k] = v
	}
	for range len(tab.Rules()) + 1 {
		values := merged(tab, current, left)
		round := map[string]string{}
		for _, r := range tab.Rules() {
			names := slices.ContainsFunc(r.Keys, func(k string) bool { _, in := left[k]; return in })
			if r.Effect != "refuse" || !names {
				continue
			}
			switch broken(r, values) {
			case vUnknown:
				return nil, false
			case vTrue:
				refuseNamed(r, left, round)
			}
		}
		if len(round) == 0 {
			return refused, true
		}
		for k, code := range round {
			refused[k] = code
			delete(left, k)
		}
	}
	return refused, true
}

func refuseNamed(r Rule, left, round map[string]string) {
	for _, k := range r.Keys {
		if _, in := left[k]; in && round[k] == "" {
			round[k] = r.Code
		}
	}
}

// checkImportModel compares the vector's rule refusals and changed keys with the model's.
func (c checker) checkImportModel(in vIn, out vOut, text map[string]string) bool {
	applied := map[string]string{}
	other := map[string]bool{}
	for _, r := range out.Output.Refused {
		if !strings.HasPrefix(r.Code, "rule:") {
			other[r.Key] = true
		}
	}
	for k, v := range text {
		if key, ok := c.tab.Lookup(k); ok && key.MayWrite(in.Channel) && !other[k] {
			applied[k] = v
		}
	}
	model, ok := importModel(c.tab, iniValues(in.Current), applied)
	if !ok {
		return false
	}
	got := map[string]string{}
	for _, r := range out.Output.Refused {
		if strings.HasPrefix(r.Code, "rule:") {
			got[r.Key] = r.Code
		}
	}
	var changed []string
	for k := range applied {
		if model[k] == "" {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	if !mapsEqual(got, model) || !slices.Equal(changed, sorted(out.Output.Changed)) {
		c.errorf("import: refused %v and changed %v; the algorithm of O-F04-168 gives %v and %v", got,
			out.Output.Changed, model, changed)
	}
	return true
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// pfIPInLAN is the check pf_ip_in_lan of R-PF-LAN (O-F04-160): each rule's ip lies inside the
// LAN of gateway/mask and is not its network, broadcast or gateway address.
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
