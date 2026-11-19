package schema

import (
	"fmt"
	"sort"
	"strings"

	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/specjson"
)

// refTarget is a parsed $ref: a schema file and, optionally, one entry of its top-level $defs.
type refTarget struct {
	file, def string
}

func (t refTarget) id() string {
	if t.def == "" {
		return t.file
	}
	return t.file + "#/$defs/" + t.def
}

// parseRef reads the three forms of schema_ref_form: spec/types.json#/$defs/<name>,
// <schema file>#/$defs/<name> and <schema file>, every file a path from the repository root
// under spec/ (brief F-07 4.15.2; F-04e 5.1: "only into spec/types.json#/$defs/ and between
// schema files of spec/"). No deeper JSON pointer is allowed.
func parseRef(s string) (refTarget, error) {
	file, frag, hasFrag := strings.Cut(s, "#")
	if specfs.CheckPath(file) != nil || !strings.HasPrefix(file, "spec/") || !strings.HasSuffix(file, ".json") {
		return refTarget{}, fmt.Errorf("$ref %q does not name a .json file under spec/ by its repository path", s)
	}
	if !hasFrag {
		return refTarget{file: file}, nil
	}
	name, ok := strings.CutPrefix(frag, "/$defs/")
	if !ok || !isMemberName(name) {
		return refTarget{}, fmt.Errorf("$ref %q: the fragment must be /$defs/<name> and nothing deeper", s)
	}
	return refTarget{file: file, def: name}, nil
}

// resolve finds the schema a $ref names.
func (s *Set) resolve(ref string) (node, error) {
	t, err := parseRef(ref)
	if err != nil {
		return node{}, err
	}
	doc := s.docs[t.file]
	if doc == nil {
		return node{}, fmt.Errorf("$ref %q: %s is not a schema file of the tree", ref, t.file)
	}
	if t.def == "" {
		if s.defsOnly(t.file) {
			return node{}, fmt.Errorf("$ref %q: %s holds only $defs entries; a $ref names one of them", ref, t.file)
		}
		return node{file: t.file, sch: s.rootOf(t.file)}, nil
	}
	entry := doc.Get("$defs").Get(t.def)
	if entry == nil {
		return node{}, fmt.Errorf("$ref %q: %s has no $defs entry %q", ref, t.file, t.def)
	}
	return node{file: t.file, sch: entry}, nil
}

// edge is one reference of the graph, with the place it is written.
type edge struct {
	to      string
	file    string
	pointer string
}

// graph is the reference graph over every schema document: one node per file (its root schema)
// and per top-level $defs entry, the references of each, and the nodes that hold a free value
// (x-any) themselves.
type graph struct {
	edges map[string][]edge
	ids   []string
	free  map[string]bool
}

// refGraph builds the graph with every reference that resolves.
func (s *Set) refGraph() graph {
	g := graph{edges: map[string][]edge{}, free: map[string]bool{}}
	addNode := func(id, file string, sch *specjson.Value, ptr *specjson.Path) {
		g.ids = append(g.ids, id)
		g.edges[id] = s.edgesOf(file, sch, ptr)
		g.free[id] = holdsFree(sch)
	}
	for _, p := range s.Paths() {
		doc := s.docs[p]
		addNode(p, p, s.rootOf(p), nil)
		defs := doc.Get("$defs")
		if defs == nil || defs.Kind != specjson.Object {
			continue
		}
		for _, m := range defs.Members {
			addNode(refTarget{file: p, def: m.Name}.id(), p, m.Value, (*specjson.Path)(nil).Names("$defs", m.Name))
		}
	}
	return g
}

// holdsFree reports whether a schema or one nested in it is a free value (x-any).
func holdsFree(sch *specjson.Value) bool {
	free := false
	walkSchemas(sch, nil, func(v *specjson.Value, _ *specjson.Path) { free = free || v.Has("x-any") })
	return free
}

// edgesOf collects the references of one schema, nested schemas included.
func (s *Set) edgesOf(file string, sch *specjson.Value, ptr *specjson.Path) []edge {
	var out []edge
	walkSchemas(sch, ptr, func(v *specjson.Value, p *specjson.Path) {
		ref := v.Get("$ref")
		if ref == nil || ref.Kind != specjson.String {
			return
		}
		t, err := parseRef(ref.Str)
		if err != nil {
			return
		}
		if _, ok := s.resolve(ref.Str); ok == nil {
			out = append(out, edge{to: t.id(), file: file, pointer: p.Name("$ref").String()})
		}
	})
	return out
}

