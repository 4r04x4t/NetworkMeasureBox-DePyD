package main

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"nmb/tools/speccheck/specjson"
)

// goName makes an exported Go name from a registry name of the grammar
// [a-z][a-z0-9_]*(.[a-z][a-z0-9_]*)*: every part between '_' and '.' capitalised (ref_depth →
// RefDepth). Any other name is refused, so no spec string becomes code; a Go keyword cannot come
// out, because the result starts with an upper-case letter.
func goName(name string) (string, error) {
	if !regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`).MatchString(name) || len(name) > 64 {
		return "", fmt.Errorf("%s is not a registry name of the grammar [a-z][a-z0-9_]*, parts joined by '.'", strconv.Quote(name))
	}
	var b strings.Builder
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '.' }) {
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return b.String(), nil
}

// names refuses a second declaration of one Go name in a file.
type names map[string]string

func (n names) add(ident, from string) error {
	if prev, dup := n[ident]; dup {
		return fmt.Errorf("%s and %s give the same Go name %s", prev, from, ident)
	}
	n[ident] = from
	return nil
}

// genLimits writes one constant per row of each limits file ({limits: [{name, value, unit}]},
// meta-schema meta-limits; F-07b's spec/vectors/limits.json takes the same rows).
func genLimits(o Output, in []Input) (string, error) {
	var b strings.Builder
	seen := names{}
	b.WriteString("// Limits of the input files.\nconst (\n")
	for _, i := range in {
		rows := i.Value.Get("limits")
		if rows == nil || rows.Kind != specjson.Array {
			return "", fmt.Errorf("%s has no limits list", i.Path)
		}
		for _, row := range rows.Items {
			name, unit, v := row.Get("name").Text(), row.Get("unit").Text(), row.Get("value")
			ident, err := goName(name)
			if err != nil {
				return "", fmt.Errorf("%s: %w", i.Path, err)
			}
			if v == nil || !v.IsInt {
				return "", fmt.Errorf("%s: limit %s has no integer value", i.Path, strconv.Quote(name))
			}
			if err := seen.add(ident, strconv.Quote(name)); err != nil {
				return "", fmt.Errorf("%s: %w", i.Path, err)
			}
			fmt.Fprintf(&b, "\t// %s is %s of %s, unit %s.\n\t%s = %d\n", ident, strconv.Quote(name), i.Path, strconv.Quote(unit), ident, v.Int)
		}
	}
	b.WriteString(")\n")
	return b.String(), nil
}

// genCodes writes, per code list (spec/codes/<list>.json, values[].value with an optional key
// segment), one constant per value, a function with every value in the file's order and a test
// of membership. The Go name of a value comes from its key segment, or from the value where it
// fits the key grammar; the value itself is a quoted string.
func genCodes(o Output, in []Input) (string, error) {
	var b strings.Builder
	seen := names{}
	for _, i := range in {
		list := strings.TrimSuffix(path.Base(i.Path), ".json")
		prefix, err := goName(list)
		if err != nil {
			return "", fmt.Errorf("%s: %w", i.Path, err)
		}
		for _, fn := range []string{prefix + "Values", "Is" + prefix} {
			if err := seen.add(fn, i.Path); err != nil {
				return "", err
			}
		}
		consts, err := codeConsts(i, prefix, seen)
		if err != nil {
			return "", err
		}
		writeCodes(&b, i.Path, prefix, consts)
	}
	return b.String(), nil
}

type codeConst struct{ ident, value, desc string }

func codeConsts(i Input, prefix string, seen names) ([]codeConst, error) {
	vals := i.Value.Get("values")
	if vals == nil || vals.Kind != specjson.Array || len(vals.Items) == 0 {
		return nil, fmt.Errorf("%s has no values list", i.Path)
	}
	var out []codeConst
	values := map[string]bool{}
	for _, it := range vals.Items {
		value, key := it.Get("value"), it.Get("key").Text()
		if value == nil || value.Kind != specjson.String {
			return nil, fmt.Errorf("%s: a value without its string value", i.Path)
		}
		if values[value.Str] {
			return nil, fmt.Errorf("%s: value %s twice", i.Path, strconv.Quote(value.Str))
		}
		values[value.Str] = true
		if key == "" {
			key = value.Str
		}
		suffix, err := goName(key)
		if err != nil {
			return nil, fmt.Errorf("%s: value %s needs a key segment: %w", i.Path, strconv.Quote(value.Str), err)
		}
		if err := seen.add(prefix+suffix, strconv.Quote(value.Str)); err != nil {
			return nil, fmt.Errorf("%s: %w", i.Path, err)
		}
		out = append(out, codeConst{ident: prefix + suffix, value: value.Str, desc: it.Get("desc").Text()})
	}
	return out, nil
}

func writeCodes(b *strings.Builder, file, prefix string, consts []codeConst) {
	fmt.Fprintf(b, "// Values of the code list %s.\nconst (\n", file)
	var idents []string
	for _, c := range consts {
		if c.desc != "" {
			fmt.Fprintf(b, "\t// %s: %s\n", c.ident, strconv.Quote(c.desc))
		}
		fmt.Fprintf(b, "\t%s = %s\n", c.ident, strconv.Quote(c.value))
		idents = append(idents, c.ident)
	}
	b.WriteString(")\n\n")
	fmt.Fprintf(b, "// %sValues returns every value of %s, in the file's order.\n", prefix, file)
	fmt.Fprintf(b, "func %sValues() []string {\n\treturn []string{%s}\n}\n\n", prefix, strings.Join(idents, ", "))
	fmt.Fprintf(b, "// Is%s reports whether s is a value of %s.\n", prefix, file)
	fmt.Fprintf(b, "func Is%s(s string) bool {\n\tswitch s {\n\tcase %s:\n\t\treturn true\n\t}\n\treturn false\n}\n\n", prefix, strings.Join(idents, ", "))
}

// genModules writes the module registry (spec/modules.json) as a table: name, owner and kind of
// every module, in the file's order (sorted by name, x-sort-by).
func genModules(o Output, in []Input) (string, error) {
	if len(in) != 1 {
		return "", fmt.Errorf("the modules generator reads spec/modules.json alone")
	}
	mods := in[0].Value.Get("modules")
	if mods == nil || mods.Kind != specjson.Array {
		return "", fmt.Errorf("%s has no modules list", in[0].Path)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "// Module is one entry of %s.\ntype Module struct {\n\tName, Owner, Kind string\n}\n\n", in[0].Path)
	fmt.Fprintf(&b, "// Modules returns every module of %s, sorted by name.\nfunc Modules() []Module {\n\treturn []Module{\n", in[0].Path)
	for _, m := range mods.Items {
		name, owner, kind := m.Get("module"), m.Get("owner"), m.Get("kind")
		if name == nil || owner == nil || kind == nil {
			return "", fmt.Errorf("%s: a module without module, owner or kind", in[0].Path)
		}
		if d := m.Get("desc").Text(); d != "" {
			fmt.Fprintf(&b, "\t\t// %s\n", strconv.Quote(d))
		}
		fmt.Fprintf(&b, "\t\t{Name: %s, Owner: %s, Kind: %s},\n", strconv.Quote(name.Text()), strconv.Quote(owner.Text()), strconv.Quote(kind.Text()))
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
}
