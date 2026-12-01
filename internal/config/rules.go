package config

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/config/migrate"
	"nmb/internal/config/schema"
)

// The cross-key rules of spec/config/rules.json (F-04a 3.9.3, 3.10.1): a save is refused when
// the merged values after the change set break a rule of effect "refuse" that names a changed
// key. Every broken rule is reported and one refuses all. A rule whose check this package cannot
// decide (pf_no_overlap and pf_not_box_port need the port-forward parser and N-11's ports) is
// unknown and does not refuse here; a "warn" rule never refuses (it is a load status).

const effectRefuse = "refuse"

// verdict of a rule or a condition.
type verdict int

const (
	vFalse verdict = iota
	vTrue
	vUnknown
)

func of(b bool) verdict {
	if b {
		return vTrue
	}
	return vFalse
}

// ruleIssues returns one issue per refusing rule that names a changed key and that the values
// break.
func ruleIssues(tab *schema.Table, v Values, changed []string) []Issue {
	return effectIssues(tab, v, changed, effectRefuse)
}

// warnIssues are the same for the rules of effect warn: the save stands, the result and the
// status say it (F-04a 3.9.3).
func warnIssues(tab *schema.Table, v Values, changed []string) []Issue {
	return effectIssues(tab, v, changed, effectWarn)
}

const effectWarn = "warn"

func effectIssues(tab *schema.Table, v Values, changed []string, effect string) []Issue {
	var out []Issue
	for _, r := range tab.Rules() {
		if r.Effect != effect {
			continue
		}
		at := slices.IndexFunc(r.Keys, func(k string) bool { return slices.Contains(changed, k) })
		if at < 0 || broken(r, v) != vTrue {
			continue
		}
		if effect == effectWarn { // the key to fix: the one the failing requirement names
			out = append(out, Issue{Key: warnKey(r, v, r.Keys[at]), Code: r.Code, Severity: effectWarn,
				Details: map[string]any{"id": r.ID}})
			continue
		}
		out = append(out, Issue{Key: r.Keys[at], Code: r.Code, Severity: severity(tab, r.Code)})
	}
	return out
}

// broken: every when holds and a require does not.
func broken(r schema.Rule, v Values) verdict {
	for _, c := range r.When {
		if got := cond(c, v); got != vTrue {
			return got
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

func cond(c schema.Cond, v Values) verdict {
	if c.Check != "" {
		check, ok := ruleChecks()[c.Check]
		if !ok {
			return vUnknown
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

func and(a, b verdict) verdict {
	switch {
	case a == vFalse || b == vFalse:
		return vFalse
	case a == vUnknown || b == vUnknown:
		return vUnknown
	}
	return vTrue
}

// ruleCap is the rule whose broken pairs read as undecided at load (O-F04-161, KF-0294).
const ruleCap = "R-CAP"

// loadRules evaluates every cross-key rule on the loaded values (F-04a 3.9.3: at load a broken
// rule is a status warning, never a refusal) and reads each broken R-CAP pair as undecided: a
// decision "cap" without its number becomes "" (O-F04-161). Only the published snapshot gets
// this; a save validates the merged values without it.
func (l *loaded) loadRules(tab *schema.Table) {
	if ex := migrate.DefaultExampleTable(); ex.ExampleUnconfirmed(rawValues(l.doc)) {
		n := ex.Notice()
		l.issues = append(l.issues, Issue{Key: n.Key, Code: n.Code, Severity: severity(tab, n.Code)})
		l.contractUnconfirmed = true
	}
	for _, r := range tab.Rules() {
		if broken(r, l.values) != vTrue {
			continue
		}
		l.issues = append(l.issues, Issue{Key: r.Keys[0], Code: r.Code, Severity: "warn"})
		if r.ID != ruleCap {
			continue
		}
		for i := 0; i+1 < len(r.Keys); i += 2 {
			if l.values[r.Keys[i]] == "cap" && l.values[r.Keys[i+1]] == "" {
				l.values[r.Keys[i]] = ""
			}
		}
	}
}

// warnKey is the key a warning names (rules/*/save vectors): with exactly one failing
// requirement, its key (the one setting to fix); with several, the changed key of the rule.
func warnKey(r schema.Rule, v Values, changed string) string {
	var failing []string
	for _, c := range r.Require {
		if cond(c, v) != vFalse {
			continue
		}
		if c.Key != "" {
			failing = append(failing, c.Key)
		} else {
			failing = append(failing, c.Keys[0])
		}
	}
	if len(failing) == 1 {
		return failing[0]
	}
	return changed
}
