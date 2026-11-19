package main

import (
	"slices"
	"strings"

	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/speclimits"
	"nmb/tools/speccheck/spectree"
)

// checkInfo is one named check of speccheck: built here, or hosted by name for the package that
// builds it (brief F-07 4.6, 4.15.2), so the list stays open and a check that does not run is
// printed, never passed.
type checkInfo struct {
	name    string
	builtBy string // "" when built here
}

// checkList is every check, in the order they are printed.
func checkList() []checkInfo {
	return []checkInfo{
		{name: "schema"}, {name: "top_level_object"}, {name: "schema_ref_form"}, {name: "named_type_form"},
		{name: "refs"}, {name: "ids"}, {name: "kinds"}, {name: "shared"}, {name: "nolocalcopies"}, {name: "modules"},
		{name: "ops", builtBy: "F-07b"}, {name: "fuzz", builtBy: "F-07d"}, {name: "features", builtBy: "F-07e"},
		{name: "parity", builtBy: "F-07e"}, {name: "routes_by_input_form", builtBy: "F-07f"},
		{name: "routes_answers_form", builtBy: "F-07f"}, {name: "routes_params_match", builtBy: "F-07f"},
		{name: "routes_body_limit", builtBy: "F-07f"}, {name: "routes_python_refs", builtBy: "F-07f"},
		{name: "api_input_bounded", builtBy: "F-07f"}, {name: "input_default", builtBy: "F-07f"},
	}
}

// checkOf returns the check a finding code belongs to.
func checkOf(code string) string {
	switch {
	case code == spectree.CodeTopLevel:
		return "top_level_object"
	case code == schema.CodeRefForm || code == schema.CodeRefCycle || code == schema.CodeRefDepth:
		return "schema_ref_form"
	case code == schema.CodeNamedType:
		return "named_type_form"
	case code == schema.CodeRefUnresolved:
		return "refs"
	case code == codeIDUnknown:
		return "ids"
	case code == codeNoLocalCopy:
		return "nolocalcopies"
	}
	for _, prefix := range []string{"kinds", "shared", "modules"} {
		if strings.HasPrefix(code, prefix+"_") {
			return prefix
		}
	}
	return "schema"
}

// group is a function that produces the findings of one or more checks.
type group struct {
	checks []string
	run    func(*run) []schema.Finding
}

func groups() []group {
	return []group{
		{checks: []string{"schema", "top_level_object", "schema_ref_form", "named_type_form", "refs"}, run: fileFindings},
		{checks: []string{"ids"}, run: idFindings},
		{checks: []string{"kinds"}, run: kindFindings},
		{checks: []string{"shared"}, run: sharedFindings},
		{checks: []string{"nolocalcopies"}, run: noLocalCopyFindings},
		{checks: []string{"modules"}, run: moduleFindings},
	}
}

// run is one speccheck run over one tree.
type run struct {
	tree    *spectree.Tree
	reg     *registries
	set     *schema.Set
	notes   []string
	results map[string]schema.Result
}

func newRun(t *spectree.Tree) *run {
	reg := newRegistries(t)
	return &run{tree: t, reg: reg, set: schema.NewSet(t.Schemas(), reg, speclimits.RefDepth), results: map[string]schema.Result{}}
}

// validate checks a spec file against its meta-schema once per run (the schema check and
// nolocalcopies both need the result).
func (r *run) validate(f *spectree.File) schema.Result {
	res, ok := r.results[f.Path]
	if !ok {
		res = r.set.Validate(f.Path, f.Value, f.Meta)
		r.results[f.Path] = res
	}
	return res
}

// findings runs the groups that produce a selected check and keeps the findings of the selected
// checks, sorted, each once, within the bounds of schema.Collector (per file and per tree).
func (r *run) findings(selected []string) []schema.Finding {
	keep := schema.NewCollector()
	for _, g := range groups() {
		if !slices.ContainsFunc(g.checks, func(c string) bool { return slices.Contains(selected, c) }) {
			continue
		}
		for _, f := range g.run(r) {
			if slices.Contains(selected, checkOf(f.Code)) {
				keep.Add(f)
			}
		}
	}
	out := keep.Findings()
	schema.SortFindings(out)
	return slices.CompactFunc(out, func(a, b schema.Finding) bool { return a == b })
}

// fileFindings: the loader's refusals, the subset rules on every schema document, and every
// spec file against its meta-schema (with the cross-references of x-ref-kind).
func fileFindings(r *run) []schema.Finding {
	out := append([]schema.Finding(nil), r.tree.Findings...)
	out = append(out, r.set.CheckSchemas()...)
	for _, f := range r.tree.Spec() {
		if f.Meta == "" {
			continue
		}
		if r.set.Doc(f.Meta) == nil {
			out = append(out, schema.Finding{Code: spectree.CodeNoMeta, File: f.Path, Pointer: "/$schema",
				Msg: f.Meta + " is not a schema file of the tree (a file without a meta-schema, F-04.md 1.5)"})
			continue
		}
		out = append(out, r.validate(f).Findings...)
	}
	if r.set.TypesAbsent {
		r.notes = append(r.notes, "spec/types.json is absent: named types of x-keys are checked by their code grammar only")
	}
	return out
}

// eachString walks every string of a value (member names included) with its JSON pointer, which
// is built one step at a time and written only when a finding needs it (review round 2, N1).
func eachString(v *specjson.Value, ptr *specjson.Path, fn func(s string, ptr *specjson.Path)) {
	switch v.Kind {
	case specjson.String:
		fn(v.Str, ptr)
	case specjson.Array:
		for i, it := range v.Items {
			eachString(it, ptr.Index(i), fn)
		}
	case specjson.Object:
		for _, m := range v.Members {
			p := ptr.Name(m.Name)
			fn(m.Name, p)
			eachString(m.Value, p, fn)
		}
	}
}
