package schema

import (
	"fmt"
	"strconv"

	"nmb/tools/speccheck/specjson"
)

// Result is what one validation gives: the findings and the layout hints (x-order, x-sort-by)
// that the canonical writer needs.
type Result struct {
	Findings []Finding
	Hints    specjson.Hints
	// Refs holds the registry each string was checked against (x-ref-kind) and each map's key
	// rule (x-keys), so nolocalcopies can tell a reference to a code list from a copy of it.
	Refs map[*specjson.Value]string
}

// Validate checks the decoded file at path against the schema document at metaPath (a
// repository path such as spec/meta/kinds.schema.json). Unknown members are refused unless the
// schema is a map form: an object schema without additionalProperties is read as closed (fail
// closed); the schema check reports the missing keyword.
func (s *Set) Validate(path string, v *specjson.Value, metaPath string) Result {
	w := &walker{set: s, out: NewCollector(), file: path, hints: specjson.Hints{}, refs: map[*specjson.Value]string{}, freeOK: freeAllowed(metaPath)}
	doc := s.docs[metaPath]
	if doc == nil {
		w.add(CodeRefForm, nil, fmt.Sprintf("meta-schema %s is not a schema file of the tree", metaPath))
	} else {
		w.check(v, node{file: metaPath, sch: s.rootOf(metaPath)}, nil, 0)
	}
	return Result{Findings: w.out.Findings(), Hints: w.hints, Refs: w.refs}
}

type walker struct {
	set  *Set
	file string
	out  *Collector
	// code, when set, replaces the code of every finding added (a map key checked as a value).
	code  string
	hints specjson.Hints
	refs  map[*specjson.Value]string
	// freeOK: the file is checked against a meta-schema where x-any may stand; a free value
	// reached from any other meta-schema, through references too, is refused (fail closed).
	freeOK bool
}

// add keeps a finding within the bounds of the Collector; the pointer is written only for a
// finding that is kept (review round 2, N1).
func (w *walker) add(code string, ptr *specjson.Path, msg string) {
	if w.code != "" {
		code = w.code
	}
	if w.out.Full(code, w.file) {
		w.out.Add(Finding{Code: code, File: w.file})
		return
	}
	w.out.Add(Finding{Code: code, File: w.file, Pointer: ptr.String(), Msg: msg})
}

func (w *walker) addSchema(n node, code, msg string) {
	w.out.Add(Finding{Code: code, File: n.file, Msg: msg})
}

// check validates v against one schema; hops counts the bare references followed since the
// last value step.
func (w *walker) check(v *specjson.Value, n node, ptr *specjson.Path, hops int) {
	sch := n.sch
	if v == nil || sch == nil || sch.Kind != specjson.Object {
		return
	}
	if ref := sch.Get("$ref"); ref != nil {
		w.follow(v, n, ref, ptr, hops)
		return
	}
	if isTrue(sch.Get("x-any")) {
		if !w.freeOK {
			w.add(CodeType, ptr, fmt.Sprintf("a free value (x-any of %s) where the meta-schema allows none (x_any_scope)", n.file))
		}
		return
	}
	if !w.checkType(v, sch, ptr) {
		return
	}
	w.checkEnumConst(v, sch, ptr)
	switch v.Kind {
	case specjson.Number:
		w.checkNumber(v, sch, ptr)
	case specjson.String:
		w.checkString(v, sch, ptr)
	case specjson.Array:
		w.checkArray(v, n, ptr)
	case specjson.Object:
		w.checkObject(v, n, ptr)
	}
}

func (w *walker) follow(v *specjson.Value, n node, ref *specjson.Value, ptr *specjson.Path, hops int) {
	if hops >= w.set.refDepth {
		w.addSchema(n, CodeRefDepth, fmt.Sprintf("more than %d references in a row", w.set.refDepth))
		return
	}
	target, err := w.set.resolve(ref.Text())
	if err != nil {
		w.addSchema(n, CodeRefForm, err.Error())
		return
	}
	w.check(v, target, ptr, hops+1)
}

func isTrue(v *specjson.Value) bool { return v != nil && v.Kind == specjson.Bool && v.Bool }

// typeNames returns the type names of a schema's type keyword, or nil when it has none.
func typeNames(sch *specjson.Value) []string {
	t := sch.Get("type")
	switch {
	case t == nil:
		return nil
	case t.Kind == specjson.String:
		return []string{t.Str}
	}
	var out []string
	for _, it := range t.Items {
		out = append(out, it.Text())
	}
	return out
}

