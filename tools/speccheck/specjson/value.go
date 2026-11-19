// Package specjson reads and writes the one JSON form of spec/ (F-04.md 1.3): a strict decoder
// for the profile (UTF-8 without BOM, NFC, RFC 8259 with the I-JSON restrictions of RFC 7493: no
// duplicate member, no lone surrogate, integers within ±(2^53−1), finite binary64 numbers),
// bounded in size and nesting depth (brief F-07 section 7), and the canonical layout writer.
//
// Spec files are repository input written by agents on package branches, so every reader treats
// them as untrusted data: nothing here panics on any input, and every limit is checked before the
// work it bounds.
package specjson

import (
	"slices"
	"strconv"
	"strings"
)

// Kind is the JSON type of a Value.
type Kind uint8

// The JSON types.
const (
	Null Kind = iota
	Bool
	Number
	String
	Array
	Object
)

// String returns the name of the kind as the restricted schema subset spells its types (F-04e 5.1).
func (k Kind) String() string {
	switch k {
	case Null:
		return "null"
	case Bool:
		return "boolean"
	case Number:
		return "number"
	case String:
		return "string"
	case Array:
		return "array"
	case Object:
		return "object"
	}
	return "unknown"
}

// Pos is a place in a file: line and column, both from 1; the column counts bytes.
type Pos struct {
	Line, Col int
}

// Value is one decoded JSON value. Members keep the order of the file, so the canonical writer
// and the order checks (x-order, x-sort-by) can see it.
type Value struct {
	Kind Kind
	Bool bool
	// Str is the text of a string, and the canonical text of a number (see canonicalNumber).
	Str string
	// IsInt is true for a number token written without fraction or exponent; Int is its value.
	IsInt bool
	Int   int64
	// Float is the binary64 value of every number.
	Float   float64
	Items   []*Value
	Members []Member
	Pos     Pos
	// index maps member names to their place in Members, for objects the decoder read with more
	// than indexMin members: a lookup by name is then one map access, not a walk over every
	// member, so no check does work quadratic in an object's size.
	index map[string]int
}

// indexMin is the member count above which the decoder indexes an object.
const indexMin = 8

// Member is one name and value of an object.
type Member struct {
	Name  string
	Value *Value
	Pos   Pos
}

// Get returns the value of the named member of an object, or nil.
func (v *Value) Get(name string) *Value {
	if v == nil || v.Kind != Object {
		return nil
	}
	if v.index != nil {
		if i, ok := v.index[name]; ok {
			return v.Members[i].Value
		}
		return nil
	}
	for _, m := range v.Members {
		if m.Name == name {
			return m.Value
		}
	}
	return nil
}

// Has reports whether an object has the named member.
func (v *Value) Has(name string) bool { return v.Get(name) != nil }

// Text returns the string of a String value and "" for any other value.
func (v *Value) Text() string {
	if v == nil || v.Kind != String {
		return ""
	}
	return v.Str
}

// Scalar reports whether the value is neither an array nor an object.
func (v *Value) Scalar() bool { return v.Kind != Array && v.Kind != Object }

// Equal reports whether two values are the same JSON value: numbers compare by their canonical
// text (so 1.0 equals 1), objects by their member sets.
func Equal(a, b *Value) bool {
	if a == nil || b == nil || a.Kind != b.Kind {
		return a == nil && b == nil
	}
	switch a.Kind {
	case Null:
		return true
	case Bool:
		return a.Bool == b.Bool
	case Number, String:
		return a.Str == b.Str
	case Array:
		return equalItems(a.Items, b.Items)
	}
	return equalMembers(a, b)
}

func equalItems(a, b []*Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalMembers(a, b *Value) bool {
	if len(a.Members) != len(b.Members) {
		return false
	}
	for _, m := range a.Members {
		if !Equal(m.Value, b.Get(m.Name)) {
			return false
		}
	}
	return true
}

// Key returns a text that two values share exactly when Equal holds for them, so a list can be
// checked for repeated values in one pass with a map instead of comparing every pair (an enum
// or a uniqueItems array of 150,000 items took minutes that way). Every part is written with its
// length, so no two different values give one key.
func Key(v *Value) string {
	var b strings.Builder
	writeKey(&b, v)
	return b.String()
}

func writeKey(b *strings.Builder, v *Value) {
	if v == nil {
		return
	}
	switch v.Kind {
	case Null:
		b.WriteByte('n')
	case Bool:
		b.WriteString(strconv.FormatBool(v.Bool))
	case Number:
		b.WriteByte('d')
		writeLen(b, v.Str)
	case String:
		b.WriteByte('s')
		writeLen(b, v.Str)
	case Array:
		b.WriteString("[" + strconv.Itoa(len(v.Items)) + ":")
		for _, it := range v.Items {
			writeKey(b, it)
		}
	case Object:
		order := make([]int, len(v.Members))
		for i := range order {
			order[i] = i
		}
		slices.SortFunc(order, func(i, j int) int { return strings.Compare(v.Members[i].Name, v.Members[j].Name) })
		b.WriteString("{" + strconv.Itoa(len(order)) + ":")
		for _, i := range order {
			writeLen(b, v.Members[i].Name)
			writeKey(b, v.Members[i].Value)
		}
	}
}

func writeLen(b *strings.Builder, s string) {
	b.WriteString(strconv.Itoa(len(s)) + ":" + s)
}

// Pointer builds a JSON pointer (RFC 6901) from path elements, escaping '~' and '/'.
func Pointer(elems ...string) string {
	var b strings.Builder
	for _, e := range elems {
		b.WriteByte('/')
		for i := 0; i < len(e); i++ {
			switch e[i] {
			case '~':
				b.WriteString("~0")
			case '/':
				b.WriteString("~1")
			default:
				b.WriteByte(e[i])
			}
		}
	}
	return b.String()
}
