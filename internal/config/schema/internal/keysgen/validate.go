package keysgen

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The member values keys.json may hold (spec/config/README.md).
func classes() []string      { return []string{"plain", "personal", "secret"} }
func statuses() []string     { return []string{"active", "alias", "removed", "compat-ignored"} }
func defaultRules() []string { return []string{"generated", "detect"} }
func confirms() []string     { return []string{"none", "timed"} }
func unknownItems() []string { return []string{"refuse", "drop"} }
func cidrForms() []string    { return []string{"interface", "network"} }
func schemes() []string      { return []string{"https", "http"} }
func writeRules() []string {
	return []string{"migration_only", "removed_with_user_agent_or_bridge_form"}
}
func accessWriters() []string { return []string{"api", "cli", "firststart", "migration"} }

// baseTypes are the dialect's own types and the named types of spec/types.json the table uses.
func baseTypes() []string {
	return []string{"bool", "int", "float", "str", "enum", "any", "ifname", "host", "hostport", "ip", "ipv4", "ipv6",
		"ipv4mask", "cidr4", "cidr6", "mac", "port", "url", "email", "cron", "lease", "time", "path", "phc", "psk",
		"ssid", "user64", "lang", "file_name", "dns_label", "chat_id", "user_agent", "pppoe_service",
		"telegram_token", "dyndns_token", "tailscale_key"}
}

func jsonSchemas() []string { return []string{"by_type", "pf_rules", "uplink_trust"} }

func checkNames() []string {
	return []string{"name_chars", "country_alpha2", "country_data", "zone_chars", "zone_known", "unicast_host",
		"private_v4", "ula", "not_network_address", "not_broadcast_address", "network_address_24", "not_weak",
		"wifi_country", "printable_ascii", "no_double_quote", "characters_12_256", "no_surrounding_space",
		"addon_id", "addon_installed", "remote_log_target", "matches_provider"}
}

