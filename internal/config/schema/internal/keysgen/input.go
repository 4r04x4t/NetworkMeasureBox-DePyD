// Package keysgen reads the configuration tables of spec/config (keys.json, rules.json,
// codes.json), checks them, and writes the Go table of package schema (F04a-R24; brief C-01
// section 5.1). It is a build tool: the generated file is committed and the gate compares it
// with a fresh run.
package keysgen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// MaxFileBytes bounds each input file; the key table is about 200 KiB.
const MaxFileBytes = 4 << 20

// Schema names the three files carry (F-04.md 1.3 point 3; the meta-schemas are F-07's).
const (
	KeysSchema  = "meta/config-keys.schema.json"
	RulesSchema = "meta/config-rules.schema.json"
	CodesSchema = "meta/config-codes.schema.json"
	formatOne   = 1
)

// Alternative is a literal word valid beside a key's type and the value it means.
type Alternative struct {
	Word  string `json:"word"`
	Means string `json:"means"`
}

// KeyRow is one member of keys.json "keys", as written.
type KeyRow struct {
	Type         string            `json:"type"`
	Class        string            `json:"class"`
	Status       string            `json:"status"`
	Owner        string            `json:"owner"`
	Doc          string            `json:"doc"`
	Python       string            `json:"python"`
	Writers      []string          `json:"writers"`
	Apply        string            `json:"apply"`
	Confirm      string            `json:"confirm"`
	Default      *string           `json:"default"`
	DefaultRule  string            `json:"default_rule"`
	Failsafe     *string           `json:"failsafe"`
	Min          *float64          `json:"min"`
	Max          *float64          `json:"max"`
	MinLen       int               `json:"minlen"`
	MaxLen       int               `json:"maxlen"`
	MinItems     int               `json:"minitems"`
	MaxItems     int               `json:"maxitems"`
	PrefixMin    int               `json:"prefix_min"`
	PrefixMax    int               `json:"prefix_max"`
	Allowed      []string          `json:"allowed"`
	Aliases      map[string]string `json:"aliases"`
	Alternatives []Alternative     `json:"alternatives"`
	EmptyAllowed bool              `json:"empty_allowed"`
	UnknownItems string            `json:"unknown_items"`
	Separators   []string          `json:"separators"`
	Schemes      []string          `json:"schemes"`
	CIDRForm     string            `json:"cidr_form"`
	Checks       []string          `json:"checks"`
	AliasOf      string            `json:"alias_of"`
	AccessKey    bool              `json:"access_key"`
	WriteRule    string            `json:"write_rule"`
	OwnAction    bool              `json:"own_action"`
	Proposed     bool              `json:"proposed"`
	APIName      string            `json:"api_name"`
	APIAliases   []string          `json:"api_aliases"`
	Desc         string            `json:"desc"`
}

// SectionRow is one member of keys.json "sections".
type SectionRow struct {
	Status string `json:"status"`
	Owner  string `json:"owner"`
	Doc    string `json:"doc"`
	Desc   string `json:"desc"`
}

type keysFile struct {
	Schema   string                `json:"$schema"`
	Format   int                   `json:"format"`
	Desc     string                `json:"desc"`
	Keys     map[string]KeyRow     `json:"keys"`
	Sections map[string]SectionRow `json:"sections"`
}

// Cond is one condition of a rule: {key, op, value?, other?} or {check, keys}.
type Cond struct {
	Key   string   `json:"key"`
	Op    string   `json:"op"`
	Value string   `json:"value"`
	Other string   `json:"other"`
	Check string   `json:"check"`
	Keys  []string `json:"keys"`
}

// RuleRow is one rule of rules.json.
type RuleRow struct {
	ID      string   `json:"id"`
	Code    string   `json:"code"`
	Effect  string   `json:"effect"`
	Keys    []string `json:"keys"`
	When    []Cond   `json:"when"`
	Require []Cond   `json:"require"`
	Load    string   `json:"load"`
	Source  string   `json:"source"`
	Desc    string   `json:"desc"`
}

type rulesFile struct {
	Schema string    `json:"$schema"`
	Format int       `json:"format"`
	Desc   string    `json:"desc"`
	Rules  []RuleRow `json:"rules"`
}

