package schema

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// T-CHK-1..3: spec/meta/schema.schema.json checks every schema file, itself included, and the
// subset's own rules pass on every real meta-schema (O-F04-123).
func TestMetaSchemaChecksItself(t *testing.T) {
	s := NewSet(realMetas(t), fakeResolver{}, 8)
	if fs := s.CheckSchemas(); len(fs) != 0 {
		t.Fatalf("subset rules on the real meta-schemas:\n%s", joined(fs))
	}
	for _, p := range s.Paths() {
		if r := s.Validate(p, s.Doc(p), MetaSchemaPath); len(r.Findings) != 0 {
			t.Errorf("%s against the schema meta-schema:\n%s", p, joined(r.Findings))
		}
	}
}

// The meta-schema lists exactly the keywords this validator implements, plus the two file
// members of a schema file.
func TestMetaSchemaListsTheSubset(t *testing.T) {
	props := realMetas(t)[MetaSchemaPath].Get("$defs").Get("schema").Get("properties")
	var listed []string
	for _, m := range props.Members {
		if _, ok := keywordClass(m.Name); !ok && m.Name != "$defs" && m.Name != "$schema" {
			t.Errorf("the meta-schema allows %q, which the validator does not implement", m.Name)
		}
		listed = append(listed, m.Name)
	}
	for _, k := range []string{"type", "properties", "required", "additionalProperties", "enum", "const", "minimum", "maximum",
		"minItems", "maxItems", "uniqueItems", "items", "$ref", "$defs", "default", "description", "x-maxBytes", "x-format",
		"x-alias", "x-secret", "x-csv", "x-existing", "x-keys", "x-maxMembers", "x-any", "x-order", "x-sort-by", "x-ref-kind"} {
		if _, ok := keywordClass(k); !ok && k != "$defs" {
			t.Errorf("keyword %q of F-04.md 1.4 is not implemented", k)
		}
		if !slices.Contains(listed, k) {
			t.Errorf("keyword %q of F-04.md 1.4 is missing from the meta-schema", k)
		}
	}
}

// T-CHK-2: a keyword outside the subset is refused in any schema file, a meta-schema included,
// by the subset rules and by the meta-schema.
func TestForbiddenKeywords(t *testing.T) {
	for _, k := range []string{`"pattern": "^a"`, `"oneOf": []`, `"anyOf": []`, `"allOf": []`, `"if": {}`,
		`"patternProperties": {}`, `"format": "email"`, `"additionalItems": false`} {
		s := setOf(t, map[string]string{"spec/meta/bad.schema.json": schemaDoc(`{"type": "string", ` + k + `}`)})
		fs := s.CheckSchemas()
		if !slices.Contains(codes(fs), CodeKeyword) {
			t.Errorf("%s: subset rules gave %v", k, codes(fs))
		}
		r := s.Validate("spec/meta/bad.schema.json", s.Doc("spec/meta/bad.schema.json"), MetaSchemaPath)
		if !slices.Contains(codes(r.Findings), CodeUnknownMember) {
			t.Errorf("%s: the meta-schema gave %v", k, codes(r.Findings))
		}
	}
}

