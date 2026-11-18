package keysgen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// goField is one field of a generated section struct: an active key with its Go type.
type goField struct {
	key      NamedKey
	name     string
	typ      string
	enumType string // the enum type of an enum key or of a list<enum> key's items
}

func fieldOf(k NamedKey) goField {
	f := goField{key: k, name: GoName(k.Key)}
	base, item := SplitType(k.Row.Type)
	switch {
	case k.Row.Class == "secret":
		f.typ = "Secret"
	case base == "int" && (k.Row.EmptyAllowed || len(k.Row.Alternatives) > 0):
		f.typ = "OptInt"
	case base == "enum":
		f.enumType = GoName(k.Section) + GoName(k.Key)
		f.typ = f.enumType
	case base == "list":
		f.typ, f.enumType = listField(k, item)
	default:
		f.typ = scalarGoType(base)
	}
	return f
}

// scalarGoType is the Go type of a single value of a base type that is no enum, list or secret.
func scalarGoType(base string) string {
	switch base {
	case "bool":
		return "bool"
	case "int", "port":
		return "int64"
	case "float":
		return "float64"
	}
	return "string"
}

// listField is the Go type of a list<item> key and, for list<enum>, its item enum type.
func listField(k NamedKey, item string) (typ, enumType string) {
	switch item {
	case "enum":
		enumType = GoName(k.Section) + GoName(k.Key) + "Item"
		return "[]" + enumType, enumType
	case "port", "chat_id":
		return "[]int64", ""
	}
	return "[]string", ""
}

// sectionFields groups the fields of the active keys by section, in section order.
func sectionFields(s *Spec) ([]string, map[string][]goField) {
	var order []string
	out := map[string][]goField{}
	for _, sec := range s.Sections {
		if sec.Row.Status == "known" {
			order = append(order, sec.Name)
		}
	}
	for _, k := range s.Keys {
		if k.Row.Status == "active" {
			out[k.Section] = append(out[k.Section], fieldOf(k))
		}
	}
	return order, out
}

func emitSettings(b *strings.Builder, s *Spec) error {
	order, fields := sectionFields(s)
	consts := map[string]bool{}
	for _, sec := range order {
		for _, f := range fields[sec] {
			if err := emitEnum(b, f, consts); err != nil {
				return err
			}
		}
	}
	b.WriteString("// Settings holds the effective value of every active key, one struct per section.\ntype Settings struct {\n")
	for _, sec := range order {
		fmt.Fprintf(b, "%s %s\n", GoName(sec), GoName(sec))
	}
	b.WriteString("}\n\n")
	for _, sec := range order {
		fmt.Fprintf(b, "// %s holds the active keys of [%s].\ntype %s struct {\n", GoName(sec), sec, GoName(sec))
		for _, f := range fields[sec] {
			fmt.Fprintf(b, "%s %s // %s\n", f.name, f.typ, f.key.Name)
		}
		b.WriteString("}\n\n")
	}
	return emitDefaults(b, order, fields)
}

func emitEnum(b *strings.Builder, f goField, consts map[string]bool) error {
	if f.enumType == "" {
		return nil
	}
	fmt.Fprintf(b, "// %s is a word of %s.\ntype %s string\n\n// The words of %s.\nconst (\n",
		f.enumType, f.key.Name, f.enumType, f.key.Name)
	words := slices.Clone(f.key.Row.Allowed)
	if f.key.Row.EmptyAllowed && f.key.Row.Type == "enum" {
		words = append([]string{""}, words...)
	}
	for _, w := range words {
		name := enumConst(f.enumType, w)
		if consts[name] {
			return fmt.Errorf("keys.json: %s: the Go name %s is used twice", f.key.Name, name)
		}
		consts[name] = true
		fmt.Fprintf(b, "%s %s = %s\n", name, f.enumType, strconv.Quote(w))
	}
	b.WriteString(")\n\n")
	return nil
}

func enumConst(typ, word string) string {
	if word == "" {
		return typ + "Unset"
	}
	return typ + GoName(word)
}

// emitDefaults writes Defaults(): every active key's default as its typed value; a generated or
// detected key and a secret have the zero value (no effective value, F-04a 3.5.27).
func emitDefaults(b *strings.Builder, order []string, fields map[string][]goField) error {
	b.WriteString("// Defaults returns the effective values of a missing file (F-04a 3.4.2): every key's default.\n")
	b.WriteString("//\n//nmb:allow-long generated: one line per key\nfunc Defaults() Settings {\n\treturn Settings{\n")
	for _, sec := range order {
		fmt.Fprintf(b, "%s: %s{\n", GoName(sec), GoName(sec))
		for _, f := range fields[sec] {
			v, err := defaultExpr(f)
			if err != nil {
				return fmt.Errorf("keys.json: %s: default: %w", f.key.Name, err)
			}
			if v != "" {
				fmt.Fprintf(b, "%s: %s,\n", f.name, v)
			}
		}
		b.WriteString("},\n")
	}
	b.WriteString("}\n}\n")
	return nil
}

// defaultExpr is the Go expression of a field's default, or "" for the zero value.
func defaultExpr(f goField) (string, error) {
	r := f.key.Row
	if r.Default == nil {
		return "", nil
	}
	if f.typ == "OptInt" && isAlternative(r, *r.Default) {
		return "", nil // every alternative of an int key means "not a number" (OptInt unset)
	}
	text := meaning(r, *r.Default)
	if f.typ == "Secret" {
		if text != "" {
			return "", fmt.Errorf("a secret has no default value")
		}
		return "", nil
	}
	if text == "" && f.typ != "bool" && f.typ != "int64" && f.typ != "float64" {
		return "", nil
	}
	return typedExpr(f, text)
}

func isAlternative(r KeyRow, text string) bool {
	for _, a := range r.Alternatives {
		if a.Word == text {
			return true
		}
	}
	return false
}

// meaning maps a default that is an alternative word to the value it means.
func meaning(r KeyRow, text string) string {
	for _, a := range r.Alternatives {
		if a.Word == text {
			return a.Means
		}
	}
	return text
}

func typedExpr(f goField, text string) (string, error) {
	switch f.typ {
	case "bool":
		return boolExpr(text)
	case "int64", "OptInt":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return "", err
		}
		if f.typ == "OptInt" {
			return fmt.Sprintf("OptInt{Value: %d, Set: true}", n), nil
		}
		return strconv.FormatInt(n, 10), nil
	case "float64":
		v, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	case "string":
		return strconv.Quote(text), nil
	}
	return listOrEnumExpr(f, text)
}

func boolExpr(text string) (string, error) {
	if text != "true" && text != "false" {
		return "", fmt.Errorf("%q is not the written form of a bool", text)
	}
	return text, nil
}

func listOrEnumExpr(f goField, text string) (string, error) {
	if !strings.HasPrefix(f.typ, "[]") {
		if !slices.Contains(f.key.Row.Allowed, text) {
			return "", fmt.Errorf("%q is not an allowed word", text)
		}
		return enumConst(f.enumType, text), nil
	}
	items := strings.Split(text, ",")
	out := make([]string, len(items))
	for i, it := range items {
		switch {
		case f.enumType != "":
			if !slices.Contains(f.key.Row.Allowed, it) {
				return "", fmt.Errorf("item %q is not an allowed word", it)
			}
			out[i] = enumConst(f.enumType, it)
		case f.typ == "[]int64":
			if _, err := strconv.ParseInt(it, 10, 64); err != nil {
				return "", err
			}
			out[i] = it
		default:
			out[i] = strconv.Quote(it)
		}
	}
	return f.typ + "{" + strings.Join(out, ", ") + "}", nil
}
