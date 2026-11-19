package schema

import (
	"fmt"
	"slices"

	"nmb/tools/speccheck/specjson"
)

// refSiblings are the keywords allowed beside $ref: annotations and the member-level extensions,
// never a keyword that validates (one meaning per keyword: the target alone says what is valid).
func refSiblings() []string { return []string{"$ref", "description", "default", "x-alias", "x-secret"} }

// listForms checks required, x-order, x-sort-by and enum.
func (c *subsetChecker) listForms(sch *specjson.Value, ptr *specjson.Path) {
	props := sch.Get("properties")
	if req := sch.Get("required"); req != nil {
		seen := map[string]bool{}
		for i, r := range req.Items {
			if seen[r.Text()] || !props.Has(r.Text()) {
				c.add(CodeRequiredForm, ptr.Name("required").Index(i), fmt.Sprintf("required names %q twice or outside properties", r.Text()))
			}
			seen[r.Text()] = true
		}
	}
	if order := sch.Get("x-order"); order != nil {
		c.orderForm(order, props, ptr)
	}
	if by := sch.Get("x-sort-by"); by != nil {
		c.sortByForm(by.Text(), sch.Get("items"), ptr)
	}
	if e := sch.Get("enum"); e != nil {
		c.enumForm(e, ptr)
	}
}

// orderForm: x-order lists every member of properties once, and nothing else.
func (c *subsetChecker) orderForm(order, props *specjson.Value, ptr *specjson.Path) {
	seen := map[string]bool{}
	ok := props != nil && len(order.Items) == len(props.Members)
	for _, it := range order.Items {
		ok = ok && !seen[it.Text()] && props.Has(it.Text())
		seen[it.Text()] = true
	}
	if !ok {
		c.add(CodeOrderForm, ptr.Name("x-order"), "x-order lists every member of properties exactly once")
	}
}

// sortByForm: the member an array is sorted by is a required string or integer member of its
// items.
func (c *subsetChecker) sortByForm(member string, items *specjson.Value, ptr *specjson.Path) {
	items = c.set.follow(items)
	ms := c.set.follow(items.Get("properties").Get(member))
	required := false
	if req := items.Get("required"); req != nil {
		for _, r := range req.Items {
			required = required || r.Text() == member
		}
	}
	t := typeNames(ms)
	if member == "" || !required || len(t) != 1 || (t[0] != "string" && t[0] != "integer") {
		c.add(CodeSortByForm, ptr.Name("x-sort-by"), fmt.Sprintf("x-sort-by %q is not a required string or integer member of the items", member))
	}
}

// follow resolves bare references (at most ref_depth of them); nil when one does not resolve.
func (s *Set) follow(sch *specjson.Value) *specjson.Value {
	for i := 0; sch != nil && sch.Has("$ref") && i <= s.refDepth; i++ {
		n, err := s.resolve(sch.Get("$ref").Text())
		if err != nil {
			return nil
		}
		sch = n.sch
	}
	return sch
}

// enumForm: a non-empty list of different scalars; repeats are found through a set of keys, so
// the work grows with the list, not with its square.
func (c *subsetChecker) enumForm(e *specjson.Value, ptr *specjson.Path) {
	ok := e.Kind == specjson.Array && len(e.Items) > 0
	seen := make(map[string]bool, len(e.Items))
	for _, it := range e.Items {
		k := specjson.Key(it)
		ok = ok && it.Scalar() && !seen[k]
		seen[k] = true
	}
	if !ok {
		c.add(CodeEnumForm, ptr.Name("enum"), "enum is a non-empty list of different scalar values")
	}
}

// refForm: the three forms of schema_ref_form, a target that exists, and no validating keyword
// beside the reference.
func (c *subsetChecker) refForm(sch *specjson.Value, ptr *specjson.Path) {
	ref := sch.Get("$ref")
	if ref == nil {
		return
	}
	if ref.Kind != specjson.String {
		c.add(CodeRefForm, ptr.Name("$ref"), "$ref is a string")
		return
	}
	if _, err := c.set.resolve(ref.Str); err != nil {
		c.add(CodeRefForm, ptr.Name("$ref"), err.Error())
	}
	for _, m := range sch.Members {
		if !slices.Contains(refSiblings(), m.Name) {
			c.add(CodeRefForm, ptr.Names(m.Name), fmt.Sprintf("%s beside $ref: the target alone says what is valid", m.Name))
		}
	}
}

// formatPlace: x-format appears only in a $defs entry of spec/types.json, which has a type
// (named_type_form, O-F04-578); every other schema names a named type by $ref.
func (c *subsetChecker) formatPlace(sch *specjson.Value, ptr *specjson.Path, typesEntry bool) {
	f := sch.Get("x-format")
	if f == nil {
		return
	}
	switch {
	case !typesEntry:
		c.add(CodeNamedType, ptr.Name("x-format"), "x-format only in a $defs entry of spec/types.json; elsewhere a named type is a $ref to that entry")
	case !sch.Has("type"):
		c.add(CodeNamedType, ptr, "a named type is {type, x-format, bounds}")
	}
}

// xAny: x-any only in the meta-schemas vector and schema (F-04.md 1.4, O-F04-661), and alone
// (with a description at most).
func (c *subsetChecker) xAny(sch *specjson.Value, ptr *specjson.Path) {
	if !sch.Has("x-any") {
		return
	}
	if !freeAllowed(c.file) {
		c.add(CodeXAnyScope, ptr.Name("x-any"), "x-any is allowed only in spec/meta/vector.schema.json and spec/meta/schema.schema.json")
	}
	if !isTrue(sch.Get("x-any")) {
		c.add(CodeKeywordPlace, ptr.Name("x-any"), "x-any is true when present")
	}
	for _, m := range sch.Members {
		if m.Name != "x-any" && m.Name != "description" {
			c.add(CodeKeywordPlace, ptr.Names(m.Name), "a free value (x-any) takes no other keyword")
		}
	}
}
