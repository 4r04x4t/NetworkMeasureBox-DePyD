// Package value checks the text of one nmb.conf value against its key row (F-04a 3.3; brief
// C-01 5.1): the INI read forms of the types, the limits of the row, and the canonical text the
// store keeps and writes. It is pure and never panics; an invalid value gives the code of
// F-04a 3.9.1, never a clamped or guessed value (KF-0297).
package value

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"nmb/internal/config/schema"
)

// The codes of a value check (spec/config/codes.json).
const (
	CodeType       = "type"
	CodeRange      = "range"
	CodeLength     = "length"
	CodeNotAllowed = "not_allowed"
	CodeControl    = "control_char"
	CodeMultiline  = "multiline"
	CodeUserAgent  = "user_agent_invalid"
)

// MaxValueBytes bounds any value when the row gives no length (a line is at most 64 KiB).
const MaxValueBytes = 64 << 10

// Problem is one finding of a check: the code and its detail members.
type Problem struct {
	Code    string
	Details map[string]any
}

// Result is a checked value: the canonical text when OK, and the findings. A list may be OK with
// findings (items dropped with a warning, F-04a 3.3 unknown_items).
type Result struct {
	Text     string
	OK       bool
	Problems []Problem
}

func fail(code string) Result { return Result{Problems: []Problem{{Code: code}}} }

func good(text string) Result { return Result{Text: text, OK: true} }

// Check checks the stored text of key k (already trimmed by the reader).
func Check(k schema.Key, text string) Result {
	if strings.Contains(text, "\n") {
		return fail(CodeMultiline)
	}
	if hasControl(text) {
		return fail(CodeControl)
	}
	for _, a := range k.Alternatives {
		if strings.EqualFold(text, a.Word) {
			return good(a.Means)
		}
	}
	if text == "" && emptyOK(k) {
		return good("")
	}
	if strings.HasPrefix(k.Type, "list<") {
		return checkList(k, text)
	}
	return applyChecks(k, checkOne(k, k.Type, text))
}

// emptyOK: "" is a valid value of the key (its type admits it or the row says so).
func emptyOK(k schema.Key) bool {
	switch {
	case k.EmptyAllowed, k.Type == "any":
		return true
	case strings.HasPrefix(k.Type, "list<"):
		return k.MinItems == 0
	case k.Type == "str":
		return k.MinLen == 0
	}
	return false
}

// hasControl reports a control character (C0, DEL, C1) other than the line breaks the reader
// handles (KF-0215, REQ-CL-0401).
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 && r != '\n' || r == 0x7f || r >= 0x80 && r <= 0x9f {
			return true
		}
	}
	return false
}

// checkOne checks a single value of type typ.
func checkOne(k schema.Key, typ, text string) Result {
	if text == "" && typ != "any" && typ != "str" {
		return fail(CodeType)
	}
	if limit := maxBytes(k); len(text) > limit && typ != "enum" {
		return fail(CodeLength)
	}
	if f, ok := basic()[typ]; ok {
		return f(k, text)
	}
	if f, ok := named()[typ]; ok {
		return f(k, text)
	}
	if strings.HasPrefix(typ, "json:") {
		return checkJSON(text)
	}
	return fail(CodeType) // a type without a checker is refused, never let through (fail closed)
}

// maxBytes is the row's length limit, or the general one.
func maxBytes(k schema.Key) int {
	if k.MaxLen > 0 {
		return k.MaxLen
	}
	return MaxValueBytes
}

type checker func(schema.Key, string) Result

func basic() map[string]checker {
	return map[string]checker{
		"bool":  checkBool,
		"int":   checkInt,
		"port":  checkPort,
		"float": checkFloat,
		"str":   checkStr,
		"enum":  checkEnum,
		"any":   func(_ schema.Key, s string) Result { return good(s) },
	}
}

// checkBool takes configparser's words in any case and writes "true" or "false".
func checkBool(_ schema.Key, s string) Result {
	switch strings.ToLower(s) {
	case "1", "yes", "true", "on":
		return good("true")
	case "0", "no", "false", "off":
		return good("false")
	}
	return fail(CodeType)
}