// CodeRow is one member of codes.json "codes".
type CodeRow struct {
	Key      string   `json:"key"`
	Severity string   `json:"severity"`
	Kind     string   `json:"kind"`
	Details  []string `json:"details"`
	Desc     string   `json:"desc"`
}

type codesFile struct {
	Schema string              `json:"$schema"`
	Format int                 `json:"format"`
	Desc   string              `json:"desc"`
	Codes  map[string]CodeRow  `json:"codes"`
	Lists  map[string][]string `json:"lists"`
}

// NamedKey is a key row with its name, "<section>.<key>".
type NamedKey struct {
	Name, Section, Key string
	Row                KeyRow
}

// NamedSection is a section row with its name.
type NamedSection struct {
	Name string
	Row  SectionRow
}

// NamedCode is a code row with its name.
type NamedCode struct {
	Name string
	Row  CodeRow
}

// Spec is the checked content of the three files, every list sorted by name (rules as written).
// Inputs are the SHA-256 of keys.json, rules.json and codes.json (lower-case hex), for the header.
type Spec struct {
	Keys     []NamedKey
	Sections []NamedSection
	Rules    []RuleRow
	Codes    []NamedCode
	Lists    map[string][]string
	Inputs   [3]string
}

// Parse decodes and checks the three files. Every error names the file and the member.
func Parse(keys, rules, codes []byte) (*Spec, error) {
	var kf keysFile
	var rf rulesFile
	var cf codesFile
	for _, in := range []struct {
		name string
		data []byte
		into any
	}{{"keys.json", keys, &kf}, {"rules.json", rules, &rf}, {"codes.json", codes, &cf}} {
		if err := decodeStrict(in.data, in.into); err != nil {
			return nil, fmt.Errorf("%s: %w", in.name, err)
		}
	}
	if err := checkHeaders(kf.Schema, kf.Format, rf.Schema, rf.Format, cf.Schema, cf.Format); err != nil {
		return nil, err
	}
	spec := &Spec{Rules: rf.Rules, Lists: cf.Lists, Inputs: [3]string{sha(keys), sha(rules), sha(codes)}}
	spec.Keys = namedKeys(kf.Keys)
	spec.Sections = namedSections(kf.Sections)
	spec.Codes = namedCodes(cf.Codes)
	if err := validate(spec); err != nil {
		return nil, err
	}
	return spec, nil
}

func checkHeaders(ks string, kfm int, rs string, rfm int, cs string, cfm int) error {
	got := []struct {
		file, schema, want string
		format             int
	}{{"keys.json", ks, KeysSchema, kfm}, {"rules.json", rs, RulesSchema, rfm}, {"codes.json", cs, CodesSchema, cfm}}
	for _, g := range got {
		if g.schema != g.want || g.format != formatOne {
			return fmt.Errorf("%s: $schema %q format %d, want %q format %d", g.file, g.schema, g.format, g.want, formatOne)
		}
	}
	return nil
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// decodeStrict decodes one JSON document: bounded size, no unknown member, no duplicate member
// name (I-JSON, RFC 7493), nothing after the value.
func decodeStrict(data []byte, into any) error {
	if len(data) > MaxFileBytes {
		return fmt.Errorf("%d bytes, more than %d", len(data), MaxFileBytes)
	}
	if err := checkDuplicates(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the JSON value")
	}
	return nil
}

func namedKeys(m map[string]KeyRow) []NamedKey {
	out := make([]NamedKey, 0, len(m))
	for name, row := range m {
		sec, key, _ := cutName(name)
		out = append(out, NamedKey{Name: name, Section: sec, Key: key, Row: row})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func namedSections(m map[string]SectionRow) []NamedSection {
	out := make([]NamedSection, 0, len(m))
	for name, row := range m {
		out = append(out, NamedSection{Name: name, Row: row})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func namedCodes(m map[string]CodeRow) []NamedCode {
	out := make([]NamedCode, 0, len(m))
	for name, row := range m {
		out = append(out, NamedCode{Name: name, Row: row})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
