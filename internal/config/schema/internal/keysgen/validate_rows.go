package keysgen

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// checkDefault: an active or compat-ignored key has a default or a default rule (a key written
// only by the migration step may have neither, F-04a 3.5.13 admin_password), an alias or a removed
// key has neither; an enum default is one of its words or "" where "" is allowed.
func checkDefault(r KeyRow) error {
	has := r.Default != nil
	switch {
	case has && r.DefaultRule != "":
		return fmt.Errorf("both default and default_rule")
	case r.Status == "alias" || r.Status == "removed":
		if has || r.DefaultRule != "" || r.Failsafe != nil {
			return fmt.Errorf("a %s key has no default", r.Status)
		}
		return nil
	case !has && r.DefaultRule == "" && r.WriteRule != "migration_only":
		return fmt.Errorf("no default and no default_rule")
	}
	return checkDefaultValue(r)
}

// checkDefaultValue: an enum default is one of its words ("" only where allowed); detect only
// on interface keys.
func checkDefaultValue(r KeyRow) error {
	if d := r.Default; d != nil && r.Type == "enum" && !(*d == "" && r.EmptyAllowed) && !slices.Contains(r.Allowed, *d) {
		return fmt.Errorf("default %q is not an allowed word", *d)
	}
	if r.DefaultRule == "detect" && r.Type != "ifname" && r.Type != "list<ifname>" {
		return fmt.Errorf("default_rule detect on a %s key", r.Type)
	}
	return nil
}

func checkLimits(r KeyRow) error {
	if r.Min != nil && r.Max != nil && *r.Min > *r.Max {
		return fmt.Errorf("min %v above max %v", *r.Min, *r.Max)
	}
	for _, p := range []struct {
		name     string
		lo, hi   int
		limitMax int
	}{{"length", r.MinLen, r.MaxLen, 1 << 20}, {"items", r.MinItems, r.MaxItems, 1 << 10},
		{"prefix", r.PrefixMin, r.PrefixMax, 128}} {
		if p.lo < 0 || p.hi < 0 || p.hi > p.limitMax || (p.hi > 0 && p.lo > p.hi) {
			return fmt.Errorf("%s limits %d..%d", p.name, p.lo, p.hi)
		}
	}
	for _, a := range r.Alternatives {
		if len(a.Word) > 64 || len(a.Means) > 64 {
			return fmt.Errorf("alternative %q too long", a.Word)
		}
		// The generated OptInt of an int key reads every alternative as "not a number".
		if _, err := strconv.ParseInt(a.Means, 10, 64); r.Type == "int" && err == nil {
			return fmt.Errorf("alternative %q of an int key means the number %q", a.Word, a.Means)
		}
	}
	return nil
}

func checkLists(r KeyRow) error {
	for _, l := range []struct {
		name   string
		values []string
	}{{"writers", r.Writers}, {"allowed", r.Allowed}, {"checks", r.Checks}, {"schemes", r.Schemes},
		{"api_aliases", r.APIAliases}} {
		if hasDuplicate(l.values) {
			return fmt.Errorf("%s holds a value twice", l.name)
		}
	}
	for _, sep := range r.Separators {
		if len(sep) != 1 || sep[0] < '!' || sep[0] > '~' {
			return fmt.Errorf("separator %q is not one ASCII punctuation character", sep)
		}
	}
	return nil
}

// checkTexts: no value text of the row (default, failsafe, enum words, aliases, alternatives)
// holds a control character (U+0000-U+001F, U+007F-U+009F) or a line break (F-04a 3.3: no type
// admits them, and the generated table would carry them into every reader).
func checkTexts(r KeyRow) error {
	texts := append(slices.Clone(r.Allowed), r.APIAliases...)
	for _, p := range []*string{r.Default, r.Failsafe} {
		if p != nil {
			texts = append(texts, *p)
		}
	}
	for from, to := range r.Aliases {
		texts = append(texts, from, to)
	}
	for _, a := range r.Alternatives {
		texts = append(texts, a.Word, a.Means)
	}
	for _, t := range texts {
		if strings.ContainsFunc(t, badRune) {
			return fmt.Errorf("value text %q holds a control character or a line break", t)
		}
	}
	return nil
}

func badRune(r rune) bool { return r <= 0x1f || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029 }

func hasDuplicate(vs []string) bool {
	seen := map[string]bool{}
	for _, v := range vs {
		if seen[v] {
			return true
		}
		seen[v] = true
	}
	return false
}

// checkWriters: writers are sorted channels of config_channel, never collector; an access key is
// written only from api and cli and the named exceptions of F-04a 3.9.2 (O-F04-177); an alias
// or compat-ignored key has no writer unless its write_rule names the one step that writes it
// (3.11.2, 3.11.3, O-F04-182); a removed key is changed only by the owner's explicit Remove
// through api or cli (3.10.1), plus migration where its write_rule says so.
func checkWriters(r KeyRow, channels []string) error {
	if !sort.StringsAreSorted(r.Writers) {
		return fmt.Errorf("writers are not sorted")
	}
	if err := checkInactiveWriters(r); err != nil {
		return err
	}
	for _, w := range r.Writers {
		if !slices.Contains(channels, w) || w == "collector" {
			return fmt.Errorf("writer %q", w)
		}
		if r.AccessKey && !slices.Contains(accessWriters(), w) {
			return fmt.Errorf("access key with writer %q", w)
		}
	}
	return nil
}

