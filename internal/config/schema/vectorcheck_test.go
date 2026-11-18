package schema

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type vIssue struct {
	Key      string         `json:"key"`
	Code     string         `json:"code"`
	Severity string         `json:"severity"`
	Line     int            `json:"line"`
	Details  map[string]any `json:"details"`
}

type vNotice struct {
	Code   string            `json:"code"`
	Key    string            `json:"key"`
	Params map[string]string `json:"params"`
}

type vChange struct {
	Key   string `json:"key"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

type vRefused struct{ Key, Code string }

// vIn and vOut hold the members of the load, save, import and revert inputs and outputs that
// the checks read; the other members are not read here.
type vIn struct {
	File    string    `json:"file"`
	Origin  string    `json:"origin"`
	Channel string    `json:"channel"`
	Changes []vChange `json:"changes"`
	Current string    `json:"current"`
	Text    string    `json:"text"`
	Mode    string    `json:"mode"`
}

type vOut struct {
	Output struct {
		Values    map[string]*string `json:"values"`
		Issues    []vIssue           `json:"issues"`
		Notices   []vNotice          `json:"notices"`
		Rules     []struct{ ID, Severity string }
		SavedKeys []string   `json:"saved_keys"`
		Warnings  []vIssue   `json:"warnings"`
		Changed   []string   `json:"changed"`
		Refused   []vRefused `json:"refused"`
	} `json:"output"`
	Error *struct {
		Code   string `json:"code"`
		Params struct {
			Issues []vIssue `json:"issues"`
		} `json:"params"`
	} `json:"error"`
}

// checker holds the table for the checks of one vector.
type checker struct {
	t   *testing.T
	tab *Table
	id  string
}

func (c checker) errorf(format string, args ...any) {
	c.t.Helper()
	c.t.Errorf(c.id+": "+format, args...)
}

// TestKeyVectors and TestRuleVectors check the keys/ and rules/ vectors (brief 6.1) against the
// table: names, codes, channels and writers exist and agree; invalid values give the default;
// a rule a vector says is broken is broken where the model can decide it.
func TestKeyVectors(t *testing.T)  { checkGroup(t, "keys") }
func TestRuleVectors(t *testing.T) { checkGroup(t, "rules") }

func checkGroup(t *testing.T, group string) {
	tab := Load()
	seen := map[string]bool{}
	for name, f := range readVectors(t, group) {
		for _, v := range f.Vectors {
			if seen[v.ID] {
				t.Errorf("%s: vector id %s used twice", name, v.ID)
			}
			seen[v.ID] = true
			var in vIn
			var out vOut
			if json.Unmarshal(v.Input, &in) != nil || json.Unmarshal(v.Expect, &out) != nil {
				t.Errorf("%s: %s: input or expect do not decode", name, v.ID)
				continue
			}
			c := checker{t: t, tab: tab, id: name + " " + v.ID}
			c.check(f.Op, in, out)
		}
	}
}

func (c checker) check(op string, in vIn, out vOut) {
	switch op {
	case "load":
		c.load(in, out)
	case "save":
		c.save(in, out)
	case "import":
		c.importOp(in, out)
	case "revert":
		c.known(in.Changes...)
	default:
		c.errorf("op %q is not an op of the config area", op)
	}
}

func (c checker) known(changes ...vChange) {
	for _, ch := range changes {
		if _, ok := c.tab.Lookup(ch.Key); !ok {
			c.errorf("no key %s", ch.Key)
		}
		if ch.Op != "set" && ch.Op != "clear" && ch.Op != "remove" {
			c.errorf("change op %q", ch.Op)
		}
	}
}

func (c checker) channel(ch string) {
	if !slices.Contains(c.tab.List("config_channel"), ch) {
		c.errorf("channel %q is not in config_channel", ch)
	}
}

func (c checker) load(in vIn, out vOut) {
	if in.Origin != "" && in.Origin != "python" && in.Origin != "native" {
		c.errorf("origin %q", in.Origin)
	}
	o := out.Output
	bad := map[string]bool{}
	for _, is := range o.Issues {
		c.issue(is, in.File)
		bad[is.Key] = true
	}
	file := iniValues(in.File)
	for name, v := range o.Values {
		k, ok := c.tab.Lookup(name)
		switch {
		case !ok:
			c.errorf("values: no key %s", name)
		case bad[name]:
			c.invalidValue(k, o.Issues, v)
		case !c.inFile(k, file):
			c.defaultValue(k, v)
		case v != nil:
			c.validValue(k, *v)
		}
	}
	for _, n := range o.Notices {
		c.notice(n)
	}
	for _, r := range o.Rules {
		c.ruleBroken(r.ID, merged(c.tab, iniValues(in.File)), "warn", r.Severity)
	}
}

// issue: the code exists with its severity, the key exists (or the code says it is unknown) and
// the line names the key.
func (c checker) issue(is vIssue, file string) {
	base, rule, isRule := strings.Cut(is.Code, ":")
	code, ok := c.tab.Code(base)
	switch {
	case !ok:
		c.errorf("issue code %q is not in codes.json", is.Code)
	case isRule:
		if _, ok := ruleByID(c.tab, rule); !ok || base != "rule" {
			c.errorf("issue code %q names no rule", is.Code)
		}
	case code.Severity != is.Severity:
		c.errorf("issue %s has severity %q, codes.json says %q", is.Code, is.Severity, code.Severity)
	}
	if _, ok := c.tab.Lookup(is.Key); !ok && is.Code != "unknown_key" && is.Code != "unknown_section" {
		c.errorf("issue names no key: %s", is.Key)
	}
	lines := strings.Split(file, "\n")
	if is.Line > 0 && (is.Line > len(lines) || !strings.Contains(lines[is.Line-1], is.Key[strings.Index(is.Key, ".")+1:])) {
		c.errorf("issue %s: line %d does not name %s", is.Code, is.Line, is.Key)
	}
	for d := range is.Details {
		if !isRule && !slices.Contains(code.Details, d) {
			c.errorf("issue %s: detail %s is not in codes.json", is.Code, d)
		}
	}
}

// invalidValue: a key with an invalid-value issue has its default (or no value), unless its
// list drops bad items and keeps the rest.
func (c checker) invalidValue(k Key, issues []vIssue, v *string) {
	value := slices.ContainsFunc(issues, func(is vIssue) bool {
		return is.Key == k.Name && slices.Contains([]string{"type", "range", "not_allowed", "length", "weak_value",
			"user_agent_invalid", "multiline", "keep_mark", "control_char"}, is.Code)
	})
	if !value || k.UnknownItems == "drop" || k.Name == "speedtest.user_agent" {
		return
	}
	want, has := k.Effective()
	switch {
	case !has && v != nil:
		c.errorf("%s has no effective value when invalid, the vector says %q", k.Name, *v)
	case has && (v == nil || !sameText(k, *v, want)):
		c.errorf("%s: an invalid value gives the default %q, the vector says %v", k.Name, want, deref(v))
	}
}

// inFile reports whether the file has the key's line or the line of one of its aliases.
func (c checker) inFile(k Key, file map[string]string) bool {
	if _, ok := file[k.Name]; ok {
		return true
	}
	for _, a := range c.tab.Keys() {
		if _, ok := file[a.Name]; ok && a.AliasOf == k.Name {
			return true
		}
	}
	return false
}

// defaultValue: a key the file lacks has the table's default, or no value when it has none
// (review round 1: a vector's value for a missing key was never compared).
func (c checker) defaultValue(k Key, v *string) {
	want, has := k.Effective()
	switch {
	case !has && v != nil:
		c.errorf("%s is not in the file and has no default, the vector says %q", k.Name, *v)
	case has && (v == nil || !sameText(k, *v, want)):
		c.errorf("%s is not in the file: its default is %q, the vector says %v", k.Name, want, deref(v))
	}
}

func deref(v *string) string {
	if v == nil {
		return "<none>"
	}
	return *v
}

// sameText compares a value with the default, an alternative word by what it means.
func sameText(k Key, got, want string) bool {
	for _, a := range k.Alternatives {
		if a.Word == want {
			want = a.Means
		}
	}
	return got == want
}

// validValue: a value without an issue fits the key's type where the table can tell.
func (c checker) validValue(k Key, v string) {
	switch {
	case k.Type == "bool" && v != "true" && v != "false":
		c.errorf("%s: %q is not a written bool", k.Name, v)
	case k.Type == "enum" && !slices.Contains(k.Allowed, v) && !(v == "" && k.EmptyAllowed) && !k.HasDefault:
		c.errorf("%s: %q is not an allowed word", k.Name, v)
	case k.Type == "enum" && v != "" && !slices.Contains(k.Allowed, v):
		c.errorf("%s: %q is not an allowed word", k.Name, v)
	case k.Type == "int" && !intFits(k, v):
		c.errorf("%s: %q is not within its range or alternatives", k.Name, v)
	}
}

func intFits(k Key, v string) bool {
	if v == "" && k.EmptyAllowed {
		return true
	}
	for _, a := range k.Alternatives {
		if a.Means == v || a.Word == v {
			return true
		}
	}
	n, err := strconv.ParseFloat(v, 64)
	return err == nil && (!k.Min.Set || n >= k.Min.Value) && (!k.Max.Set || n <= k.Max.Value)
}

func (c checker) notice(n vNotice) {
	code, ok := c.tab.Code(n.Code)
	if !ok || code.Kind != "notice" {
		c.errorf("notice %q is not a notice of codes.json", n.Code)
		return
	}
	for p := range n.Params {
		if !slices.Contains(code.Details, p) {
			c.errorf("notice %s: parameter %s is not in codes.json", n.Code, p)
		}
	}
}

// ruleBroken: the rule exists with the effect, and the model does not find it kept.
func (c checker) ruleBroken(id string, values map[string]string, wantSeverity, gotSeverity string) {
	r, ok := ruleByID(c.tab, id)
	switch {
	case !ok:
		c.errorf("no rule %s", id)
	case gotSeverity != wantSeverity:
		c.errorf("rule %s: severity %q, want %q", id, gotSeverity, wantSeverity)
	case broken(r, values) == vFalse:
		c.errorf("rule %s is kept by the vector's values, the vector says it is broken", id)
	}
}
