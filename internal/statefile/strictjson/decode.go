package strictjson

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Unknown says what Decode does with an object member that names no field of the target struct.
type Unknown int

// The two rules.
const (
	// RefuseUnknown: an unknown member is an error (IPC frames, args, error bodies, status
	// records: every component is built from one tree).
	RefuseUnknown Unknown = iota
	// IgnoreUnknown: an unknown member is left out (state files, F-04c 3.9.1 "unknown keys
	// ignored"; a client's view of a result).
	IgnoreUnknown
)

// ErrShape is the error every value that does not fit its target wraps. Its text never holds
// any part of the input.
var ErrShape = errors.New("value does not fit the reader's shape")

// decodesItself and decodesText report whether values of t (through a pointer) decode
// themselves from JSON or from a text. They are functions, not package variables: F-06 5.8
// allows no package initialisation outside its list (review round 2, gate 1).
func decodesItself(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]())
}

func decodesText(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

// Decode checks data with Check (nesting at most DefaultDepth) and decodes it into v, a non-nil
// pointer, matching every object member to a struct field by its exact JSON name. encoding/json
// alone matches names without regard to case (and by Unicode folding: "ſource" is "source"), so
// a member "Source" would fill the field source, or replace it when both are given, and a strict
// reader of the same bytes would see another value (the C code base later, a map lookup). Here
// a member whose name is not exactly a field's is unknown: refused or ignored as unknown says.
// JSON null is accepted only where Go has an absent form (a pointer, a slice, a map, an
// interface, a json.Unmarshaler); a null in place of a number, a text, a bool or an object is an
// error, never the zero value. Embedded structs give their fields as encoding/json does. The
// field option ",string" and maps whose keys are not strings are not supported (an error).
func Decode(data []byte, v any, unknown Unknown) error {
	if err := Check(data, DefaultDepth); err != nil {
		return err
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("%w: the target is not a non-nil pointer", ErrShape)
	}
	d := decoder{unknown: unknown}
	return d.value(data, rv.Elem())
}

type decoder struct {
	unknown Unknown
}

func shapeError(what string) error { return fmt.Errorf("%w: %s", ErrShape, what) }

func isNull(raw []byte) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// value decodes raw into v, which is addressable.
func (d decoder) value(raw []byte, v reflect.Value) error {
	if leafType(v.Type()) {
		return leaf(raw, v)
	}
	switch v.Kind() {
	case reflect.Pointer:
		if isNull(raw) {
			v.SetZero()
			return nil
		}
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		return d.value(raw, v.Elem())
	case reflect.Struct:
		return d.object(raw, v)
	case reflect.Slice, reflect.Array:
		return d.list(raw, v)
	case reflect.Map:
		return d.mapping(raw, v)
	}
	return fmt.Errorf("strictjson: a target of kind %s is not supported", v.Kind())
}

// leafType reports whether encoding/json decodes values of t without member names: the basic
// kinds, interfaces, []byte (base64), and the types that decode themselves.
func leafType(t reflect.Type) bool {
	if decodesItself(t) || decodesText(t) {
		return true
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Interface, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	case reflect.Slice:
		return t.Elem().Kind() == reflect.Uint8
	}
	return false
}

// leaf decodes a value that has no member names; a null where Go has no absent form is refused.
func leaf(raw []byte, v reflect.Value) error {
	nullable := decodesItself(v.Type()) || v.Kind() == reflect.Interface || v.Kind() == reflect.Slice
	if isNull(raw) && !nullable {
		return shapeError("null in place of a value")
	}
	if err := json.Unmarshal(raw, v.Addr().Interface()); err != nil {
		return shapeError("a value of another type")
	}
	return nil
}

// object decodes an object into a struct by exact member names.
func (d decoder) object(raw []byte, v reflect.Value) error {
	if isNull(raw) {
		return shapeError("null in place of an object")
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return shapeError("an object was expected")
	}
	fields, err := fieldsOf(v.Type())
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(members)) {
		index, ok := fields[name]
		if !ok {
			if d.unknown == RefuseUnknown {
				return shapeError("an unknown member")
			}
			continue
		}
		f, err := fieldAt(v, index)
		if err != nil {
			return err
		}
		if err := d.value(members[name], f); err != nil {
			return err
		}
	}
	return nil
}

// list decodes an array into a slice or a Go array (extra elements of a Go array's input are
// left out, missing ones are zero, as encoding/json does).
func (d decoder) list(raw []byte, v reflect.Value) error {
	if isNull(raw) && v.Kind() == reflect.Slice {
		v.SetZero()
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return shapeError("an array was expected")
	}
	out := v
	if v.Kind() == reflect.Slice {
		out = reflect.MakeSlice(v.Type(), len(items), len(items))
	}
	for i := 0; i < out.Len(); i++ {
		if i >= len(items) {
			out.Index(i).SetZero()
			continue
		}
		if err := d.value(items[i], out.Index(i)); err != nil {
			return err
		}
	}
	v.Set(out)
	return nil
}

