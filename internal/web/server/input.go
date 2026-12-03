//go:build !router

package server

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"unicode/utf8"
)

// Strict input (brief D6; F-04e 4.6.2, 4.6.3): a body is read as JSON tokens, not unmarshalled,
// so a member written twice, a member the route does not declare, a wrong type and a control
// character anywhere are seen and refused. Nothing is clamped, defaulted or replaced, and a
// handler gets values only after every check passed. No detail or issue carries a value of the
// request: only member names (cut, and left out when they hold control characters) and codes.

// Kind is the type of a declared member or parameter.
type Kind uint8

const (
	KindBool Kind = iota + 1
	KindInt       // a number without fraction or exponent, within Min..Max
	KindNum       // a finite number within FMin..FMax
	KindStr       // text of Min..Max bytes without control characters, then Check
	KindEnum      // exactly one of Enum
	// KindStrList is a JSON array of at most MaxItems texts, each checked as KindStr (Min..Max
	// bytes, no control character, then Check); bodies only (brief S-02 4.4 config.set clear).
	KindStrList
	// KindText is one JSON scalar taken as its text: a string as sent, a number as written, a bool
	// as true or false; then checked as KindStr. For members whose type the area checks itself
	// (brief S-02 4.4: config.set takes a setting's value in either JSON form, and the
	// __KEEP_CURRENT__ mark for any key, F-04a 3.6).
	KindText
)

// Limits of a body (F-04e 4.6.2).
const (
	maxNesting = 8
	maxMembers = 256
	maxItems   = 1024
	// MaxSafeInt is the largest integer a JSON number may carry (2^53 - 1).
	MaxSafeInt = 1<<53 - 1
)

// Field declares one member of a body or one parameter of a query.
type Field struct {
	Name       string
	Alias      string // a legacy name also accepted
	Kind       Kind
	Required   bool
	Min, Max   int64   // KindInt: the range; KindStr: the length in bytes
	FMin, FMax float64 // KindNum: the range
	Enum       []string
	Check      func(string) bool // KindStr: the rule of a named type; false is "pattern"
	MaxItems   int               // KindStrList: the most items
}

type value struct {
	kind Kind
	b    bool
	i    int64
	f    float64
	s    string
	l    []string
}

// Values are the validated members of a body or parameters of a query, by declared name.
type Values struct{ m map[string]value }

// Has reports whether the member was sent.
func (v Values) Has(name string) bool { _, ok := v.m[name]; return ok }

// Str is a KindStr or KindEnum member ("" when it was not sent).
func (v Values) Str(name string) string { return v.m[name].s }

// Int is a KindInt member.
func (v Values) Int(name string) int64 { return v.m[name].i }

// Num is a KindNum member.
func (v Values) Num(name string) float64 { return v.m[name].f }

// List is a KindStrList member (a copy; nil when it was not sent).
func (v Values) List(name string) []string { return append([]string(nil), v.m[name].l...) }

// Bool is a KindBool member.
func (v Values) Bool(name string) bool { return v.m[name].b }

// object is one JSON object as read: its member names in order and their values.
type object struct {
	keys []string
	m    map[string]any
}

type bodyReader struct {
	dec    *json.Decoder
	issues []Issue
	member string // the top-level member being read, for the issues below it
}

func (b *bodyReader) issue(field, code string, params map[string]any) {
	if len(b.issues) < maxIssues {
		b.issues = append(b.issues, Issue{Field: safeName(field), Code: code, Params: params})
	}
}

// parseBody reads a request body by the declared fields. An empty body is the empty object.
func parseBody(raw []byte, fields []Field) (Values, *Error) {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return Values{}, errCode(CodeInvalidJSON, "the body is not one JSON value in UTF-8")
	}
	b := &bodyReader{dec: json.NewDecoder(bytes.NewReader(raw))}
	b.dec.UseNumber()
	tok, err := b.dec.Token()
	if err != nil {
		return Values{}, errCode(CodeInvalidJSON, "the body is not one JSON value in UTF-8")
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return Values{}, errCode(CodeNotObject, "the body is not a JSON object")
	}
	obj, fatal := b.object(1)
	if fatal != nil {
		return Values{}, fatal
	}
	vals := b.apply(obj, fields)
	if len(b.issues) > 0 {
		return Values{}, issuesError(b.issues)
	}
	return vals, nil
}

