package schema

import (
	"fmt"
	"strconv"

	"nmb/tools/speccheck/specjson"
)

func (w *walker) checkArray(v *specjson.Value, n node, ptr *specjson.Path) {
	sch := n.sch
	if m := sch.Get("minItems"); m != nil && m.IsInt && int64(len(v.Items)) < m.Int {
		w.add(CodeMinItems, ptr, fmt.Sprintf("%d items, at least %d", len(v.Items), m.Int))
	}
	if m := sch.Get("maxItems"); m != nil && m.IsInt && int64(len(v.Items)) > m.Int {
		w.add(CodeMaxItems, ptr, fmt.Sprintf("%d items, at most %d", len(v.Items), m.Int))
	}
	if isTrue(sch.Get("uniqueItems")) {
		w.checkUnique(v, ptr)
	}
	items := sch.Get("items")
	if items == nil && len(v.Items) > 0 {
		w.add(CodeType, ptr, "the schema gives no items, so it accepts no item (schema_array_form)")
	}
	for i, it := range v.Items {
		w.check(it, node{file: n.file, sch: items}, ptr.Index(i), 0)
	}
	if by := sch.Get("x-sort-by"); by != nil && by.Kind == specjson.String {
		w.hints[v] = specjson.Hint{SortBy: by.Str}
		w.checkSortKeys(v, by.Str, ptr)
	}
}

// checkUnique finds repeated items through a map of their keys: the work grows with the
// array, not with its square (140,000 items took minutes when every pair was compared).
func (w *walker) checkUnique(v *specjson.Value, ptr *specjson.Path) {
	first := make(map[string]int, len(v.Items))
	for i, a := range v.Items {
		k := specjson.Key(a)
		if j, dup := first[k]; dup {
			w.add(CodeUnique, ptr.Index(i), fmt.Sprintf("the same as item %d", j))
			continue
		}
		first[k] = i
	}
}

// checkSortKeys refuses two items with the same sort key: the member an array is sorted by is
// its key (the order itself is the canonical layout, specfmt -check).
func (w *walker) checkSortKeys(v *specjson.Value, member string, ptr *specjson.Path) {
	seen := map[string]int{}
	for i, it := range v.Items {
		k := it.Get(member)
		if k == nil || !k.Scalar() {
			continue
		}
		key := k.Kind.String() + ":" + k.Str
		if j, dup := seen[key]; dup {
			w.add(CodeSortKey, ptr.Index(i), fmt.Sprintf("%s %s again (item %d has it)", member, short(k), j))
			continue
		}
		seen[key] = i
	}
}

func (w *walker) checkObject(v *specjson.Value, n node, ptr *specjson.Path) {
	sch := n.sch
	if ap := sch.Get("additionalProperties"); ap != nil && ap.Kind == specjson.Object {
		w.checkMap(v, n, ap, ptr)
		return
	}
	props := sch.Get("properties")
	for _, m := range v.Members {
		ps := props.Get(m.Name)
		if ps == nil {
			w.add(CodeUnknownMember, ptr.Names(m.Name), fmt.Sprintf("member %q is not allowed here", m.Name))
			continue
		}
		w.check(m.Value, node{file: n.file, sch: ps}, ptr.Names(m.Name), 0)
	}
	if req := sch.Get("required"); req != nil {
		w.checkRequired(v, req, ptr)
	}
	if order := sch.Get("x-order"); order != nil {
		w.hints[v] = w.set.orderHint(order)
	}
}

// maxMissingListed bounds the required members one object's findings name one by one; the rest
// are counted in one more finding.
const maxMissingListed = 8

// nameList is the names of a required list, as a set and in their order, each once.
type nameList struct {
	set   map[string]bool
	order []string
}

