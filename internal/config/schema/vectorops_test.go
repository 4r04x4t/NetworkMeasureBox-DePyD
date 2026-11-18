package schema

import (
	"slices"
	"sort"
	"strings"
)

func changeMap(changes []vChange) map[string]string {
	out := map[string]string{}
	for _, ch := range changes {
		if ch.Op == "set" {
			out[ch.Key] = ch.Value
		} else {
			out[ch.Key] = ""
		}
	}
	return out
}

// save: a refusal names the right cause (a writer the key does not allow, or a refuse rule the
// change breaks); a saved change lists exactly its keys, which the channel may write, and the
// warn rules it breaks.
func (c checker) save(in vIn, out vOut) {
	c.channel(in.Channel)
	c.known(in.Changes...)
	values := merged(c.tab, iniValues(in.File), changeMap(in.Changes))
	if e := out.Error; e != nil {
		for _, is := range e.Params.Issues {
			c.refusal(is.Key, is.Code, in.Channel, values)
		}
		return
	}
	var keys []string
	for _, ch := range in.Changes {
		keys = append(keys, ch.Key)
		c.mayWrite(ch.Key, in.Channel, true)
	}
	sort.Strings(keys)
	if !slices.Equal(keys, out.Output.SavedKeys) {
		c.errorf("saved_keys %v, the change set names %v", out.Output.SavedKeys, keys)
	}
	warned := map[string]bool{}
	for _, w := range out.Output.Warnings {
		id := strings.TrimPrefix(w.Code, "rule:")
		warned[id] = true
		c.ruleBroken(id, values, "warn", w.Severity)
		if r, _ := ruleByID(c.tab, id); r.Effect != "warn" {
			c.errorf("a saved change warns only for warn rules, not %s", id)
		}
	}
	c.noSilentBreak(keys, values, warned)
}

// noSilentBreak: a saved change breaks no refuse rule of its keys, and every warn rule of its
// keys it breaks is in the warnings (warnings name the rules of the changed keys, brief 6.1).
func (c checker) noSilentBreak(keys []string, values map[string]string, warned map[string]bool) {
	for _, r := range c.tab.Rules() {
		touched := slices.ContainsFunc(keys, func(k string) bool { return slices.Contains(r.Keys, k) })
		if !touched || broken(r, values) != vTrue {
			continue
		}
		if r.Effect == "refuse" || !warned[r.ID] {
			c.errorf("the saved change breaks %s (%s) without saying so", r.ID, r.Effect)
		}
	}
}

func (c checker) mayWrite(key, channel string, want bool) {
	k, ok := c.tab.Lookup(key)
	if !ok {
		c.errorf("no key %s", key)
		return
	}
	if k.MayWrite(channel) != want {
		c.errorf("%s: writers %v, channel %s: the vector says may write = %v", key, k.Writers, channel, want)
	}
}

// refusal checks one refused key: writer_not_allowed against the writers, rule:<id> against the
// rule's effect and the model.
func (c checker) refusal(key, code, channel string, values map[string]string) {
	switch {
	case code == "writer_not_allowed":
		c.mayWrite(key, channel, false)
	case strings.HasPrefix(code, "rule:"):
		id := strings.TrimPrefix(code, "rule:")
		if r, ok := ruleByID(c.tab, id); ok && r.Effect != "refuse" {
			c.errorf("rule %s warns; it refuses nothing", id)
		}
		c.ruleBroken(id, values, "error", "error")
		c.mayWrite(key, channel, true)
	default:
		if _, ok := c.tab.Code(code); !ok {
			c.errorf("refusal code %q is not in codes.json", code)
		}
	}
}

// importOp: every key of the text is changed or refused (or kept), the channel's writers decide
// writer refusals, and a key refused by a rule is one of the rule's keys.
func (c checker) importOp(in vIn, out vOut) {
	c.channel(in.Channel)
	if in.Mode != "partial" {
		c.errorf("mode %q", in.Mode)
	}
	text := iniValues(in.Text)
	values := merged(c.tab, iniValues(in.Current), text)
	modelled := c.checkImportModel(in, out, text)
	accounted := map[string]bool{}
	for _, k := range out.Output.Changed {
		c.mayWrite(k, in.Channel, true)
		accounted[k] = true
	}
	for _, r := range out.Output.Refused {
		accounted[r.Key] = true
		if !strings.HasPrefix(r.Code, "rule:") {
			c.refusal(r.Key, r.Code, in.Channel, values)
			continue
		}
		rule, _ := ruleByID(c.tab, strings.TrimPrefix(r.Code, "rule:"))
		if !slices.Contains(rule.Keys, r.Key) {
			c.errorf("%s refused by %s, which does not name it", r.Key, r.Code)
		}
		if !modelled {
			c.refusal(r.Key, r.Code, in.Channel, values)
		}
	}
	for k := range text {
		if !accounted[k] {
			c.errorf("the import names %s but the vector neither changes nor refuses it", k)
		}
	}
}
