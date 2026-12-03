//go:build !router

package server

import (
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The query grammar (F-04e 4.6.1): each declared parameter at most once, nothing undeclared
// but the cache breaker "_" (and "lang" where the route renders text), values percent-decoded
// once with '+' as a literal plus, then read by the text form of their type.

const (
	maxQueryBytes = 4 << 10
	paramBreaker  = "_"
	paramLang     = "lang"
	maxLangBytes  = 35 // the longest language tag BCP 47 registers
	maxNumFrac    = 9
)

// parseQuery reads a raw query string by the declared parameters.
func parseQuery(raw string, params []Field, lang bool) (Values, *Error) {
	vals := Values{m: map[string]value{}}
	if raw == "" {
		return vals, nil
	}
	if len(raw) > maxQueryBytes {
		return vals, errCode(CodeLength, "the query string is longer than "+strconv.Itoa(maxQueryBytes)+" bytes")
	}
	var issues []Issue
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, "&") {
		name, text, ok := queryPair(part)
		if !ok {
			return vals, errCode(CodeInvalid, "the query string is not name=value pairs in UTF-8")
		}
		if code, p := queryOne(vals, seen, params, lang, name, text); code != "" && len(issues) < maxIssues {
			issues = append(issues, Issue{Field: safeName(name), Code: code, Params: p})
		}
	}
	if len(issues) > 0 {
		return Values{}, issuesError(issues)
	}
	return vals, nil
}

// queryPair decodes one name=value part.
func queryPair(part string) (name, text string, ok bool) {
	rawName, rawText, _ := strings.Cut(part, "=")
	name, err1 := url.PathUnescape(rawName) // PathUnescape leaves '+' as it is
	text, err2 := url.PathUnescape(rawText)
	if err1 != nil || err2 != nil || name == "" || !utf8.ValidString(name) || !utf8.ValidString(text) {
		return "", "", false
	}
	return name, text, true
}

// queryOne checks one parameter and stores its value; a code when it is refused.
func queryOne(vals Values, seen map[string]bool, params []Field, lang bool, name, text string) (string, map[string]any) {
	if seen[name] {
		return CodeDuplicateParam, nil
	}
	seen[name] = true
	f := findField(params, name)
	switch {
	case f != nil:
	case name == paramBreaker:
		return "", nil
	case name == paramLang && lang:
		f = &Field{Name: paramLang, Kind: KindStr, Min: 1, Max: maxLangBytes}
	default:
		return CodeUnknownParam, nil
	}
	v, code, p := f.fromText(text)
	if code != "" {
		return code, p
	}
	vals.m[f.Name] = v
	return "", nil
}

// fromText checks a query value by the field's type.
func (f *Field) fromText(text string) (value, string, map[string]any) {
	switch f.Kind {
	case KindBool:
		if text == "true" || text == "false" {
			return value{kind: KindBool, b: text == "true"}, "", nil
		}
	case KindInt:
		if intText(text, true) {
			return f.intValue(text)
		}
	case KindNum:
		if numText(text) {
			return f.numValue(text)
		}
	case KindStr, KindEnum:
		return f.textValue(text)
	}
	return value{}, CodeType, nil
}

// numText: an optional '-', digits without a leading zero, an optional '.' with 1 to 9 digits;
// no exponent, no '+', no inf or nan.
func numText(s string) bool {
	whole, frac, dot := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	if !intText(whole, true) || whole[0] == '-' {
		return false
	}
	if !dot {
		return true
	}
	return len(frac) <= maxNumFrac && intText(frac, false) && frac[0] != '-'
}