// checkRequired reports the required members v lacks. The required members v holds are counted
// first, so the work is bounded by v's own members and the findings, never by the length of
// required times the number of objects that use it.
func (w *walker) checkRequired(v, req *specjson.Value, ptr *specjson.Path) {
	names := w.set.requiredNames(req)
	present := 0
	for _, m := range v.Members {
		if names.set[m.Name] {
			present++
		}
	}
	missing, listed := len(names.order)-present, 0
	for _, name := range names.order {
		if listed == min(missing, maxMissingListed) {
			break
		}
		if !v.Has(name) {
			w.add(CodeRequired, ptr, fmt.Sprintf("member %q is missing", name))
			listed++
		}
	}
	if missing > listed {
		w.add(CodeRequired, ptr, fmt.Sprintf("and %d more required members are missing", missing-listed))
	}
}

// orderHint returns the layout hint of an x-order list, built once per list and shared by every
// object the list orders.
func (s *Set) orderHint(order *specjson.Value) specjson.Hint {
	h, ok := s.orders[order]
	if !ok {
		var names []string
		for _, it := range order.Items {
			names = append(names, it.Text())
		}
		h = specjson.OrderHint(names)
		s.orders[order] = h
	}
	return h
}

// requiredNames returns the names of a required list, built once per list.
func (s *Set) requiredNames(req *specjson.Value) nameList {
	names, ok := s.required[req]
	if !ok {
		names = nameList{set: map[string]bool{}}
		for _, r := range req.Items {
			if !names.set[r.Text()] {
				names.set[r.Text()] = true
				names.order = append(names.order, r.Text())
			}
		}
		s.required[req] = names
	}
	return names
}

// checkMap checks the map form: at most x-maxMembers members, every key by the x-keys rule and
// every value by the additionalProperties schema (F-04.md 1.4).
func (w *walker) checkMap(v *specjson.Value, n node, values *specjson.Value, ptr *specjson.Path) {
	if m := n.sch.Get("x-maxMembers"); m != nil && m.IsInt && int64(len(v.Members)) > m.Int {
		w.add(CodeMaxMembers, ptr, fmt.Sprintf("%d members, at most %d", len(v.Members), m.Int))
	}
	rule := n.sch.Get("x-keys").Text()
	w.refs[v] = rule
	for _, m := range v.Members {
		p := ptr.Name(m.Name)
		w.checkKey(m.Name, rule, p)
		w.check(m.Value, node{file: n.file, sch: values}, p, 0)
	}
}

// checkKey checks one map key by its x-keys rule: a registry (every key must exist in it), or a
// named type by its x-format name: the code grammar, and the bounds of its spec/types.json entry.
func (w *walker) checkKey(key, rule string, ptr *specjson.Path) {
	if rule == "" {
		return
	}
	known, has, err := w.set.resolver.Lookup(rule, key)
	if known || err != nil {
		if err != nil || !has {
			w.add(CodeKeys, ptr, fmt.Sprintf("key %s is not in the registry %s", strconv.Quote(key), rule))
		}
		return
	}
	w.checkFormat(key, rule, ptr, CodeKeys)
	if w.set.TypesAbsent {
		return
	}
	entry := w.set.namedType(rule)
	if entry == nil {
		w.add(CodeRefUnresolved, ptr, fmt.Sprintf("x-keys names %q, which spec/types.json does not define", rule))
		return
	}
	outer := w.code
	w.code = CodeKeys
	w.check(&specjson.Value{Kind: specjson.String, Str: key}, node{file: TypesPath, sch: entry}, ptr, 0)
	w.code = outer
}

// namedType returns the $defs entry of spec/types.json whose x-format is name (the first one;
// the index is built once per run).
func (s *Set) namedType(name string) *specjson.Value {
	if s.named == nil {
		s.named = map[string]*specjson.Value{}
		var entries []specjson.Member
		if defs := s.docs[TypesPath].Get("$defs"); defs != nil {
			entries = defs.Members
		}
		for _, m := range entries {
			if f := m.Value.Get("x-format").Text(); f != "" && s.named[f] == nil {
				s.named[f] = m.Value
			}
		}
	}
	return s.named[name]
}
