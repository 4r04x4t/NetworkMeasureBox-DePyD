// Package schema is the restricted JSON Schema subset of F-04.md 1.4 (and F-04e 5.1) in code:
// it checks schema documents against the rules the subset cannot state about itself and
// validates spec values against them, without a general JSON Schema library, so the C code base
// can do the same later (brief F-07 4.6, 4.15.2).
//
// A schema document is a spec file whose $schema is meta/schema.schema.json. A $ref is resolved
// from the repository root and names a whole schema file or one entry of its top-level $defs
// (check schema_ref_form). Every recursion is bounded: the walk over a value by the value's
// depth (spec_depth, enforced by the decoder), a chain of bare references by ref_depth.
package schema

import (
	"sort"

	"nmb/tools/speccheck/specjson"
)

// Check codes of this package (speccheck prints them; the vectors of area meta name them).
const (
	CodeType          = "value_type"
	CodeRequired      = "value_required"
	CodeUnknownMember = "value_unknown_member"
	CodeEnum          = "value_enum"
	CodeConst         = "value_const"
	CodeMinimum       = "value_minimum"
	CodeMaximum       = "value_maximum"
	CodeMinItems      = "value_min_items"
	CodeMaxItems      = "value_max_items"
	CodeUnique        = "value_unique"
	CodeMaxBytes      = "value_max_bytes"
	CodeMaxMembers    = "value_max_members"
	CodeKeys          = "value_keys"
	CodeFormat        = "value_format"
	CodeSortKey       = "value_sort_key"
	CodeRefUnresolved = "ref_unresolved"

	CodeKeyword      = "schema_keyword"
	CodeKeywordPlace = "schema_keyword_place"
	CodeTypeForm     = "schema_type"
	CodeObjectForm   = "schema_object_form"
	CodeArrayForm    = "schema_array_form"
	CodeMapForm      = "map_form"
	CodeRequiredForm = "schema_required"
	CodeOrderForm    = "schema_x_order"
	CodeSortByForm   = "schema_x_sort_by"
	CodeEnumForm     = "schema_enum"
	CodeDefsPlace    = "schema_defs_place"
	CodeXAnyScope    = "x_any_scope"
	CodeRefForm      = "schema_ref_form"
	CodeRefCycle     = "schema_ref_cycle"
	CodeRefDepth     = "schema_ref_depth"
	CodeNamedType    = "named_type_form"
)

// Finding is one problem: its check code, the file, a JSON pointer into the file and a message.
type Finding struct {
	Code    string
	File    string
	Pointer string
	Msg     string
	// More > 0 marks a counting finding: it stands for that many findings left out (Collector).
	More int
}

// SortFindings orders findings by file, pointer, code and message, so the output order is fixed.
func SortFindings(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Pointer != b.Pointer {
			return a.Pointer < b.Pointer
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Msg < b.Msg
	})
}

// Places of the spec form that the subset names.
const (
	// MetaSchema is the meta-schema of every schema file (kind schema, O-F04-123), as $schema
	// names it (relative to spec/) and as a repository path.
	MetaSchema     = "meta/schema.schema.json"
	MetaSchemaPath = "spec/" + MetaSchema
	// VectorMetaPath is the other file where x-any is allowed (F-04.md 1.4).
	VectorMetaPath = "spec/meta/vector.schema.json"
	// TypesPath holds the named types; x-format appears only in its $defs entries.
	TypesPath = "spec/types.json"
)

// freeAllowed reports the two files where a free value (x-any) may stand (F-04.md 1.4,
// O-F04-661).
func freeAllowed(file string) bool { return file == MetaSchemaPath || file == VectorMetaPath }

// Resolver answers x-ref-kind and the registry form of x-keys: whether a registry of that name
// exists, and whether value is in it. err reports a registry whose source cannot be read.
type Resolver interface {
	Lookup(registry, value string) (known, has bool, err error)
}

// Set is the schema documents of one tree, by repository path.
type Set struct {
	docs     map[string]*specjson.Value
	resolver Resolver
	refDepth int
	// enums and required are the sets of the schemas' enum and required lists, built once per
	// list and run, so checking a value costs one lookup, not a walk over the whole list.
	enums    map[*specjson.Value]map[string]bool
	required map[*specjson.Value]nameList
	// orders are the layout hints of the x-order lists, built once per list; roots the root
	// schema of each document; named the spec/types.json entries by x-format name. Each is
	// built once, so no check repeats work proportional to a schema for every value it checks.
	orders map[*specjson.Value]specjson.Hint
	roots  map[string]*specjson.Value
	named  map[string]*specjson.Value
	// TypesAbsent is true when the tree has no spec/types.json: a named type of x-keys is then
	// checked by its code grammar alone (F-04e 5.1: "implemented in code by each code base").
	TypesAbsent bool
}

// NewSet takes the schema documents (path → decoded file), the registry resolver and the longest
// chain of references allowed (ref_depth).
func NewSet(docs map[string]*specjson.Value, r Resolver, refDepth int) *Set {
	_, hasTypes := docs[TypesPath]
	s := &Set{docs: docs, resolver: r, refDepth: refDepth, TypesAbsent: !hasTypes,
		enums: map[*specjson.Value]map[string]bool{}, required: map[*specjson.Value]nameList{},
		orders: map[*specjson.Value]specjson.Hint{}, roots: map[string]*specjson.Value{}}
	return s
}

// Doc returns a schema document by path, or nil.
func (s *Set) Doc(path string) *specjson.Value { return s.docs[path] }

// Paths returns the paths of the schema documents, sorted.
func (s *Set) Paths() []string {
	out := make([]string, 0, len(s.docs))
	for p := range s.docs {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// node is one schema with the file it lies in (the base of nothing: references are always
// written from the repository root).
type node struct {
	file string
	sch  *specjson.Value
}

// rootOf returns the root schema of a document by path (nil when the set has no such
// document), built once per document.
func (s *Set) rootOf(path string) *specjson.Value {
	r, ok := s.roots[path]
	if !ok && s.docs[path] != nil {
		r = root(s.docs[path])
		s.roots[path] = r
	}
	return r
}

// root returns the root schema of a document: the document without its file members $schema
// and $defs, which are not schema keywords there.
func root(doc *specjson.Value) *specjson.Value {
	out := &specjson.Value{Kind: specjson.Object, Pos: doc.Pos}
	for _, m := range doc.Members {
		if m.Name != "$schema" && m.Name != "$defs" {
			out.Members = append(out.Members, m)
		}
	}
	return out
}

// defsOnly reports a schema document whose root is no schema: it holds $defs entries (and a
// description at most), as spec/types.json does. Its entries are named by $ref, the whole file
// never (schema_ref_form), and as a meta-schema it accepts nothing.
func (s *Set) defsOnly(path string) bool {
	doc := s.docs[path]
	for _, m := range s.rootOf(path).Members {
		if m.Name != "description" {
			return false
		}
	}
	defs := doc.Get("$defs")
	return defs != nil && defs.Kind == specjson.Object && len(defs.Members) > 0
}
