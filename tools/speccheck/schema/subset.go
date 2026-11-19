package schema

import (
	"fmt"
	"slices"

	"nmb/tools/speccheck/specjson"
)

// Keyword classes: the JSON type a keyword applies to ("" for every type).
const (
	classAny    = ""
	classObject = "object"
	classArray  = "array"
	classString = "string"
	classNumber = "number"
)

// keywordClass returns the class of a keyword of the subset (F-04.md 1.4, F-04e 5.1, with
// x-order, x-sort-by and x-ref-kind); ok is false for every other keyword (pattern, oneOf,
// anyOf, allOf, if, patternProperties, format, ...), which this validator does not implement and
// so refuses. spec/meta/schema.schema.json lists the same keywords (TestMetaSchemaListsTheSubset).
func keywordClass(name string) (string, bool) {
	switch name {
	case "type", "enum", "const", "default", "description", "$ref", "x-any", "x-alias", "x-secret":
		return classAny, true
	case "properties", "required", "additionalProperties", "x-keys", "x-maxMembers", "x-order":
		return classObject, true
	case "items", "minItems", "maxItems", "uniqueItems", "x-sort-by", "x-csv":
		return classArray, true
	case "x-maxBytes", "x-format", "x-ref-kind", "x-existing":
		return classString, true
	case "minimum", "maximum":
		return classNumber, true
	}
	return "", false
}

// The JSON type names of the subset's type keyword (F-04e 5.1).
func typeNameList() []string {
	return []string{"object", "array", "string", "integer", "number", "boolean", "null"}
}

// CheckSchemas runs the rules the meta-schema cannot state on every schema document, then the
// reference graph (schema_ref_cycle, schema_ref_depth).
func (s *Set) CheckSchemas() []Finding {
	var out []Finding
	for _, p := range s.Paths() {
		c := &subsetChecker{set: s, file: p, out: NewCollector()}
		doc := s.docs[p]
		if defs := doc.Get("$defs"); defs != nil && defs.Kind == specjson.Object {
			for _, m := range defs.Members {
				c.schema(m.Value, (*specjson.Path)(nil).Names("$defs", m.Name), p == TypesPath)
			}
		}
		if !s.defsOnly(p) {
			c.schema(s.rootOf(p), nil, false)
		}
		out = append(out, c.out.Findings()...)
	}
	return append(out, s.CheckRefGraph()...)
}

type subsetChecker struct {
	set  *Set
	file string
	out  *Collector
}

func (c *subsetChecker) add(code string, ptr *specjson.Path, msg string) {
	if c.out.Full(code, c.file) {
		c.out.Add(Finding{Code: code, File: c.file})
		return
	}
	c.out.Add(Finding{Code: code, File: c.file, Pointer: ptr.String(), Msg: msg})
}

// schema checks one schema and the schemas nested in it; typesEntry marks a direct $defs entry of
// spec/types.json, the one place of x-format (named_type_form).
func (c *subsetChecker) schema(sch *specjson.Value, ptr *specjson.Path, typesEntry bool) {
	if sch.Kind != specjson.Object {
		c.add(CodeKeyword, ptr, "a schema is an object")
		return
	}
	for _, m := range sch.Members {
		if m.Name == "$defs" || m.Name == "$schema" {
			c.add(CodeDefsPlace, ptr.Names(m.Name), m.Name+" is a member of a schema file's top level only")
		} else if _, ok := keywordClass(m.Name); !ok {
			c.add(CodeKeyword, ptr.Names(m.Name), fmt.Sprintf("keyword %q is outside the restricted subset", m.Name))
		}
	}
	c.typeForm(sch, ptr)
	c.places(sch, ptr)
	c.objectForm(sch, ptr)
	c.arrayForm(sch, ptr)
	c.listForms(sch, ptr)
	c.refForm(sch, ptr)
	c.formatPlace(sch, ptr, typesEntry)
	c.xAny(sch, ptr)
	if props := sch.Get("properties"); props != nil && props.Kind == specjson.Object {
		for _, m := range props.Members {
			c.schema(m.Value, ptr.Names("properties", m.Name), false)
		}
	}
	if ap := sch.Get("additionalProperties"); ap != nil && ap.Kind == specjson.Object {
		c.schema(ap, ptr.Name("additionalProperties"), false)
	}
	if items := sch.Get("items"); items != nil {
		c.schema(items, ptr.Name("items"), false)
	}
}