// writeRuleRows are, per write_rule, the status of the key that may carry it and its writers,
// exactly (O-F04-182; F-04a 3.11.4 and 3.5.8).
func writeRuleRows() map[string]struct {
	status  string
	writers []string
} {
	return map[string]struct {
		status  string
		writers []string
	}{
		"migration_only":                         {"compat-ignored", []string{"migration"}},
		"removed_with_user_agent_or_bridge_form": {"removed", []string{"api", "cli", "migration"}},
	}
}

// checkWriteRule ties a write_rule to its status and writers.
func checkWriteRule(r KeyRow) error {
	if r.WriteRule == "" {
		return nil
	}
	want := writeRuleRows()[r.WriteRule]
	if r.Status != want.status || !slices.Equal(r.Writers, want.writers) {
		return fmt.Errorf("write_rule %s belongs to a %s key with writers %v", r.WriteRule, want.status, want.writers)
	}
	return nil
}

// checkInactiveWriters is the part of checkWriters for keys that are not active.
func checkInactiveWriters(r KeyRow) error {
	if err := checkWriteRule(r); err != nil {
		return err
	}
	if (r.Status == "alias" || r.Status == "compat-ignored") && r.WriteRule == "" && len(r.Writers) > 0 {
		return fmt.Errorf("a %s key has writers but no write_rule", r.Status)
	}
	if r.Status != "removed" {
		return nil
	}
	for _, w := range r.Writers {
		if w != "api" && w != "cli" && (w != "migration" || r.WriteRule == "") {
			return fmt.Errorf("a removed key is changed only by Remove through api or cli, not %q", w)
		}
	}
	return nil
}

func validateAliases(keys []NamedKey, names map[string]KeyRow) error {
	for _, k := range keys {
		target, isAlias := names[k.Row.AliasOf]
		switch {
		case (k.Row.Status == "alias") != (k.Row.AliasOf != ""):
			return fmt.Errorf("keys.json: %s: alias_of belongs to an alias key", k.Name)
		case k.Row.AliasOf != "" && (!isAlias || target.Status != "active" || target.Type != k.Row.Type):
			return fmt.Errorf("keys.json: %s: alias_of %q is not an active key of the same type", k.Name, k.Row.AliasOf)
		}
	}
	return nil
}

func ruleOps() []string { return []string{"eq", "ne", "set", "le", "ne_key"} }

func ruleChecks() []string {
	return []string{"dhcp_range_in_lan", "gateway_outside_range", "guaranteed_not_above_contract", "pf_no_overlap",
		"pf_not_box_port", "not_weak", "uses_ookla", "cap_needs_number", "raw_psk", "guest_psk_fits_security",
		"pf_ip_in_lan"}
}

func validateRules(rules []RuleRow, names map[string]KeyRow) error {
	seen := map[string]bool{}
	for _, r := range rules {
		switch {
		case !ruleIDRe().MatchString(r.ID) || seen[r.ID]:
			return fmt.Errorf("rules.json: id %q", r.ID)
		case r.Code != "rule:"+r.ID:
			return fmt.Errorf("rules.json: %s: code %q", r.ID, r.Code)
		case r.Effect != "refuse" && r.Effect != "warn":
			return fmt.Errorf("rules.json: %s: effect %q", r.ID, r.Effect)
		case len(r.Keys) == 0 || len(r.Require) == 0:
			return fmt.Errorf("rules.json: %s: no keys or no require", r.ID)
		}
		seen[r.ID] = true
		if err := validateConds(r, names); err != nil {
			return fmt.Errorf("rules.json: %s: %w", r.ID, err)
		}
	}
	return nil
}

func validateConds(r RuleRow, names map[string]KeyRow) error {
	for _, k := range r.Keys {
		if _, ok := names[k]; !ok {
			return fmt.Errorf("key %q", k)
		}
	}
	for _, c := range append(slices.Clone(r.When), r.Require...) {
		used := append([]string{c.Key, c.Other}, c.Keys...)
		if c.Check != "" && (!slices.Contains(ruleChecks(), c.Check) || c.Key != "" || c.Op != "") {
			return fmt.Errorf("check %q", c.Check)
		}
		if c.Check == "" && (!slices.Contains(ruleOps(), c.Op) || len(c.Keys) > 0) {
			return fmt.Errorf("op %q", c.Op)
		}
		for _, k := range used {
			if k != "" && !slices.Contains(r.Keys, k) {
				return fmt.Errorf("condition names %q, which is not in keys", k)
			}
		}
	}
	return nil
}

func validateCodes(codes []NamedCode, lists map[string][]string) error {
	for _, c := range codes {
		switch {
		case !codeRe().MatchString(c.Name) || c.Row.Key != "config.error."+c.Name:
			return fmt.Errorf("codes.json: code %q key %q", c.Name, c.Row.Key)
		case !slices.Contains([]string{"error", "warn", "info"}, c.Row.Severity):
			return fmt.Errorf("codes.json: %s: severity %q", c.Name, c.Row.Severity)
		case c.Row.Kind != "issue" && c.Row.Kind != "notice":
			return fmt.Errorf("codes.json: %s: kind %q", c.Name, c.Row.Kind)
		}
	}
	for name, vs := range lists {
		if !codeRe().MatchString(name) || len(vs) == 0 || hasDuplicate(vs) {
			return fmt.Errorf("codes.json: list %q", name)
		}
	}
	return nil
}