// T-CHK-3 and the forms the meta-schema cannot state.
func TestSubsetForms(t *testing.T) {
	for _, c := range []struct {
		name, file, schema, code string
	}{
		{"type list without null", "spec/a.json", `{"type": ["string", "integer"]}`, CodeTypeForm},
		{"unknown type", "spec/a.json", `{"type": "int"}`, CodeTypeForm},
		{"keyword of another type", "spec/a.json", `{"type": "integer", "x-maxBytes": 3}`, CodeKeywordPlace},
		{"keyword without type", "spec/a.json", `{"minItems": 1}`, CodeKeywordPlace},
		{"object not closed", "spec/a.json", `{"type": "object", "properties": {}}`, CodeObjectForm},
		{"additionalProperties true", "spec/a.json", `{"type": "object", "additionalProperties": true}`, CodeObjectForm},
		{"map form without x-keys", "spec/a.json", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-maxMembers": 3}`, CodeMapForm},
		{"map form without x-maxMembers", "spec/a.json", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name"}`, CodeMapForm},
		{"map form above 65536", "spec/a.json", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name", "x-maxMembers": 65537}`, CodeMapForm},
		{"properties beside a map", "spec/a.json", `{"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name", "x-maxMembers": 3, "properties": {}}`, CodeMapForm},
		{"x-keys without a map", "spec/a.json", `{"type": "object", "additionalProperties": false, "x-keys": "member_name"}`, CodeMapForm},
		{"required outside properties", "spec/a.json", `{"type": "object", "additionalProperties": false, "properties": {}, "required": ["a"]}`, CodeRequiredForm},
		{"x-order incomplete", "spec/a.json", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "integer"}, "b": {"type": "integer"}}, "x-order": ["a"]}`, CodeOrderForm},
		{"x-sort-by not required", "spec/a.json", `{"type": "array", "x-sort-by": "id", "items": {"type": "object", "additionalProperties": false, "properties": {"id": {"type": "string"}}}}`, CodeSortByForm},
		{"x-sort-by not a scalar key", "spec/a.json", `{"type": "array", "x-sort-by": "id", "items": {"type": "object", "additionalProperties": false, "properties": {"id": {"type": "boolean"}}, "required": ["id"]}}`, CodeSortByForm},
		{"enum with a duplicate", "spec/a.json", `{"type": "integer", "enum": [1, 1]}`, CodeEnumForm},
		{"enum of objects", "spec/a.json", `{"type": "object", "additionalProperties": false, "enum": [{}]}`, CodeEnumForm},
		{"nested $defs", "spec/a.json", `{"type": "object", "additionalProperties": false, "properties": {"a": {"$defs": {}}}}`, CodeDefsPlace},
		{"$ref deeper pointer", "spec/a.json", `{"$ref": "spec/types.json#/$defs/member_name/type"}`, CodeRefForm},
		{"$ref relative", "spec/a.json", `{"$ref": "types.json#/$defs/member_name"}`, CodeRefForm},
		{"$ref local fragment", "spec/a.json", `{"$ref": "#/$defs/member_name"}`, CodeRefForm},
		{"$ref outside spec", "spec/a.json", `{"$ref": "data/countries/x.json"}`, CodeRefForm},
		{"$ref with dotdot", "spec/a.json", `{"$ref": "spec/../spec/types.json"}`, CodeRefForm},
		{"$ref to a missing entry", "spec/a.json", `{"$ref": "spec/types.json#/$defs/nope"}`, CodeRefForm},
		{"$ref to a data file", "spec/a.json", `{"$ref": "spec/kinds.json"}`, CodeRefForm},
		{"$ref with a validating sibling", "spec/a.json", `{"$ref": "spec/types.json#/$defs/member_name", "x-maxBytes": 3}`, CodeRefForm},
		{"x-format outside types.json", "spec/a.json", `{"type": "string", "x-format": "member_name"}`, CodeNamedType},
		{"x-format nested in types.json", TypesPath, `{"$defs": {"t": {"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string", "x-format": "member_name"}}}}}`, CodeNamedType},
		{"x-any in a data schema", "spec/api/schemas/a/b.in.json", `{"type": "object", "additionalProperties": false, "properties": {"a": {"x-any": true}}}`, CodeXAnyScope},
		{"x-any with a sibling", MetaSchemaPath, `{"$defs": {"schema": {"x-any": true, "type": "string"}}}`, CodeKeywordPlace},
	} {
		formCase(t, c.name, c.file, c.schema, c.code)
	}
}

// formCase checks that one schema file (with the test's spec/types.json beside it, unless it is
// that file) gives the code.
func formCase(t *testing.T, name, file, sch, code string) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		s := setOf(t, map[string]string{file: schemaDoc(sch), TypesPath: typesDoc})
		if file == TypesPath {
			s = setOf(t, map[string]string{TypesPath: schemaDoc(sch)})
		}
		if got := codes(s.CheckSchemas()); !slices.Contains(got, code) {
			t.Fatalf("%s: codes %v, want %s", sch, got, code)
		}
	})
}

// Free values only by x-any (F-04.md 1.4, review round 1): a schema without type, or an array
// without items, would accept any value outside the x-any scope, and a reference into the schema
// meta-schema would bring its free values along.
func TestFreeValueForms(t *testing.T) {
	for _, c := range []struct {
		name, file, schema, code string
	}{
		{"empty schema", "spec/api/schemas/a/b.in.json", `{"type": "object", "additionalProperties": false, "properties": {"a": {}}}`, CodeTypeForm},
		{"annotation-only schema", "spec/meta/csv-columns.schema.json", `{"type": "object", "additionalProperties": false, "properties": {"a": {"description": "anything"}}}`, CodeTypeForm},
		{"const without type", "spec/a.json", `{"const": {"a": [1]}}`, CodeTypeForm},
		{"array without items", "spec/api/schemas/a/b.in.json", `{"type": "array", "maxItems": 4}`, CodeArrayForm},
		{"array or null without items", "spec/a.json", `{"type": ["array", "null"]}`, CodeArrayForm},
		{"$ref to the schema meta-schema's free values", "spec/api/schemas/a/b.in.json", `{"type": "object", "additionalProperties": false, "properties": {"a": {"$ref": "spec/meta/schema.schema.json#/$defs/schema"}}}`, CodeXAnyScope},
		{"$ref to the schema meta-schema from another meta-schema", "spec/meta/csv-columns.schema.json", `{"$ref": "spec/meta/schema.schema.json"}`, CodeXAnyScope},
		{"$ref to a file of $defs only", "spec/a.json", `{"$ref": "spec/types.json"}`, CodeRefForm},
	} {
		formCase(t, c.name, c.file, c.schema, c.code)
	}
}

// O-F04-703, vectors meta/ref-cycle and meta/ref-depth: a cycle of two files and a chain of 9
// references are refused, a chain of 8 is accepted, and the schema meta-schema's references to
// itself are the one cycle allowed.
func TestRefGraph(t *testing.T) {
	cycle := setOf(t, map[string]string{
		"spec/a.json": schemaDoc(`{"type": "object", "additionalProperties": false, "properties": {"b": {"$ref": "spec/b.json"}}}`),
		"spec/b.json": schemaDoc(`{"type": "array", "items": {"$ref": "spec/a.json"}}`),
	})
	if got := codes(cycle.CheckSchemas()); !slices.Equal(got, []string{CodeRefCycle}) {
		t.Fatalf("cycle of two files: %v", got)
	}
	self := setOf(t, map[string]string{"spec/c.json": schemaDoc(`{"$defs": {"n": {"type": "array", "items": {"$ref": "spec/c.json#/$defs/n"}}}}`)})
	if got := codes(self.CheckSchemas()); !slices.Equal(got, []string{CodeRefCycle}) {
		t.Fatalf("a data schema referring to itself: %v", got)
	}
	for _, n := range []int{8, 9} {
		s := setOf(t, chain(n))
		got := codes(s.CheckSchemas())
		if want := n > 8; slices.Contains(got, CodeRefDepth) != want || len(got) > 1 {
			t.Fatalf("chain of %d references: %v", n, got)
		}
	}
}

// chain makes files f0 … fn where each refers to the next: n references.
func chain(n int) map[string]string {
	docs := map[string]string{}
	for i := 0; i < n; i++ {
		docs[fmt.Sprintf("spec/c/f%d.json", i)] = schemaDoc(fmt.Sprintf(`{"$ref": "spec/c/f%d.json"}`, i+1))
	}
	docs[fmt.Sprintf("spec/c/f%d.json", n)] = schemaDoc(`{"type": "integer"}`)
	return docs
}

// A chain of bare references is bounded while validating too, also where the graph check was
// not run.
func TestValidateBoundsBareRefs(t *testing.T) {
	s := setOf(t, chain(12))
	r := s.Validate("spec/x.json", decode(t, `1`), "spec/c/f0.json")
	if !slices.Contains(codes(r.Findings), CodeRefDepth) {
		t.Fatalf("12 bare references followed while validating: %v", codes(r.Findings))
	}
	loop := setOf(t, map[string]string{"spec/l.json": schemaDoc(`{"$ref": "spec/l.json"}`)})
	if r := loop.Validate("spec/x.json", decode(t, `1`), "spec/l.json"); !strings.Contains(joined(r.Findings), CodeRefDepth) {
		t.Fatalf("a reference to itself was followed without end: %v", codes(r.Findings))
	}
}

// The vector meta-schema may refer to the schema meta-schema's free values (both are in the
// x-any scope), and a file of $defs only has no root schema to check; a data schema that refers
// to a data schema that refers into the scope is refused at the reference that crosses into it.
func TestFreeValueScopeThroughRefs(t *testing.T) {
	ok := setOf(t, map[string]string{TypesPath: typesDoc, VectorMetaPath: schemaDoc(`{"type": "object", "additionalProperties": false,
	  "properties": {"$schema": {"type": "string"}, "s": {"$ref": "spec/meta/schema.schema.json#/$defs/schema"}}}`)})
	if fs := ok.CheckSchemas(); len(fs) != 0 {
		t.Fatalf("the vector meta-schema refers to the schema meta-schema:\n%s", joined(fs))
	}
	two := setOf(t, map[string]string{
		"spec/a.json": schemaDoc(`{"type": "array", "items": {"$ref": "spec/b.json"}}`),
		"spec/b.json": schemaDoc(`{"$ref": "spec/meta/schema.schema.json#/$defs/schema"}`),
	})
	fs := two.CheckSchemas()
	var at []string
	for _, f := range fs {
		if f.Code == CodeXAnyScope {
			at = append(at, f.File+f.Pointer)
		}
	}
	if !slices.Equal(at, []string{"spec/b.json/$ref"}) {
		t.Fatalf("x_any_scope at %v, want the crossing reference only:\n%s", at, joined(fs))
	}
}

// The validator fails closed where the subset rules found a free value: a schema without type
// accepts nothing, an array schema without items accepts no item, and a free value reached from
// a meta-schema outside the x-any scope is refused.
func TestValidatorFailsClosed(t *testing.T) {
	s := setOf(t, map[string]string{
		"spec/a.json": schemaDoc(`{"type": "object", "additionalProperties": false, "properties": {"a": {}, "b": {"description": "d"}}}`),
		"spec/l.json": schemaDoc(`{"type": "array"}`),
		"spec/r.json": schemaDoc(`{"$ref": "spec/meta/schema.schema.json#/$defs/schema"}`),
	})
	for _, c := range []struct{ meta, value string }{
		{"spec/a.json", `{"a": {"x": [1, {"y": null}]}}`},
		{"spec/a.json", `{"b": "anything"}`},
		{"spec/l.json", `[{"a": 1}, "x", null]`},
		{"spec/r.json", `{"const": {"free": [1, {"nested": "anything"}]}, "default": ["x", {"y": null}]}`},
	} {
		if r := s.Validate("spec/x.json", decode(t, c.value), c.meta); !slices.Contains(codes(r.Findings), CodeType) {
			t.Errorf("%s accepted %s: %v", c.meta, c.value, codes(r.Findings))
		}
	}
	if r := s.Validate("spec/x.json", decode(t, `[]`), "spec/l.json"); len(r.Findings) != 0 {
		t.Errorf("an empty array refused: %s", joined(r.Findings))
	}
}