// typeForm: one of the seven names, or a list of two where one is null (F-04e 5.1). A schema
// without type is a $ref or a free value (x-any, allowed in two files only): an empty or
// annotation-only schema would accept any value, a free value outside the x-any scope.
func (c *subsetChecker) typeForm(sch *specjson.Value, ptr *specjson.Path) {
	t := sch.Get("type")
	if t == nil {
		if !sch.Has("$ref") && !sch.Has("x-any") {
			c.add(CodeTypeForm, ptr, "a schema names its type, or is a $ref, or is x-any where a free value is allowed; without one it accepts any value")
		}
		return
	}
	names := typeNameList()
	ok := t.Kind == specjson.String && slices.Contains(names, t.Str)
	if t.Kind == specjson.Array && len(t.Items) == 2 {
		a, b := t.Items[0].Text(), t.Items[1].Text()
		ok = slices.Contains(names, a) && slices.Contains(names, b) && a != b && (a == "null") != (b == "null")
	}
	if !ok {
		c.add(CodeTypeForm, ptr.Name("type"), "type is one name, or a list of two names where one is null")
	}
}

// places: a keyword of one JSON type needs a type keyword that names that type.
func (c *subsetChecker) places(sch *specjson.Value, ptr *specjson.Path) {
	names := typeNames(sch)
	for _, m := range sch.Members {
		class, ok := keywordClass(m.Name)
		if !ok || class == classAny {
			continue
		}
		if !typeAllows(names, class) {
			c.add(CodeKeywordPlace, ptr.Names(m.Name), fmt.Sprintf("%s applies to %s values; the schema's type is %v", m.Name, class, names))
		}
	}
}

func typeAllows(names []string, class string) bool {
	for _, n := range names {
		if n == class || (class == classNumber && n == "integer") {
			return true
		}
	}
	return false
}

// objectForm: an object schema is closed (additionalProperties: false) or a map form
// (additionalProperties: <schema> with x-keys and x-maxMembers 1..65536, no properties beside it).
func (c *subsetChecker) objectForm(sch *specjson.Value, ptr *specjson.Path) {
	ap := sch.Get("additionalProperties")
	isMap := ap != nil && ap.Kind == specjson.Object
	closed := ap != nil && ap.Kind == specjson.Bool && !ap.Bool
	if typeAllows(typeNames(sch), classObject) && !closed && !isMap {
		c.add(CodeObjectForm, ptr, "an object schema has additionalProperties: false, or is a map form")
	}
	if isMap {
		c.mapForm(sch, ptr)
		return
	}
	if sch.Has("x-keys") || sch.Has("x-maxMembers") {
		c.add(CodeMapForm, ptr, "x-keys and x-maxMembers belong to the map form (additionalProperties: <schema>)")
	}
}

// arrayForm: an array schema says what its items are; without items any item, objects
// included, would pass unchecked.
func (c *subsetChecker) arrayForm(sch *specjson.Value, ptr *specjson.Path) {
	if typeAllows(typeNames(sch), classArray) && !sch.Has("items") {
		c.add(CodeArrayForm, ptr, "an array schema has items, the schema of every item")
	}
}

func (c *subsetChecker) mapForm(sch *specjson.Value, ptr *specjson.Path) {
	if sch.Get("x-keys").Text() == "" {
		c.add(CodeMapForm, ptr, "a map form needs x-keys")
	}
	if m := sch.Get("x-maxMembers"); m == nil || !m.IsInt || m.Int < 1 || m.Int > 65536 {
		c.add(CodeMapForm, ptr, "a map form needs x-maxMembers from 1 to 65,536")
	}
	for _, k := range []string{"properties", "required", "x-order"} {
		if sch.Has(k) {
			c.add(CodeMapForm, ptr.Names(k), k+" is not allowed beside a map form")
		}
	}
}