func kindMatches(v *specjson.Value, name string) bool {
	switch name {
	case "integer":
		return v.Kind == specjson.Number && v.IsInt
	case "number":
		return v.Kind == specjson.Number
	}
	return v.Kind.String() == name
}

func (w *walker) checkType(v *specjson.Value, sch *specjson.Value, ptr *specjson.Path) bool {
	names := typeNames(sch)
	if names == nil {
		w.add(CodeType, ptr, "the schema names no type, so it accepts nothing (schema_type)")
		return false
	}
	for _, name := range names {
		if kindMatches(v, name) {
			return true
		}
	}
	w.add(CodeType, ptr, fmt.Sprintf("a %s where the schema wants %v", describe(v), names))
	return false
}

func describe(v *specjson.Value) string {
	if v.Kind == specjson.Number && !v.IsInt {
		return "number with a fraction or exponent"
	}
	return v.Kind.String()
}

func (w *walker) checkEnumConst(v *specjson.Value, sch *specjson.Value, ptr *specjson.Path) {
	if c := sch.Get("const"); c != nil && !specjson.Equal(v, c) {
		w.add(CodeConst, ptr, "value differs from the schema's const")
	}
	e := sch.Get("enum")
	if e == nil {
		return
	}
	if !w.set.enumSet(e)[specjson.Key(v)] {
		w.add(CodeEnum, ptr, fmt.Sprintf("value %s is not one of the schema's enum", short(v)))
	}
}

func short(v *specjson.Value) string {
	if v.Kind == specjson.String {
		s := v.Str
		if len(s) > 60 {
			s = s[:60] + "..."
		}
		return strconv.Quote(s)
	}
	if v.Scalar() {
		b, _ := specjson.Canonical(v, nil)
		return string(b[:len(b)-1])
	}
	return v.Kind.String()
}

func (w *walker) checkNumber(v *specjson.Value, sch *specjson.Value, ptr *specjson.Path) {
	if m := sch.Get("minimum"); m != nil && m.Kind == specjson.Number {
		if c, _ := specjson.CompareKeys(v, m); c < 0 {
			w.add(CodeMinimum, ptr, fmt.Sprintf("%s is below the minimum %s", v.Str, m.Str))
		}
	}
	if m := sch.Get("maximum"); m != nil && m.Kind == specjson.Number {
		if c, _ := specjson.CompareKeys(v, m); c > 0 {
			w.add(CodeMaximum, ptr, fmt.Sprintf("%s is above the maximum %s", v.Str, m.Str))
		}
	}
}

func (w *walker) checkString(v *specjson.Value, sch *specjson.Value, ptr *specjson.Path) {
	if m := sch.Get("x-maxBytes"); m != nil && m.IsInt && int64(len(v.Str)) > m.Int {
		w.add(CodeMaxBytes, ptr, fmt.Sprintf("%d bytes, the limit is %d", len(v.Str), m.Int))
	}
	if f := sch.Get("x-format"); f != nil {
		w.checkFormat(v.Str, f.Text(), ptr, CodeFormat)
	}
	if r := sch.Get("x-ref-kind"); r != nil {
		w.refs[v] = r.Text()
		w.checkRef(v.Str, r.Text(), ptr)
	}
}

// checkFormat checks s against the code grammar of a named type; code is the finding's code.
func (w *walker) checkFormat(s, name string, ptr *specjson.Path, code string) {
	f := formats()[name]
	if f == nil {
		w.add(CodeFormat, ptr, fmt.Sprintf("named type %q has no implementation in speccheck", name))
		return
	}
	if !f(s) {
		w.add(code, ptr, fmt.Sprintf("%s is not a %s", strconv.Quote(s), name))
	}
}

func (w *walker) checkRef(s, registry string, ptr *specjson.Path) {
	known, has, err := w.set.resolver.Lookup(registry, s)
	switch {
	case err != nil:
		w.add(CodeRefUnresolved, ptr, fmt.Sprintf("registry %s cannot be read: %v", registry, err))
	case !known:
		w.add(CodeRefUnresolved, ptr, fmt.Sprintf("x-ref-kind names the unknown registry %q", registry))
	case !has:
		w.add(CodeRefUnresolved, ptr, fmt.Sprintf("%s is not in the registry %s", strconv.Quote(s), registry))
	}
}

// enumSet returns the keys of an enum's items, built once per enum.
func (s *Set) enumSet(e *specjson.Value) map[string]bool {
	set, ok := s.enums[e]
	if !ok {
		set = make(map[string]bool, len(e.Items))
		for _, it := range e.Items {
			set[specjson.Key(it)] = true
		}
		s.enums[e] = set
	}
	return set
}
