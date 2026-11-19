package schema

import (
	"slices"
	"testing"
)

const typesDoc = `{"$schema": "meta/schema.schema.json", "$defs": {
  "member_name": {"type": "string", "x-format": "member_name", "x-maxBytes": 8}}}`

// T-CHK-1: each keyword of the subset accepts a value and refuses another, with its own code.
func TestKeywordsAcceptAndRefuse(t *testing.T) {
	for _, c := range []struct {
		keyword, schema, good, bad, code string
	}{
		{"type", `{"type": "integer"}`, `3`, `3.5`, CodeType},
		{"type with null", `{"type": ["string", "null"]}`, `null`, `1`, CodeType},
		{"type number", `{"type": "number"}`, `3.5`, `"3.5"`, CodeType},
		{"properties", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "boolean"}}}`, `{"a": true}`, `{"a": 1}`, CodeType},
		{"additionalProperties false", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "boolean"}}}`, `{}`, `{"b": true}`, CodeUnknownMember},
		{"required", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "boolean"}}, "required": ["a"]}`, `{"a": false}`, `{}`, CodeRequired},
		{"enum", `{"type": "string", "enum": ["a", "b"]}`, `"b"`, `"c"`, CodeEnum},
		{"const", `{"type": "number", "const": 1}`, `1.0`, `2`, CodeConst},
		{"minimum", `{"type": "integer", "minimum": 2}`, `2`, `1`, CodeMinimum},
		{"maximum", `{"type": "number", "maximum": 2.5}`, `2.5`, `2.6`, CodeMaximum},
		{"minItems", `{"type": "array", "minItems": 1, "items": {"type": "integer"}}`, `[1]`, `[]`, CodeMinItems},
		{"maxItems", `{"type": "array", "maxItems": 1, "items": {"type": "integer"}}`, `[1]`, `[1, 2]`, CodeMaxItems},
		{"uniqueItems", `{"type": "array", "uniqueItems": true, "items": {"type": "number"}}`, `[1, 2]`, `[1, 1.0]`, CodeUnique},
		{"items", `{"type": "array", "items": {"type": "string"}}`, `["a"]`, `["a", 1]`, CodeType},
		{"x-maxBytes", `{"type": "string", "x-maxBytes": 2}`, `"\u00e9"`, `"\u00e9a"`, CodeMaxBytes},
		{"$ref", `{"$ref": "spec/types.json#/$defs/member_name"}`, `"a_b"`, `"1ab"`, CodeFormat},
		{"x-format through $ref, bounds of the entry", `{"$ref": "spec/types.json#/$defs/member_name"}`, `"abcdefgh"`, `"abcdefghi"`, CodeMaxBytes},
		{"map form x-keys", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name", "x-maxMembers": 2}`, `{"a": 1}`, `{"1a": 1}`, CodeKeys},
		{"map form x-maxMembers", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name", "x-maxMembers": 2}`, `{"a": 1, "b": 2}`, `{"a": 1, "b": 2, "c": 3}`, CodeMaxMembers},
		{"map form values", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name", "x-maxMembers": 2}`, `{"a": 1}`, `{"a": "1"}`, CodeType},
		{"x-keys registry", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "route", "x-maxMembers": 2}`, `{"status": 1}`, `{"nope": 1}`, CodeKeys},
		{"x-ref-kind", `{"type": "string", "x-ref-kind": "code:color"}`, `"red"`, `"blue"`, CodeRefUnresolved},
		{"x-ref-kind exact value", `{"type": "string", "x-ref-kind": "code:color"}`, `"red"`, `"red "`, CodeRefUnresolved},
		{"x-sort-by keys are unique", `{"type": "array", "x-sort-by": "id", "items": {"type": "object", "additionalProperties": false, "properties": {"id": {"type": "string"}}, "required": ["id"]}}`, `[{"id": "a"}, {"id": "b"}]`, `[{"id": "a"}, {"id": "a"}]`, CodeSortKey},
	} {
		t.Run(c.keyword, func(t *testing.T) {
			s := setOf(t, map[string]string{"spec/test/s.json": schemaDoc(c.schema), TypesPath: typesDoc})
			if fs := s.CheckSchemas(); len(fs) != 0 {
				t.Fatalf("the case's schema is not valid:\n%s", joined(fs))
			}
			if r := s.Validate("spec/x.json", decode(t, c.good), "spec/test/s.json"); len(r.Findings) != 0 {
				t.Fatalf("%s refused %s:\n%s", c.schema, c.good, joined(r.Findings))
			}
			r := s.Validate("spec/x.json", decode(t, c.bad), "spec/test/s.json")
			if !slices.Contains(codes(r.Findings), c.code) {
				t.Fatalf("%s accepted %s (or gave %v), want %s", c.schema, c.bad, codes(r.Findings), c.code)
			}
		})
	}
}

// Annotations and the member-level extensions are keywords of the subset that a spec value
// passes whatever they say; x-any accepts any value (in the two meta-schemas that may hold it).
func TestAnnotationKeywords(t *testing.T) {
	s := setOf(t, map[string]string{"spec/test/s.json": schemaDoc(`{"type": "object", "additionalProperties": false, "properties": {
	  "a": {"type": "string", "description": "d", "default": "x", "x-alias": ["b"], "x-secret": true, "x-existing": "iface"},
	  "l": {"type": "array", "x-csv": true, "items": {"type": "string"}}}}`)})
	if fs := s.CheckSchemas(); len(fs) != 0 {
		t.Fatalf("annotations refused:\n%s", joined(fs))
	}
	if r := s.Validate("spec/x.json", decode(t, `{"a": "y", "l": ["p"]}`), "spec/test/s.json"); len(r.Findings) != 0 {
		t.Fatalf("value refused:\n%s", joined(r.Findings))
	}
	meta := s.Doc(MetaSchemaPath)
	free := meta.Get("$defs").Get("schema").Get("properties").Get("default")
	if !isTrue(free.Get("x-any")) {
		t.Fatal("the schema meta-schema has no free value for default")
	}
	w := &walker{set: s, file: "spec/x.json", hints: nil, freeOK: true, out: NewCollector()}
	w.check(decode(t, `{"any": [1, {"thing": null}]}`), node{file: MetaSchemaPath, sch: free}, nil, 0)
	if w.out.Len() != 0 {
		t.Fatalf("x-any refused a value:\n%s", joined(w.out.Findings()))
	}
	w = &walker{set: s, file: "spec/x.json", hints: nil, out: NewCollector()}
	w.check(decode(t, `{"any": 1}`), node{file: MetaSchemaPath, sch: free}, nil, 0)
	if !slices.Contains(codes(w.out.Findings()), CodeType) {
		t.Fatalf("a free value accepted for a file whose meta-schema allows none: %v", codes(w.out.Findings()))
	}
}

// Hints: x-order and x-sort-by reach the canonical writer.
func TestValidateGivesHints(t *testing.T) {
	s := setOf(t, map[string]string{"spec/test/s.json": schemaDoc(`{"type": "object", "additionalProperties": false,
	  "properties": {"b": {"type": "integer"}, "a": {"type": "array", "x-sort-by": "id", "items": {"type": "object",
	    "additionalProperties": false, "properties": {"id": {"type": "string"}}, "required": ["id"]}}}, "x-order": ["b", "a"]}`)})
	v := decode(t, `{"a": [{"id": "z"}, {"id": "y"}], "b": 1}`)
	r := s.Validate("spec/x.json", v, "spec/test/s.json")
	if len(r.Findings) != 0 {
		t.Fatal(joined(r.Findings))
	}
	if h := r.Hints[v]; len(h.Order) != 2 || h.Order[0] != "b" {
		t.Fatalf("x-order hint: %+v", h)
	}
	if h := r.Hints[v.Get("a")]; h.SortBy != "id" {
		t.Fatalf("x-sort-by hint: %+v", h)
	}
}

// A named type of x-keys without spec/types.json is checked by its code grammar alone, and a
// named type without an implementation is refused, never passed.
func TestNamedTypesFailClosed(t *testing.T) {
	s := setOf(t, map[string]string{"spec/test/s.json": schemaDoc(`{"type": "object", "additionalProperties": {"type": "integer"},
	  "x-keys": "member_name", "x-maxMembers": 9}`), "spec/test/u.json": schemaDoc(`{"type": "object",
	  "additionalProperties": {"type": "integer"}, "x-keys": "no_such_type", "x-maxMembers": 9}`)})
	if !s.TypesAbsent {
		t.Fatal("TypesAbsent is false without spec/types.json")
	}
	if r := s.Validate("spec/x.json", decode(t, `{"ok_name": 1}`), "spec/test/s.json"); len(r.Findings) != 0 {
		t.Fatal(joined(r.Findings))
	}
	if r := s.Validate("spec/x.json", decode(t, `{"9": 1}`), "spec/test/s.json"); !slices.Contains(codes(r.Findings), CodeKeys) {
		t.Fatalf("grammar not applied: %v", codes(r.Findings))
	}
	if r := s.Validate("spec/x.json", decode(t, `{"a": 1}`), "spec/test/u.json"); !slices.Contains(codes(r.Findings), CodeFormat) {
		t.Fatalf("an unimplemented named type passed: %v", codes(r.Findings))
	}
}