// walkSchemas calls fn for sch and every schema nested in it (properties, additionalProperties,
// items), never following a reference and never entering $defs.
func walkSchemas(sch *specjson.Value, ptr *specjson.Path, fn func(*specjson.Value, *specjson.Path)) {
	if sch == nil || sch.Kind != specjson.Object {
		return
	}
	fn(sch, ptr)
	if props := sch.Get("properties"); props != nil && props.Kind == specjson.Object {
		for _, m := range props.Members {
			walkSchemas(m.Value, ptr.Names("properties", m.Name), fn)
		}
	}
	walkSchemas(sch.Get("additionalProperties"), ptr.Name("additionalProperties"), fn)
	walkSchemas(sch.Get("items"), ptr.Name("items"), fn)
}

// CheckRefGraph refuses a cycle of references and a chain longer than ref_depth (O-F04-703;
// vectors meta/ref-cycle and meta/ref-depth), and a reference that brings a free value into a
// schema outside the x-any scope. A chain's length is its number of references.
func (s *Set) CheckRefGraph() []Finding {
	g := s.refGraph()
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	longest := map[string]int{}
	var out []Finding
	var visit func(id string)
	visit = func(id string) {
		color[id] = grey
		best := 0
		for _, e := range g.edges[id] {
			if metaSelfRef(e) {
				continue
			}
			switch color[e.to] {
			case grey:
				out = append(out, Finding{Code: CodeRefCycle, File: e.file, Pointer: e.pointer, Msg: fmt.Sprintf("reference to %s closes a cycle", e.to)})
				continue
			case white:
				visit(e.to)
			}
			best = max(best, longest[e.to]+1)
		}
		color[id] = black
		longest[id] = best
	}
	for _, id := range g.ids {
		if color[id] == white {
			visit(id)
		}
	}
	out = append(out, s.depthFindings(g.ids, longest)...)
	return append(out, freeRefFindings(g)...)
}

// metaSelfRef: a reference of the schema meta-schema to itself, the one cycle the graph allows.
// The meta-schema describes the subset, whose schemas nest, and cannot be written without them
// (see docs/briefs/F-07a-notes.md); every other cycle is refused.
func metaSelfRef(e edge) bool { return e.file == MetaSchemaPath && fileOf(e.to) == MetaSchemaPath }

// freeRefFindings: a schema outside the two files where x-any is allowed may not reach a free
// value through references either (x_any_scope, F-04.md 1.4): a $ref from a data schema into
// the schema meta-schema's $defs would bring its free const, default and enum items along. The
// nodes that reach a free value are found backwards from the free nodes, and a finding stands at
// each reference that crosses into the x-any scope towards one.
func freeRefFindings(g graph) []Finding {
	back := map[string][]string{}
	for _, id := range g.ids {
		for _, e := range g.edges[id] {
			back[e.to] = append(back[e.to], id)
		}
	}
	reaches := map[string]bool{}
	var queue []string
	for _, id := range g.ids {
		if g.free[id] {
			reaches[id] = true
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, from := range back[id] {
			if !reaches[from] {
				reaches[from] = true
				queue = append(queue, from)
			}
		}
	}
	var out []Finding
	for _, id := range g.ids {
		for _, e := range g.edges[id] {
			if !freeAllowed(e.file) && freeAllowed(fileOf(e.to)) && reaches[e.to] {
				out = append(out, Finding{Code: CodeXAnyScope, File: e.file, Pointer: e.pointer,
					Msg: fmt.Sprintf("the reference to %s reaches a free value (x-any), which is allowed only in %s and %s", e.to, VectorMetaPath, MetaSchemaPath)})
			}
		}
	}
	return out
}

func fileOf(id string) string {
	file, _, _ := strings.Cut(id, "#")
	return file
}

func (s *Set) depthFindings(ids []string, longest map[string]int) []Finding {
	var out []Finding
	sort.Strings(ids)
	for _, id := range ids {
		if longest[id] <= s.refDepth {
			continue
		}
		file, def, _ := strings.Cut(id, "#")
		out = append(out, Finding{Code: CodeRefDepth, File: file, Pointer: def,
			Msg: fmt.Sprintf("a chain of %d references starts here; the limit is %d (ref_depth)", longest[id], s.refDepth)})
	}
	return out
}