// mapping decodes an object into a map with string keys; the keys are the members' exact names.
func (d decoder) mapping(raw []byte, v reflect.Value) error {
	if isNull(raw) {
		v.SetZero()
		return nil
	}
	kt := v.Type().Key()
	if kt.Kind() != reflect.String || decodesText(kt) {
		return fmt.Errorf("strictjson: a map with keys of type %s is not supported", kt)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return shapeError("an object was expected")
	}
	if v.IsNil() {
		v.Set(reflect.MakeMapWithSize(v.Type(), len(members)))
	}
	for name, r := range members {
		e := reflect.New(v.Type().Elem()).Elem()
		if err := d.value(r, e); err != nil {
			return err
		}
		v.SetMapIndex(reflect.ValueOf(name).Convert(kt), e)
	}
	return nil
}

// fieldAt is the field at index below v, allocating embedded pointers on the way.
func fieldAt(v reflect.Value, index []int) (reflect.Value, error) {
	for i, x := range index {
		if i > 0 {
			var err error
			if v, err = embeddedValue(v); err != nil {
				return reflect.Value{}, err
			}
		}
		v = v.Field(x)
	}
	return v, nil
}

// embeddedValue is the struct an embedded field holds, allocated when it is a nil pointer.
func embeddedValue(v reflect.Value) (reflect.Value, error) {
	if v.Kind() != reflect.Pointer {
		return v, nil
	}
	if v.IsNil() {
		if !v.CanSet() {
			return reflect.Value{}, fmt.Errorf("strictjson: an embedded pointer of %s cannot be set", v.Type())
		}
		v.Set(reflect.New(v.Type().Elem()))
	}
	return v.Elem(), nil
}

// field is one candidate for a member name.
type field struct {
	index  []int
	tagged bool
}

// level is a struct whose fields belong to the target, at the index path of its embedding.
type level struct {
	t     reflect.Type
	index []int
}

// fieldsOf maps the exact JSON names of t's fields to their index paths, with encoding/json's
// rules for embedded structs: a shallower field hides a deeper one, and of several fields of one
// name at the same depth the only tagged one wins, else the name is no field at all.
func fieldsOf(t reflect.Type) (map[string][]int, error) {
	out := map[string][]int{}
	hidden := map[string]bool{}
	visited := map[reflect.Type]bool{}
	for current := []level{{t: t}}; len(current) > 0; {
		found := map[string][]field{}
		var next []level
		for _, lv := range current {
			if visited[lv.t] {
				continue
			}
			visited[lv.t] = true
			embedded, err := levelFields(lv.t, lv.index, found)
			if err != nil {
				return nil, err
			}
			next = append(next, embedded...)
		}
		for name, fs := range found {
			if _, taken := out[name]; taken || hidden[name] {
				continue
			}
			if f, ok := dominant(fs); ok {
				out[name] = f.index
			} else {
				hidden[name] = true
			}
		}
		current = next
	}
	return out, nil
}

// levelFields adds the named fields of one struct to found and returns its embedded structs.
func levelFields(t reflect.Type, base []int, found map[string][]field) ([]level, error) {
	var embedded []level
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		index := append(slices.Clone(base), i)
		name, skip, err := tagName(f)
		if err != nil {
			return nil, err
		}
		if et, ok := embeddedType(f, name); ok {
			embedded = append(embedded, level{t: et, index: index})
			continue
		}
		if skip || !f.IsExported() {
			continue
		}
		tagged := name != ""
		if !tagged {
			name = f.Name
		}
		found[name] = append(found[name], field{index: index, tagged: tagged})
	}
	return embedded, nil
}

// tagName is the name the field's json tag gives ("" for none), and whether the tag leaves the
// field out ("-").
func tagName(f reflect.StructField) (string, bool, error) {
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", true, nil
	}
	name, opts, _ := strings.Cut(tag, ",")
	if slices.Contains(strings.Split(opts, ","), "string") {
		return "", false, fmt.Errorf("strictjson: the option string of field %s is not supported", f.Name)
	}
	return name, false, nil
}

// embeddedType is the struct type of a field embedded without a JSON name (exported or not, as
// encoding/json gives the fields of both).
func embeddedType(f reflect.StructField, name string) (reflect.Type, bool) {
	if !f.Anonymous || name != "" || f.Tag.Get("json") == "-" {
		return nil, false
	}
	t := f.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t, t.Kind() == reflect.Struct
}

// dominant is the field that holds a name among the candidates of one depth.
func dominant(fs []field) (field, bool) {
	if len(fs) == 1 {
		return fs[0], true
	}
	var tagged []field
	for _, f := range fs {
		if f.tagged {
			tagged = append(tagged, f)
		}
	}
	if len(tagged) == 1 {
		return tagged[0], true
	}
	return field{}, false
}
