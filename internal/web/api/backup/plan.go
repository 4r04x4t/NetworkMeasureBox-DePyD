//go:build !router

package backup

import (
	"encoding/json"
	"slices"
	"strings"

	"nmb/internal/config/schema"
)

// Change is one line of a restore's diff: what the part holds now (Was) and what the archive
// holds (Will). Apply false: shown, not done (Why says why).
type Change struct {
	Part   string `json:"part"`
	Item   string `json:"item"`
	Was    string `json:"was"`
	Will   string `json:"will"`
	Apply  bool   `json:"apply"`
	Why    string `json:"why,omitempty"`
	Result string `json:"result,omitempty"` // a restore's: done, failed, or the service's code
}

// Op is one call to a service (the blocker's or nmb-wg's verb with its members).
type Op struct {
	Verb      string
	State     string
	Preset    string
	Kind      string
	Name      string
	On        bool
	PublicKey string
	Settings  json.RawMessage
}

// step is a change and the call that makes it (nil Op for the override file).
type step struct {
	Change
	op *Op
}

// The parts' names in a change.
const (
	partConfig    = "config"
	partOverrides = "overrides"
	partAdblock   = "adblock"
	partWG        = "wireguard"
)

// plan compares the box (cur) with the archive (want), part by part. A part the archive or the
// box lacks is left out. Root's file is compared with its secrets cut on both sides.
func plan(cur, want Archive, keys *schema.Table) []step {
	var out []step
	if cur.Config != nil && want.Config != nil {
		a, _ := Redact(*cur.Config, keys)
		b, _ := Redact(*want.Config, keys)
		for _, c := range kvDiff(partConfig, a, b) {
			c.Why = "root_file"
			out = append(out, step{Change: c})
		}
	}
	if cur.Overrides != nil && want.Overrides != nil && *cur.Overrides != *want.Overrides {
		for _, c := range kvDiff(partOverrides, *cur.Overrides, *want.Overrides) {
			c.Apply = true
			out = append(out, step{Change: c})
		}
	}
	if cur.Adblock != nil && want.Adblock != nil {
		out = append(out, planAdblock(*cur.Adblock, *want.Adblock)...)
	}
	if cur.WG != nil && want.WG != nil {
		out = append(out, planWG(*cur.WG, *want.WG)...)
	}
	return out
}

func planAdblock(cur, want AdblockPart) []step {
	var out []step
	if cur.On != want.On {
		st := map[bool]string{true: "on", false: "off"}
		out = append(out, step{Change{Part: partAdblock, Item: "state", Was: st[cur.On], Will: st[want.On], Apply: true},
			&Op{Verb: "set_state", State: st[want.On]}})
	}
	for _, id := range union(cur.Lists, want.Lists) {
		now, then := slices.Contains(cur.Lists, id), slices.Contains(want.Lists, id)
		if now != then {
			out = append(out, step{Change{Part: partAdblock, Item: "list " + id, Was: onOff(now), Will: onOff(then), Apply: true},
				&Op{Verb: "lists.set", Preset: id, On: then}})
		}
	}
	for _, kind := range []string{"allow", "deny"} {
		now, then := cur.Allow, want.Allow
		if kind == "deny" {
			now, then = cur.Deny, want.Deny
		}
		for _, name := range union(now, then) {
			a, b := slices.Contains(now, name), slices.Contains(then, name)
			if a != b {
				out = append(out, step{Change{Part: partAdblock, Item: kind + " " + name, Was: onOff(a), Will: onOff(b), Apply: true},
					&Op{Verb: "rules.set", Kind: kind, Name: name, On: b}})
			}
		}
	}
	return out
}

// planWG: the settings, then the server on (never off: a restore does not cut a device the
// owner may be using), then the devices the box lacks. A device the archive lacks is kept;
// a name with another key is kept as it is.
func planWG(cur, want WGPart) []step {
	var out []step
	if a, b := settingsText(cur.Settings), settingsText(want.Settings); a != b {
		raw, _ := json.Marshal(want.Settings)
		out = append(out, step{Change{Part: partWG, Item: "settings", Was: a, Will: b, Apply: true}, &Op{Verb: "settings.set", Settings: raw}})
	}
	switch {
	case want.Enabled && !cur.Enabled:
		out = append(out, step{Change{Part: partWG, Item: "server", Was: "off", Will: "on", Apply: true}, &Op{Verb: "start"}})
	case !want.Enabled && cur.Enabled:
		out = append(out, step{Change: Change{Part: partWG, Item: "server", Was: "on", Will: "off", Why: "never_stopped"}})
	}
	for _, p := range want.Peers {
		i := slices.IndexFunc(cur.Peers, func(c WGPeer) bool { return c.Name == p.Name })
		switch {
		case i < 0:
			out = append(out, step{Change{Part: partWG, Item: "device " + p.Name, Was: "", Will: p.PublicKey, Apply: true},
				&Op{Verb: "peer.add", Name: p.Name, PublicKey: p.PublicKey}})
		case cur.Peers[i].PublicKey != p.PublicKey:
			out = append(out, step{Change: Change{Part: partWG, Item: "device " + p.Name, Was: cur.Peers[i].PublicKey, Will: p.PublicKey, Why: "name_taken"}})
		}
	}
	for _, p := range cur.Peers {
		if !slices.ContainsFunc(want.Peers, func(w WGPeer) bool { return w.Name == p.Name }) {
			out = append(out, step{Change: Change{Part: partWG, Item: "device " + p.Name, Was: p.PublicKey, Why: "kept"}})
		}
	}
	return out
}

func settingsText(s WGSettings) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func onOff(b bool) string { return map[bool]string{true: "on", false: "off"}[b] }

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// kvDiff compares two INI texts key by key ("section.key"); a key in one only is "" in the other.
func kvDiff(part, was, will string) []Change {
	a, b := kv(was), kv(will)
	var keys []string
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		keys = append(keys, k)
	}
	var out []Change
	for _, k := range union(keys, nil) {
		if a[k] != b[k] {
			out = append(out, Change{Part: part, Item: k, Was: a[k], Will: b[k]})
		}
	}
	return out
}

func kv(s string) map[string]string {
	out := map[string]string{}
	section := ""
	for line := range strings.Lines(s) {
		t := strings.TrimSpace(line)
		switch {
		case t == "" || t[0] == '#' || t[0] == ';':
		case t[0] == '[' && strings.HasSuffix(t, "]"):
			section = strings.ToLower(strings.TrimSpace(t[1 : len(t)-1]))
		default:
			if k, v, ok := strings.Cut(t, "="); ok {
				out[section+"."+strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
	}
	return out
}
