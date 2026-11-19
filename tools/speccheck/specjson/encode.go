package specjson

import (
	"bytes"
	"cmp"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// LineWidth is the widest line of the canonical layout: an array whose elements are all scalars
// is written on one line when that line, indent and member name included, fits (F-04.md 1.3).
const LineWidth = 120

// Hint is what a meta-schema says about the layout of one value: the member order of an object
// (x-order) or the member an array of objects is sorted by (x-sort-by).
type Hint struct {
	Order  []string
	SortBy string
	// rank is the place of each name of Order, built once by OrderHint and shared by every
	// object the hint orders (a hint without it builds it for each object).
	rank map[string]int
}

// OrderHint returns the hint of an x-order list with its ranks built once.
func OrderHint(order []string) Hint {
	rank := make(map[string]int, len(order))
	for i, name := range order {
		if _, dup := rank[name]; !dup {
			rank[name] = i
		}
	}
	return Hint{Order: order, rank: rank}
}

// Hints maps values of one decoded tree to their layout hints; a value without a hint takes the
// defaults (members sorted by name, arrays as written).
type Hints map[*Value]Hint

// Canonical writes v in the canonical layout of F-04.md 1.3 point 2: two-space indentation, one
// member or element per line except one-line scalar arrays, members sorted by name (bytewise
// UTF-8) unless the hint gives an order, arrays sorted by their hint's member, strings escaped
// only where JSON requires it, LF line ends and a final newline. A top-level $schema member is
// written first (point 3: every file starts with it).
func Canonical(v *Value, hints Hints) ([]byte, error) {
	w := &writer{hints: hints}
	if err := w.value(v, "", 0, 0); err != nil {
		return nil, err
	}
	w.b.WriteByte('\n')
	return w.b.Bytes(), nil
}

type writer struct {
	b     bytes.Buffer
	hints Hints
}

// value writes v; col is the width of the line before it, trail 1 when a comma follows it.
func (w *writer) value(v *Value, indent string, col, trail int) error {
	switch v.Kind {
	case Object:
		return w.object(v, indent)
	case Array:
		return w.array(v, indent, col, trail)
	}
	w.b.WriteString(scalarText(v))
	return nil
}

func scalarText(v *Value) string {
	switch v.Kind {
	case Null:
		return "null"
	case Bool:
		if v.Bool {
			return "true"
		}
		return "false"
	case Number:
		return v.Str
	}
	return Quote(v.Str)
}

func (w *writer) object(v *Value, indent string) error {
	if len(v.Members) == 0 {
		w.b.WriteString("{}")
		return nil
	}
	members, err := orderedMembers(v, w.hints[v])
	if err != nil {
		return err
	}
	if indent == "" {
		members = schemaFirst(members)
	}
	inner := indent + "  "
	w.b.WriteString("{\n")
	for i, m := range members {
		key := Quote(m.Name) + ": "
		w.b.WriteString(inner + key)
		trail := 0
		if i < len(members)-1 {
			trail = 1
		}
		if err := w.value(m.Value, inner, width(inner)+width(key), trail); err != nil {
			return err
		}
		if trail == 1 {
			w.b.WriteByte(',')
		}
		w.b.WriteByte('\n')
	}
	w.b.WriteString(indent + "}")
	return nil
}

// schemaFirst moves $schema to the front of the top-level object: every file starts with it
// (F-04.md 1.3 point 3), which comes before the sorting of point 2 ($defs and $ref sort before it).
func schemaFirst(members []Member) []Member {
	for i, m := range members {
		if m.Name == "$schema" {
			out := append([]Member{m}, members[:i]...)
			return append(out, members[i+1:]...)
		}
	}
	return members
}

// orderedMembers returns the members in the hint's order, or sorted by name. The work is
// bounded by the object's members (and the hint's list once, OrderHint), not by the list for
// every object.
func orderedMembers(v *Value, h Hint) ([]Member, error) {
	out := append([]Member(nil), v.Members...)
	if len(h.Order) == 0 {
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out, nil
	}
	rank := h.rank
	if rank == nil {
		rank = OrderHint(h.Order).rank
	}
	for _, m := range out {
		if _, ok := rank[m.Name]; !ok {
			return nil, fmt.Errorf("%d:%d: member %q is not in the x-order of its schema", m.Pos.Line, m.Pos.Col, m.Name)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Name] < rank[out[j].Name] })
	return out, nil
}

func (w *writer) array(v *Value, indent string, col, trail int) error {
	if len(v.Items) == 0 {
		w.b.WriteString("[]")
		return nil
	}
	if line, ok := oneLine(v); ok && col+width(line)+trail <= LineWidth {
		w.b.WriteString(line)
		return nil
	}
	items, err := sortedItems(v, w.hints[v].SortBy)
	if err != nil {
		return err
	}
	inner := indent + "  "
	w.b.WriteString("[\n")
	for i, it := range items {
		w.b.WriteString(inner)
		t := 0
		if i < len(items)-1 {
			t = 1
		}
		if err := w.value(it, inner, width(inner), t); err != nil {
			return err
		}
		if t == 1 {
			w.b.WriteByte(',')
		}
		w.b.WriteByte('\n')
	}
	w.b.WriteString(indent + "]")
	return nil
}

// oneLine returns the one-line form of an array whose elements are all scalars.
func oneLine(v *Value) (string, bool) {
	parts := make([]string, 0, len(v.Items))
	for _, it := range v.Items {
		if !it.Scalar() {
			return "", false
		}
		parts = append(parts, scalarText(it))
	}
	return "[" + strings.Join(parts, ", ") + "]", true
}

// sortedItems returns the items sorted by the member sortBy (stable), or as written.
func sortedItems(v *Value, sortBy string) ([]*Value, error) {
	out := append([]*Value(nil), v.Items...)
	if sortBy == "" {
		return out, nil
	}
	for _, it := range out {
		if k := it.Get(sortBy); k == nil || (k.Kind != String && k.Kind != Number) {
			return nil, fmt.Errorf("%d:%d: element has no string or number member %q to sort by", it.Pos.Line, it.Pos.Col, sortBy)
		}
	}
	var mixed bool
	sort.SliceStable(out, func(i, j int) bool {
		c, ok := CompareKeys(out[i].Get(sortBy), out[j].Get(sortBy))
		mixed = mixed || !ok
		return c < 0
	})
	if mixed {
		return nil, fmt.Errorf("%d:%d: members %q of mixed types cannot be sorted", v.Pos.Line, v.Pos.Col, sortBy)
	}
	return out, nil
}

// CompareKeys orders two sort keys: strings bytewise, numbers by value; ok is false for a string
// against a number.
func CompareKeys(a, b *Value) (int, bool) {
	switch {
	case a.Kind != b.Kind:
		return 0, false
	case a.Kind == String:
		return strings.Compare(a.Str, b.Str), true
	case a.IsInt && b.IsInt:
		return cmp.Compare(a.Int, b.Int), true
	}
	return cmp.Compare(a.Float, b.Float), true
}

func width(s string) int { return utf8.RuneCountInString(s) }

// Quote writes a JSON string escaping only what JSON requires: '"', '\\' and the control
// characters below U+0020, as \n, \t or \u00XX (lowercase hex) (F-04.md 1.3 point 2). Every
// other character is written as it is.
func Quote(s string) string {
	const hexDigits = "0123456789abcdef"
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