// next reads one value; depth is the nesting level it would open.
func (b *bodyReader) next(depth int) (any, *Error) {
	tok, err := b.dec.Token()
	if err != nil {
		return nil, errCode(CodeInvalidJSON, "the body is not one JSON value in UTF-8")
	}
	switch t := tok.(type) {
	case json.Delim:
		if depth > maxNesting {
			return nil, errCode(CodeInvalid, "the body is nested deeper than "+strconv.Itoa(maxNesting)+" levels")
		}
		if t == '{' {
			return b.object(depth)
		}
		return b.array(depth)
	case string:
		if hasControl(t) {
			b.issue(b.member, CodeControlChar, nil)
		}
	}
	return tok, nil
}

// object reads the members of an object whose opening brace was read.
func (b *bodyReader) object(depth int) (object, *Error) {
	obj := object{m: map[string]any{}}
	for b.dec.More() {
		tok, err := b.dec.Token()
		name, isName := tok.(string)
		if err != nil || !isName {
			return obj, errCode(CodeInvalidJSON, "the body is not one JSON value in UTF-8")
		}
		if depth == 1 {
			b.member = name
		}
		if hasControl(name) {
			b.issue(b.member, CodeControlChar, nil)
		}
		if len(obj.keys) == maxMembers {
			return obj, errCode(CodeLength, "an object has more than "+strconv.Itoa(maxMembers)+" members")
		}
		v, fatal := b.next(depth + 1)
		if fatal != nil {
			return obj, fatal
		}
		if _, twice := obj.m[name]; twice {
			b.issue(b.member, CodeDuplicateKey, nil)
			continue
		}
		obj.keys = append(obj.keys, name)
		obj.m[name] = v
	}
	_, _ = b.dec.Token() // the closing brace: the syntax was checked before
	return obj, nil
}

// array reads the items of an array whose opening bracket was read.
func (b *bodyReader) array(depth int) ([]any, *Error) {
	var items []any
	for b.dec.More() {
		if len(items) == maxItems {
			return nil, errCode(CodeLength, "an array has more than "+strconv.Itoa(maxItems)+" items")
		}
		v, fatal := b.next(depth + 1)
		if fatal != nil {
			return nil, fatal
		}
		items = append(items, v)
	}
	_, _ = b.dec.Token()
	return items, nil
}

// apply holds the object against the declared fields.
func (b *bodyReader) apply(obj object, fields []Field) Values {
	vals := Values{m: map[string]value{}}
	for _, name := range obj.keys {
		f := findField(fields, name)
		if f == nil {
			b.issue(name, CodeUnknownField, nil)
			continue
		}
		if vals.Has(f.Name) { // the name and its alias both sent
			b.issue(f.Name, CodeDuplicateKey, nil)
			continue
		}
		v, code, params := f.fromJSON(obj.m[name])
		if code == CodeControlChar { // reported where the text was read
			continue
		}
		if code != "" {
			b.issue(f.Name, code, params)
			continue
		}
		vals.m[f.Name] = v
	}
	for i := range fields {
		_, sent := obj.m[fields[i].Name]
		_, alias := obj.m[fields[i].Alias]
		if fields[i].Required && !sent && !(alias && fields[i].Alias != "") {
			b.issue(fields[i].Name, CodeMissingField, nil)
		}
	}
	return vals
}

func findField(fields []Field, name string) *Field {
	for i := range fields {
		if fields[i].Name == name || (fields[i].Alias != "" && fields[i].Alias == name) {
			return &fields[i]
		}
	}
	return nil
}

// fromJSON checks one JSON value by the field's type (F-04e 4.6.3): a code when refused.
func (f *Field) fromJSON(raw any) (value, string, map[string]any) {
	if f.Kind == KindText {
		return f.scalarText(raw)
	}
	switch t := raw.(type) {
	case bool:
		if f.Kind == KindBool {
			return value{kind: KindBool, b: t}, "", nil
		}
	case json.Number:
		switch f.Kind {
		case KindInt:
			if !intText(string(t), false) {
				return value{}, CodeType, nil
			}
			return f.intValue(string(t))
		case KindNum:
			return f.numValue(string(t))
		}
	case string:
		if f.Kind == KindStr || f.Kind == KindEnum {
			return f.textValue(t)
		}
	case []any:
		if f.Kind == KindStrList {
			return f.listValue(t)
		}
	}
	return value{}, CodeType, nil
}

