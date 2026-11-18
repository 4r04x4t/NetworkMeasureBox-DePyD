// Package schema is the configuration key table of nmb.conf, generated from spec/config/keys.json,
// rules.json and codes.json (F-04a section 5, F04a-R24): every key with its type, limits, default,
// class, writers and the other members of spec/config/README.md, the known and reserved sections,
// the cross-key rules, the codes, and one typed struct per section with Defaults().
//
// The table is data only: it reads no file and does no I/O. Values are checked by the reader of
// C-01a; the store (C-01b) uses the table through Load.
package schema

//go:generate go run ./gen -spec ../../../spec/config -out spec_gen.go

import "slices"

// Class is the one class list of F04a-R13.
type Class string

// The classes.
const (
	ClassPlain    Class = "plain"
	ClassPersonal Class = "personal"
	ClassSecret   Class = "secret"
)

// Status of a key (F-04a 3.4.1, 3.11).
type Status string

// The statuses.
const (
	StatusActive        Status = "active"
	StatusAlias         Status = "alias"
	StatusRemoved       Status = "removed"
	StatusCompatIgnored Status = "compat-ignored"
)

// Default rules of a key without a default (F-04a 3.5.27).
const (
	RuleGenerated = "generated"
	RuleDetect    = "detect"
)

// Bound is a numeric limit of keys.json; Set is false when the row has none.
type Bound struct {
	Set   bool
	Value float64
}

// Alias is a read form of an enum word (F-04a 3.11.2).
type Alias struct{ From, To string }

// Alternative is a literal word valid beside a key's type and what it means ("" = not set).
type Alternative struct{ Word, Means string }

// Key is one row of keys.json. Type is the type as written ("list<host>"); Item is T of list<T>.
type Key struct {
	Name, Section, Key, Type, Item string
	Class                          Class
	Status                         Status
	Default                        string
	HasDefault                     bool
	DefaultRule                    string
	Failsafe                       string
	HasFailsafe                    bool
	Min, Max                       Bound
	MinLen, MaxLen                 int
	MinItems, MaxItems             int
	PrefixMin, PrefixMax           int
	Allowed                        []string
	Aliases                        []Alias
	Alternatives                   []Alternative
	EmptyAllowed                   bool
	UnknownItems                   string
	Separators                     []string
	Schemes                        []string
	CIDRForm                       string
	Checks                         []string
	AliasOf                        string
	Writers                        []string
	AccessKey                      bool
	WriteRule                      string
	Apply, Confirm                 string
	OwnAction                      bool
	Owner, Doc, Python             string
	Proposed                       bool
	APIName                        string
	APIAliases                     []string
}

// Effective is the value a missing or invalid key has (F-04a 3.4.1): its default, or none for a
// key whose value is generated at first start or not used (ok false).
func (k Key) Effective() (string, bool) {
	return k.Default, k.HasDefault
}

// FailsafeValue is the value while the file is unreadable (F-04a 3.4.2).
func (k Key) FailsafeValue() (string, bool) {
	if k.HasFailsafe {
		return k.Failsafe, true
	}
	return k.Effective()
}

// MayWrite reports whether a change through channel may set the key (F-04a 3.9.2).
func (k Key) MayWrite(channel string) bool { return slices.Contains(k.Writers, channel) }

func (k Key) clone() Key {
	k.Allowed = slices.Clone(k.Allowed)
	k.Aliases = slices.Clone(k.Aliases)
	k.Alternatives = slices.Clone(k.Alternatives)
	k.Separators = slices.Clone(k.Separators)
	k.Schemes = slices.Clone(k.Schemes)
	k.Checks = slices.Clone(k.Checks)
	k.Writers = slices.Clone(k.Writers)
	k.APIAliases = slices.Clone(k.APIAliases)
	return k
}

// Section is a known section, or a reserved one that has no keys yet (F-04a 3.5.27).
type Section struct {
	Name     string
	Reserved bool
	Owner    string
	Doc      string
}

// Cond is a condition of a rule: {Key, Op, Value, Other} or {Check, Keys} (spec/config/README.md).
type Cond struct {
	Key, Op, Value, Other, Check string
	Keys                         []string
}

// Rule is a cross-key rule of rules.json (F-04a 3.9.3).
type Rule struct {
	ID, Code, Effect string
	Keys             []string
	When, Require    []Cond
}

func (r Rule) clone() Rule {
	r.Keys = slices.Clone(r.Keys)
	r.When = cloneConds(r.When)
	r.Require = cloneConds(r.Require)
	return r
}

func cloneConds(cs []Cond) []Cond {
	out := slices.Clone(cs)
	for i := range out {
		out[i].Keys = slices.Clone(out[i].Keys)
	}
	return out
}

// Code is a code of codes.json with its translation key, severity, kind and detail names.
type Code struct {
	Name, Key, Severity, Kind string
	Details                   []string
}