// Grammars of names; every one is ASCII and bounded.
func sectionRe() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`) }
func keyRe() *regexp.Regexp     { return regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,63}$`) }
func ownerRe() *regexp.Regexp   { return regexp.MustCompile(`^[A-Z][A-Z0-9]?-[0-9]{2}[a-z]?$`) }
func applyRe() *regexp.Regexp   { return regexp.MustCompile(`^(live|restart:[a-z][a-z0-9-]{0,31})$`) }
func ruleIDRe() *regexp.Regexp  { return regexp.MustCompile(`^R-[A-Z]+(-[A-Z]+)*$`) }
func codeRe() *regexp.Regexp    { return regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`) }

// cutName splits "<section>.<key>" and reports whether both parts follow their grammar.
func cutName(name string) (section, key string, ok bool) {
	section, key, found := strings.Cut(name, ".")
	return section, key, found && sectionRe().MatchString(section) && keyRe().MatchString(key)
}

func validate(s *Spec) error {
	if err := validateSections(s.Sections); err != nil {
		return err
	}
	channels, ok := s.Lists["config_channel"]
	if !ok || !slices.Contains(channels, "collector") {
		return fmt.Errorf("codes.json: list config_channel with collector is missing")
	}
	known := map[string]bool{}
	for _, sec := range s.Sections {
		known[sec.Name] = sec.Row.Status == "known"
	}
	names := map[string]KeyRow{}
	for _, k := range s.Keys {
		if err := validateKey(k, known, channels); err != nil {
			return fmt.Errorf("keys.json: %s: %w", k.Name, err)
		}
		names[k.Name] = k.Row
	}
	if err := validateAliases(s.Keys, names); err != nil {
		return err
	}
	if err := validateRules(s.Rules, names); err != nil {
		return err
	}
	return validateCodes(s.Codes, s.Lists)
}

func validateSections(secs []NamedSection) error {
	for _, sec := range secs {
		r := sec.Row
		switch {
		case !sectionRe().MatchString(sec.Name):
			return fmt.Errorf("keys.json: section %q: not a section name", sec.Name)
		case r.Status != "known" && r.Status != "reserved":
			return fmt.Errorf("keys.json: section %s: status %q", sec.Name, r.Status)
		case !ownerRe().MatchString(r.Owner):
			return fmt.Errorf("keys.json: section %s: owner %q", sec.Name, r.Owner)
		case r.Doc != "config."+sec.Name:
			return fmt.Errorf("keys.json: section %s: doc %q", sec.Name, r.Doc)
		}
	}
	return nil
}

func validateKey(k NamedKey, known map[string]bool, channels []string) error {
	if _, _, ok := cutName(k.Name); !ok {
		return fmt.Errorf("not a key name")
	}
	if !known[k.Section] {
		return fmt.Errorf("section %s is not a known section with keys", k.Section)
	}
	r := k.Row
	for _, check := range []func(KeyRow) error{checkPlain, checkType, checkDefault, checkLimits, checkLists, checkTexts} {
		if err := check(r); err != nil {
			return err
		}
	}
	if r.Doc != "config."+k.Name {
		return fmt.Errorf("doc %q, want config.%s", r.Doc, k.Name)
	}
	return checkWriters(r, channels)
}

// checkPlain checks the members that take one of a few words.
func checkPlain(r KeyRow) error {
	for _, m := range []struct {
		member, value string
		allowed       []string
		optional      bool
	}{
		{"class", r.Class, classes(), false}, {"status", r.Status, statuses(), false},
		{"confirm", r.Confirm, confirms(), false}, {"default_rule", r.DefaultRule, defaultRules(), true},
		{"unknown_items", r.UnknownItems, unknownItems(), true}, {"cidr_form", r.CIDRForm, cidrForms(), true},
		{"write_rule", r.WriteRule, writeRules(), true},
	} {
		if (m.value != "" || !m.optional) && !slices.Contains(m.allowed, m.value) {
			return fmt.Errorf("%s %q is not one of %v", m.member, m.value, m.allowed)
		}
	}
	switch {
	case !ownerRe().MatchString(r.Owner):
		return fmt.Errorf("owner %q", r.Owner)
	case !applyRe().MatchString(r.Apply):
		return fmt.Errorf("apply %q", r.Apply)
	case r.Python == "":
		return fmt.Errorf("no python reference (write none for a native key)")
	}
	return nil
}

// checkType checks the type name and the members that belong to one type.
func checkType(r KeyRow) error {
	base, item := SplitType(r.Type)
	if !knownType(r.Type) {
		return fmt.Errorf("type %q", r.Type)
	}
	enum := base == "enum" || item == "enum"
	if enum != (len(r.Allowed) > 0) {
		return fmt.Errorf("allowed words belong to an enum and every enum has them")
	}
	for from, to := range r.Aliases {
		if !slices.Contains(r.Allowed, to) || from == "" {
			return fmt.Errorf("alias %q -> %q", from, to)
		}
	}
	for _, c := range r.Checks {
		if !slices.Contains(checkNames(), c) {
			return fmt.Errorf("check %q", c)
		}
	}
	for _, s := range r.Schemes {
		if !slices.Contains(schemes(), s) {
			return fmt.Errorf("scheme %q", s)
		}
	}
	return nil
}

// knownType: a base type, json:<schema> of a known schema, or list<T> of an enum or of a base
// type other than any and str.
func knownType(t string) bool {
	base, item := SplitType(t)
	if after, isJSON := strings.CutPrefix(t, "json:"); isJSON {
		return slices.Contains(jsonSchemas(), after)
	}
	if base == "list" {
		return item == "enum" || (slices.Contains(baseTypes(), item) && item != "any" && item != "str")
	}
	return slices.Contains(baseTypes(), base)
}

// SplitType splits "list<T>" into ("list", "T"); any other type is (type, "").
func SplitType(t string) (base, item string) {
	if inner, ok := strings.CutPrefix(t, "list<"); ok {
		if inner, ok = strings.CutSuffix(inner, ">"); ok {
			return "list", inner
		}
	}
	if strings.HasPrefix(t, "json:") {
		return "json", ""
	}
	return t, ""
}