// scalarText takes a KindText member: its text, then the checks of a KindStr.
func (f *Field) scalarText(raw any) (value, string, map[string]any) {
	var text string
	switch t := raw.(type) {
	case string:
		text = t
	case json.Number:
		text = string(t)
	case bool:
		text = strconv.FormatBool(t)
	default:
		return value{}, CodeType, nil
	}
	item := Field{Kind: KindStr, Min: f.Min, Max: f.Max, Check: f.Check}
	v, code, params := item.textValue(text)
	v.kind = KindText
	return v, code, params
}

// listValue checks a KindStrList: the number of items, then each item as a KindStr.
func (f *Field) listValue(items []any) (value, string, map[string]any) {
	if len(items) > f.MaxItems {
		return value{}, CodeLength, map[string]any{"max_items": f.MaxItems}
	}
	item := Field{Kind: KindStr, Min: f.Min, Max: f.Max, Check: f.Check}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		text, ok := raw.(string)
		if !ok {
			return value{}, CodeType, nil
		}
		v, code, params := item.textValue(text)
		if code != "" {
			return value{}, code, params
		}
		out = append(out, v.s)
	}
	return value{kind: KindStrList, l: out}, "", nil
}

func (f *Field) intValue(text string) (value, string, map[string]any) {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < f.Min || n > f.Max {
		return value{}, CodeRange, map[string]any{"min": f.Min, "max": f.Max}
	}
	return value{kind: KindInt, i: n}, "", nil
}

func (f *Field) numValue(text string) (value, string, map[string]any) {
	x, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(x, 0) || math.IsNaN(x) || x < f.FMin || x > f.FMax {
		return value{}, CodeRange, map[string]any{"min": f.FMin, "max": f.FMax}
	}
	return value{kind: KindNum, f: x}, "", nil
}

// textValue checks a text by KindStr or KindEnum; the text is valid UTF-8 already.
func (f *Field) textValue(s string) (value, string, map[string]any) {
	if f.Kind == KindEnum {
		for _, word := range f.Enum {
			if s == word {
				return value{kind: KindEnum, s: s}, "", nil
			}
		}
		return value{}, CodeNotAllowed, map[string]any{"allowed": f.Enum}
	}
	switch {
	case int64(len(s)) < f.Min || int64(len(s)) > f.Max:
		return value{}, CodeLength, map[string]any{"min": f.Min, "max": f.Max}
	case hasControl(s):
		return value{}, CodeControlChar, nil
	case f.Check != nil && !f.Check(s):
		return value{}, CodePattern, nil
	}
	return value{kind: KindStr, s: s}, "", nil
}

// intText reports whether s is an integer as F-04e writes it: ASCII digits with an optional
// leading '-', no '+', no fraction, no exponent. The query form (strict) also refuses a
// leading zero, "-0" and more than 16 digits.
func intText(s string, strict bool) bool {
	digits := s
	if len(s) > 0 && s[0] == '-' {
		digits = s[1:]
	}
	if digits == "" {
		return false
	}
	for _, c := range []byte(digits) {
		if c < '0' || c > '9' {
			return false
		}
	}
	if !strict {
		return true
	}
	return len(digits) <= 16 && (digits[0] != '0' || s == "0")
}

// hasControl reports a control character (U+0000-U+001F, U+007F, U+0080-U+009F).
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

// safeName is a member name as an issue may show it: cut to maxEchoedName bytes on a character
// boundary, and nothing when it holds a control character or is not UTF-8.
func safeName(name string) string {
	if !utf8.ValidString(name) || hasControl(name) {
		return ""
	}
	for len(name) > maxEchoedName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// issuesError is the refusal for a list of issues: their code when they share one, else
// "invalid" (F-04e 4.8).
func issuesError(issues []Issue) *Error {
	e := &Error{Code: issues[0].Code, Issues: issues}
	for _, is := range issues[1:] {
		if is.Code != e.Code {
			e.Code = CodeInvalid
			break
		}
	}
	e.Detail = strconv.Itoa(len(issues)) + " refused; first: " + issues[0].Field + ": " + issues[0].Code
	if len(issues) == 1 {
		e.Params = map[string]any{"field": issues[0].Field}
		for k, v := range issues[0].Params {
			e.Params[k] = v
		}
	}
	return e
}
