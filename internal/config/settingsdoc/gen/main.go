// Command gen writes settingsdoc's catalog_gen.go from spec/config/keys.json and the general web
// UI's texts (web/general/i18n/<lang>.json), after checking that every active key and its section
// has a label and a help text in each of the 11 languages (C-06) and that no text of a key that
// is gone is left behind. -check compares with the committed file instead of writing it (exit 1
// when it is stale or a check fails), so the page and the CLI cannot drift from the spec.
//
// Usage (from internal/config/settingsdoc): go run ./gen [-check]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Languages of C-06, in the order of the UI's language menu; the file of pt-br is pt_br.json.
var languages = []string{"en", "hu", "de", "fr", "uk", "ro", "it", "es", "pt", "pt_br", "zh"}

// Text limits, in characters.
const (
	maxLabel   = 80
	maxHelp    = 400
	docPrefix  = "config."
	statusLive = "active"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	spec := fs.String("spec", "../../../spec/config/keys.json", "the key table")
	i18n := fs.String("i18n", "../../../web/general/i18n", "the UI's text folder")
	out := fs.String("out", "catalog_gen.go", "the generated file")
	check := fs.Bool("check", false, "compare with -out instead of writing it")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return 2
	}
	src, findings, err := Generate(*spec, *i18n)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "settingsdoc/gen: %v\n", err)
		return 2
	}
	for _, f := range findings {
		_, _ = fmt.Fprintf(stderr, "settingsdoc/gen: %s\n", f)
	}
	if len(findings) > 0 {
		return 1
	}
	if *check {
		have, err := os.ReadFile(*out)
		if err != nil || !bytes.Equal(have, src) {
			_, _ = fmt.Fprintf(stderr, "settingsdoc/gen: %s is stale: run go generate in internal/config/settingsdoc\n", *out)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "settingsdoc/gen: up to date")
		return 0
	}
	if err := os.WriteFile(*out, src, 0o644); err != nil { // #nosec G306 -- a source file of the repository
		_, _ = fmt.Fprintf(stderr, "settingsdoc/gen: %v\n", err)
		return 2
	}
	return 0
}

// row is what the generator takes of one key of keys.json.
type row struct {
	Status string `json:"status"`
	Doc    string `json:"doc"`
}

// doc is one generated entry.
type doc struct{ name, label, help string }

// Generate is the file's text and the findings of the checks (none: the text is good).
func Generate(specPath, i18nDir string) ([]byte, []string, error) {
	keys, err := readKeys(specPath)
	if err != nil {
		return nil, nil, err
	}
	texts := map[string]map[string]string{}
	for _, lang := range languages {
		m, err := readTexts(filepath.Join(i18nDir, lang+".json"))
		if err != nil {
			return nil, nil, err
		}
		texts[lang] = m
	}
	want, keyDocs, secDocs, findings := expected(keys)
	for _, lang := range languages {
		findings = append(findings, checkLang(lang, texts[lang], want)...)
	}
	en := texts["en"]
	for i := range keyDocs {
		keyDocs[i].label, keyDocs[i].help = en[keyDocs[i].name+".label"], en[keyDocs[i].name+".help"]
	}
	for i := range secDocs {
		secDocs[i].label = en[secDocs[i].name+".label"]
	}
	src, err := render(keyDocs, secDocs)
	return src, findings, err
}

func readKeys(path string) (map[string]row, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- the repository's own spec file
	if err != nil {
		return nil, err
	}
	var spec struct {
		Keys map[string]row `json:"keys"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return spec.Keys, nil
}

func readTexts(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- the repository's own text file
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// expected is the set of text keys every language must have (name -> label limit), the key docs
// and the section docs in name order, and findings of the key table itself.
func expected(keys map[string]row) (map[string]int, []doc, []doc, []string) {
	want := map[string]int{}
	var keyDocs, secDocs []doc
	var findings []string
	sections := map[string]bool{}
	for _, name := range sortedKeys(keys) {
		r := keys[name]
		if r.Status != statusLive {
			continue
		}
		if r.Doc != docPrefix+name {
			findings = append(findings, name+": doc is "+strconv.Quote(r.Doc)+", want "+strconv.Quote(docPrefix+name))
			continue
		}
		want[r.Doc+".label"], want[r.Doc+".help"] = maxLabel, maxHelp
		keyDocs = append(keyDocs, doc{name: r.Doc})
		sections[strings.SplitN(name, ".", 2)[0]] = true
	}
	for _, sec := range sortedKeys(sections) {
		want[docPrefix+sec+".label"] = maxLabel
		secDocs = append(secDocs, doc{name: docPrefix + sec})
	}
	return want, keyDocs, secDocs, findings
}

// checkLang: every wanted text there and good, and no config.* text that is not wanted.
func checkLang(lang string, m map[string]string, want map[string]int) []string {
	var out []string
	for _, k := range sortedKeys(want) {
		v, ok := m[k]
		switch {
		case !ok || strings.TrimSpace(v) == "":
			out = append(out, lang+": missing "+k)
		case strings.ContainsAny(v, "{}\n\r\t<>"):
			out = append(out, lang+": "+k+" holds a brace, a tag or a line break")
		case utf8.RuneCountInString(v) > want[k]:
			out = append(out, lang+": "+k+" is longer than "+strconv.Itoa(want[k])+" characters")
		}
	}
	for _, k := range sortedKeys(m) {
		if strings.HasPrefix(k, docPrefix) && want[k] == 0 {
			out = append(out, lang+": "+k+" belongs to no active key or section")
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func render(keyDocs, secDocs []doc) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by internal/config/settingsdoc/gen from spec/config/keys.json and\n")
	b.WriteString("// web/general/i18n/en.json. DO NOT EDIT.\n\n//go:build !router\n\npackage settingsdoc\n\n")
	b.WriteString("// keyDocs are the English label and help of every active key, in name order.\n")
	writeDocs(&b, "keyDocs", keyDocs)
	b.WriteString("\n// sectionDocs are the English headings of the sections of the active keys.\n")
	writeDocs(&b, "sectionDocs", slices.Clone(secDocs))
	return format.Source(b.Bytes())
}

func writeDocs(b *bytes.Buffer, name string, docs []doc) {
	fmt.Fprintf(b, "var %s = [...]Doc{\n", name)
	for _, d := range docs {
		fmt.Fprintf(b, "\t{Name: %q, Label: %q, Help: %q},\n", strings.TrimPrefix(d.name, docPrefix), d.label, d.help)
	}
	b.WriteString("}\n")
}
