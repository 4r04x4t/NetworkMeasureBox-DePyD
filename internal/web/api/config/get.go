//go:build !router

package config

import (
	"slices"
	"strconv"

	"nmb/internal/config/speedconf"
	"nmb/internal/web/server"
)

// meta is one key's config_meta member: where the value comes from, whether root's file fixes it,
// and the range or words the web may set.
type meta struct {
	Source  string   `json:"source"`
	Locked  bool     `json:"locked"`
	Min     *int64   `json:"min,omitempty"`
	Max     *int64   `json:"max,omitempty"`
	Allowed []string `json:"allowed,omitempty"`
}

// serveGet is config.get: the flat map of the web keys by API name, typed, and config_meta. A
// host that is not set is null (honest data: no address is invented). No secret is among these
// keys; a future one is served only as <name>_set.
func (a *Area) serveGet(*server.Request) server.Answer {
	conf := a.d.Settings.Read()
	return server.Answer{Body: a.flatMap(&conf)}
}

// flatMap is the body of config.get for settings s.
func (a *Area) flatMap(s *speedconf.Settings) map[string]any {
	view := a.d.Table.View(s)
	out := make(map[string]any, len(view)+2)
	metas := make(map[string]meta, len(view))
	for i := range view {
		e := &a.names.web[i]
		v := &view[i]
		out[e.api] = typed(e.typ, v.Value)
		m := meta{Source: v.Source, Locked: v.Locked, Allowed: v.Options}
		if v.Max != 0 {
			lo, hi := v.Min, v.Max
			m.Min, m.Max = &lo, &hi
		}
		metas[e.api] = m
	}
	stored, root := a.readGroups(), readRoot(a.d.Root)
	for gi := range a.groups {
		g := &a.groups[gi]
		for _, e := range g.keys {
			k, _ := a.keys.Lookup(e.key)
			var x Entry
			a.groupFill(&x, k, root, g, stored[g.name])
			v := ""
			if x.Value != nil {
				v = *x.Value
			}
			out[e.api] = typed(e.typ, v)
			metas[e.api] = meta{Source: x.Source, Allowed: slices.Clone(e.allowed)}
		}
	}
	out["config_meta"] = metas
	// web_settings is the override's state (speedconf's Override* codes, as RT-WEB-2's page had):
	// off means root's file lets the page set nothing, so config.set answers feature_off.
	out["web_settings"] = s.Override.State
	return out
}

// typed is a value's text as its JSON type; a text that does not parse (never from the table's
// own check) and an empty host are null.
func typed(typ, text string) any {
	switch typ {
	case "int", "port":
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return n
		}
		return nil
	case "float":
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return f
		}
		return nil
	case "bool":
		if b, err := strconv.ParseBool(text); err == nil {
			return b
		}
		return nil
	}
	if text == "" {
		return nil
	}
	return text
}