// parseInt takes ASCII digits with an optional sign, as int64.
func parseInt(s string) (int64, bool) {
	body := strings.TrimPrefix(strings.TrimPrefix(s, "+"), "-")
	if body == "" || strings.Trim(body, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

func checkInt(k schema.Key, s string) Result {
	n, ok := parseInt(s)
	if !ok {
		return fail(CodeType)
	}
	if !inBounds(k, float64(n)) {
		return fail(CodeRange)
	}
	return good(strconv.FormatInt(n, 10))
}

func checkPort(k schema.Key, s string) Result {
	n, ok := parseInt(s)
	if !ok {
		return fail(CodeType)
	}
	if n < 1 || n > math.MaxUint16 || !inBounds(k, float64(n)) {
		return fail(CodeRange)
	}
	return good(strconv.FormatInt(n, 10))
}

func inBounds(k schema.Key, v float64) bool {
	return (!k.Min.Set || v >= k.Min.Value) && (!k.Max.Set || v <= k.Max.Value)
}

func checkFloat(k schema.Key, s string) Result {
	if strings.ContainsAny(s, "_xXpP") || strings.EqualFold(strings.TrimLeft(s, "+-"), "inf") {
		return fail(CodeType)
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return fail(CodeType)
	}
	if !inBounds(k, f) {
		return fail(CodeRange)
	}
	return good(FormatFloat(f))
}

// FormatFloat writes a float as Python's repr does: "0.0", "1000.0", "1e+16", "1e-05".
func FormatFloat(f float64) string {
	if f == 0 {
		return "0.0"
	}
	a := math.Abs(f)
	if a >= 1e16 || a < 1e-4 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		mant, exp, _ := strings.Cut(s, "e")
		sign, digits := exp[:1], strings.TrimLeft(exp[1:], "0")
		if len(digits) < 2 {
			digits = strings.Repeat("0", 2-len(digits)) + digits
		}
		return mant + "e" + sign + digits
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

func checkStr(k schema.Key, s string) Result {
	if !utf8.ValidString(s) {
		return fail(CodeType)
	}
	if len(s) < k.MinLen || len(s) > maxBytes(k) {
		return fail(CodeLength)
	}
	return good(s)
}

// checkEnum matches a word of the row in any case, or an alias (F-04a 3.11.2); the written form
// is the row's spelling.
func checkEnum(k schema.Key, s string) Result {
	if w, ok := enumWord(k, s); ok {
		return good(w)
	}
	return fail(CodeNotAllowed)
}

func enumWord(k schema.Key, s string) (string, bool) {
	for _, w := range k.Allowed {
		if strings.EqualFold(w, s) {
			return w, true
		}
	}
	for _, a := range k.Aliases {
		if strings.EqualFold(a.From, s) {
			return a.To, true
		}
	}
	return "", false
}

// checkList splits on the row's separators (default "," and ";") and on white space (no list
// item type admits it; Python's lists were written with spaces too: SCHEDFIX2), checks each item,
// and drops invalid items with a warning when the row says unknown_items = drop; otherwise one
// bad item makes the value invalid. The written list is joined with ",".
func checkList(k schema.Key, text string) Result {
	item := strings.TrimSuffix(strings.TrimPrefix(k.Type, "list<"), ">")
	seps := strings.Join(k.Separators, "")
	if seps == "" {
		seps = DefaultSeparators
	}
	var out []string
	var res Result
	for _, raw := range SplitList(text, seps) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		r := checkOne(k, item, raw)
		if !r.OK {
			if k.UnknownItems != "drop" {
				return fail(r.Problems[0].Code)
			}
			res.Problems = append(res.Problems, r.Problems...)
			continue
		}
		if !slices.Contains(out, r.Text) {
			out = append(out, r.Text)
		}
	}
	return finishList(k, item, out, res)
}

func finishList(k schema.Key, item string, out []string, res Result) Result {
	if k.MaxItems > 0 && len(out) > k.MaxItems {
		if k.UnknownItems != "drop" {
			return fail(CodeLength)
		}
		res.Problems = append(res.Problems, Problem{Code: CodeLength, Details: map[string]any{"max": k.MaxItems}})
		out = out[:k.MaxItems]
	}
	if len(out) < k.MinItems {
		return Result{Problems: append(res.Problems, Problem{Code: CodeLength})}
	}
	if item == "enum" {
		out = inAllowedOrder(k.Allowed, out)
	}
	res.Text, res.OK = strings.Join(out, ","), true
	return res
}

func inAllowedOrder(allowed, items []string) []string {
	var out []string
	for _, w := range allowed {
		if slices.Contains(items, w) {
			out = append(out, w)
		}
	}
	return out
}

// DefaultSeparators are a list's read separators when its row names none.
const DefaultSeparators = ",;"

// SplitList splits a list value at any of seps and at white space; empty items are left out.
func SplitList(text, seps string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(seps, r) || unicode.IsSpace(r) })
}
