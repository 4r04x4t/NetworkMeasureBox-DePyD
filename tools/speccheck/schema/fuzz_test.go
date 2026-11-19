package schema

import (
	"bytes"
	"testing"

	"nmb/tools/speccheck/specjson"
)

// FuzzSchema: any schema document and any value give findings, never a panic or an endless
// walk: the subset rules, the reference graph, the document against the schema meta-schema and
// the value against the document. The canonical layout with the document's hints (x-order,
// x-sort-by: specfmt's path) either refuses the value or writes it so that it reads back and
// lays out to the same bytes again (specfmt is idempotent).
func FuzzSchema(f *testing.F) {
	f.Add([]byte(`{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": {"$ref": "spec/x.json"}, "x-keys": "member_name", "x-maxMembers": 3}`), []byte(`{"a": {"b": {}}}`))
	f.Add([]byte(`{"$schema": "meta/schema.schema.json", "$defs": {"a": {"$ref": "spec/x.json#/$defs/b"}, "b": {"$ref": "spec/x.json#/$defs/a"}}, "$ref": "spec/x.json#/$defs/a"}`), []byte(`1`))
	f.Add([]byte(`{"$schema": "meta/schema.schema.json", "type": "array", "x-sort-by": "id", "uniqueItems": true, "items": {"$ref": "spec/x.json"}}`), []byte(`[[1], [1]]`))
	f.Add([]byte(`{"$schema": "meta/schema.schema.json", "type": ["string", "null"], "enum": ["a", null], "x-ref-kind": "route", "x-format": "member_name"}`), []byte(`"a"`))
	f.Add([]byte(`{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false, "x-order": ["b", "a"],
	  "properties": {"b": {"type": "integer"}, "a": {"type": "array", "x-sort-by": "id", "items": {"type": "object",
	  "additionalProperties": false, "required": ["id"], "properties": {"id": {"type": "string"}}}}}}`), []byte(`{"a": [{"id": "z"}, {"id": "y"}], "b": 1}`))
	metas := realMetas(f)
	lim := specjson.Limits{MaxBytes: 1 << 14, MaxDepth: 16}
	f.Fuzz(func(t *testing.T, doc, value []byte) {
		d, err := specjson.Decode(doc, lim)
		if err != nil {
			return
		}
		v, err := specjson.Decode(value, lim)
		if err != nil {
			return
		}
		docs := map[string]*specjson.Value{"spec/x.json": d}
		for p, m := range metas {
			docs[p] = m
		}
		s := NewSet(docs, fakeResolver{"route": {"a"}}, 8)
		_ = s.CheckSchemas()
		_ = s.Validate("spec/x.json", d, MetaSchemaPath)
		r := s.Validate("spec/v.json", v, "spec/x.json")
		out, err := specjson.Canonical(v, r.Hints)
		if err != nil {
			return
		}
		back, err := specjson.Decode(out, specjson.Limits{MaxBytes: 1 << 20, MaxDepth: lim.MaxDepth})
		if err != nil {
			t.Fatalf("canonical layout with hints does not read back (%v):\n%s", err, out)
		}
		again, err := specjson.Canonical(back, s.Validate("spec/v.json", back, "spec/x.json").Hints)
		if err != nil || !bytes.Equal(out, again) {
			t.Fatalf("canonical layout with hints not stable (%v):\n%s\n%s", err, out, again)
		}
	})
}
