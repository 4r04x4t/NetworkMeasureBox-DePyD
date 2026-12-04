//go:build !router

package config

import (
	"slices"
	"strings"

	"nmb/internal/config/ini"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/config/value"
)

// The settings list of the general build (package SETTINGS-ALL): every active key of
// spec/config/keys.json with its type, limits, default, class, apply and confirm, in one of three
// states. Editable: a key of the web table (written to the override file the build reads); the
// web page and nmbd --config-set may change it. Read only: a key the general build reads from
// root's nmb.conf only (speedconf.GeneralReadKeys); its value as root's file has it. Not in this
// build: nothing in this build reads it; no value is shown and nothing can save it.
//
// Secrets (class secret) are never sent: only whether root's file sets one. No key of the web
// table is a secret, an access key or a timed-confirm key (buildNames refuses such a table).

// The three states of a key.
const (
	StateEditable   = "editable"
	StateReadOnly   = "read_only"
	StateNotInBuild = "not_in_build"
)

// The sources of a value besides speedconf's: root's file held a value the key's type refuses
// (the default applies), and root's file could not be read (the value is unknown).
const (
	SourceInvalid    = "invalid"
	SourceUnreadable = "unreadable"
	classSecret      = "secret"
	trustedKey       = "web.trusted_interfaces"
)

// Entry is one key of the list.
type Entry struct {
	Key         string   `json:"key"`
	Section     string   `json:"section"`
	State       string   `json:"state"`
	API         string   `json:"api,omitempty"`
	Type        string   `json:"type"`
	Class       string   `json:"class"`
	Apply       string   `json:"apply"`
	Confirm     string   `json:"confirm"`
	Default     *string  `json:"default,omitempty"`
	DefaultRule string   `json:"default_rule,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MaxLen      int      `json:"maxlen,omitempty"`
	MaxItems    int      `json:"maxitems,omitempty"`
	Allowed     []string `json:"allowed,omitempty"`
	// Value is the current value's text (absent for a secret and outside the build).
	Value *string `json:"value,omitempty"`
	// Set is whether a secret has a value (absent for any other key).
	Set *bool `json:"set,omitempty"`
	// Source is default, file, web, invalid or unreadable (absent outside the build).
	Source string `json:"source,omitempty"`
	Locked bool   `json:"locked,omitempty"`
}

// rootFile is what the list takes of root's nmb.conf: its parsed text, or unreadable.
type rootFile struct {
	doc        *ini.Doc
	unreadable bool
	trusted    []string
	trustedBad bool
}

func readRoot(src speedconf.Source) rootFile {
	if src.Folder == "" {
		return rootFile{unreadable: true}
	}
	raw, state, _ := speedconf.ReadRaw(src)
	switch state {
	case speedconf.StateMissing:
		return rootFile{doc: ini.Parse(nil)}
	case speedconf.StateOK:
	default:
		return rootFile{unreadable: true}
	}
	trusted, code := speedconf.TrustedInterfaces(src)
	return rootFile{doc: ini.Parse(raw), trusted: trusted, trustedBad: code != ""}
}

// Catalog is the list now: root's file read fresh, the web values from s.
func (a *Area) Catalog(s *speedconf.Settings) []Entry {
	root := readRoot(a.d.Root)
	view := a.d.Table.View(s)
	reads := map[string]bool{}
	for _, k := range speedconf.GeneralReadKeys() {
		reads[k] = true
	}
	var out []Entry
	stored := a.readGroups()
	for _, k := range a.keys.Keys() {
		if k.Status != schema.StatusActive {
			continue
		}
		e := describe(k)
		g, ge := a.groupOf(k.Name, true)
		switch at := slices.IndexFunc(a.names.web, func(w entry) bool { return w.key == k.Name }); {
		case g != nil:
			a.groupFill(&e, k, root, g, stored[g.name])
			e.State, e.API = StateEditable, ge.api
		case at >= 0:
			v := view[at]
			e.State, e.API, e.Source, e.Locked = StateEditable, a.names.web[at].api, v.Source, a.d.Table.Locked(v.Field, s)
			e.Value = &v.Value
			if v.Max != 0 { // the web table's range (the engine's limits narrow the spec's)
				lo, hi := float64(v.Min), float64(v.Max)
				e.Min, e.Max = &lo, &hi
			}
		case reads[k.Name]:
			e.State = StateReadOnly
			root.fill(&e, k)
		default:
			e.State = StateNotInBuild
		}
		out = append(out, e)
	}
	return out
}

// readGroups are the stored maps by group name; a store that cannot be read counts as empty.
func (a *Area) readGroups() map[string]map[string]string {
	out := make(map[string]map[string]string, len(a.groups))
	for i := range a.groups {
		m, err := a.groups[i].read()
		if err != nil {
			m = map[string]string{}
		}
		out[a.groups[i].name] = m
	}
	return out
}

// groupFill sets a group key's value: the stored one (source web), else root's nmb.conf value
// when the reader reads it there, else the default.
func (a *Area) groupFill(e *Entry, k schema.Key, root rootFile, g *group, stored map[string]string) {
	v, src := g.value(a.keys, stored, k.Name)
	e.Source, e.Value = src, &v
	if src == sourceDefault && g.rootFirst(k.Name) {
		root.fill(e, k) // not set here: root's nmb.conf value, which the reader takes then
	}
}

// describe is the spec part of a key's entry.
func describe(k schema.Key) Entry {
	e := Entry{Key: k.Name, Section: k.Section, Type: k.Type, Class: string(k.Class), Apply: k.Apply, Confirm: k.Confirm,
		DefaultRule: k.DefaultRule, MaxLen: k.MaxLen, MaxItems: k.MaxItems, Allowed: slices.Clone(k.Allowed)}
	if def, ok := k.Effective(); ok && string(k.Class) != classSecret {
		e.Default = &def
	}
	if k.Min.Set {
		v := k.Min.Value
		e.Min = &v
	}
	if k.Max.Set {
		v := k.Max.Value
		e.Max = &v
	}
	return e
}

// fill sets a read-only key's value from root's file: the canonical text of a valid value
// (source file), the default of a missing (default) or refused one (invalid). A secret gets
// only Set.
func (r rootFile) fill(e *Entry, k schema.Key) {
	if r.unreadable {
		e.Source = SourceUnreadable
		return
	}
	opt, found := r.doc.Get(k.Section, k.Key)
	if string(k.Class) == classSecret {
		set := found && strings.TrimSpace(opt.Value) != ""
		e.Set, e.Source = &set, "file"
		if !found {
			e.Source = speedconf.SourceDefault
		}
		return
	}
	text, source := "", speedconf.SourceDefault
	switch {
	case k.Name == trustedKey && found && !r.trustedBad:
		text, source = strings.Join(r.trusted, ", "), speedconf.SourceFile
	case k.Name == trustedKey && found:
		source = SourceInvalid
	case found:
		if res := value.Check(k, opt.Value); res.OK {
			text, source = res.Text, speedconf.SourceFile
		} else {
			source = SourceInvalid
		}
	}
	if source != speedconf.SourceFile {
		if def, ok := k.Effective(); ok {
			text = def
		}
	}
	e.Value, e.Source = &text, source
}

// Get is one key's entry by its F-04a name or its API name.
func (a *Area) Get(s *speedconf.Settings, name string) (Entry, bool) {
	for _, e := range a.Catalog(s) {
		if e.Key == name || (e.API != "" && e.API == name) {
			return e, true
		}
	}
	return Entry{}, false
}
