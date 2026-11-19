// Package spectree loads the spec files of one repository as every spec tool sees them: the
// files under the spec roots (spec/ and the shared root data/countries/, brief F-07 4.11), sorted
// by kinds.json into spec files and content under test, each spec file decoded strictly with
// the meta-schema its $schema names.
package spectree

import (
	"fmt"
	"path"
	"strings"

	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/speclimits"
)

// Roots are the folders counted as the specification: spec/ and data/countries/ (country data
// are a shared root counted as part of the specification, brief F-07 4.11, B9).
func Roots() []string { return []string{"spec", "data/countries"} }

// Codes of the loader.
const (
	CodeLink     = "spec_link"
	CodeOdd      = "spec_odd"
	CodeRead     = "spec_read"
	CodeTopLevel = "top_level_object"
	CodeNoMeta   = "meta_missing"
)

// File is one file under the spec roots.
type File struct {
	Path string
	// Raw is content under test (a fixture, a corpus file): no spec tool parses it.
	Raw bool
	// Value is the decoded file for a .json spec file that decodes; nil otherwise.
	Value *specjson.Value
	// Meta is the repository path of the meta-schema its $schema names ("" without one).
	Meta string
}

// Tree is the loaded spec roots of one repository.
type Tree struct {
	Repo   *specfs.Repo
	Files  []*File
	ByPath map[string]*File
	Kinds  []Kind
	// Index answers which folder entries cover a file (built from Kinds).
	Index *Index
	// KindsErr is set when spec/kinds.json exceeds its bounds: the registry is then not used
	// (Kinds is empty, no file is content under test, every file is decoded; fail closed).
	KindsErr error
	Findings []schema.Finding
}

// Load walks the spec roots, reads spec/kinds.json and every .json spec file.
func Load(repo *specfs.Repo) (*Tree, error) {
	t := &Tree{Repo: repo, ByPath: map[string]*File{}}
	for _, root := range Roots() {
		entries, err := repo.Walk(root)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			t.addEntry(e)
		}
	}
	if kf := t.ByPath[KindsPath]; kf != nil {
		t.decode(kf)
		if kf.Value != nil {
			t.KindsErr = CheckKindsBounds(kf.Value)
			if t.KindsErr == nil {
				t.Kinds = ParseKinds(kf.Value)
			}
		}
	}
	t.Index = NewIndex(t.Kinds)
	for _, f := range t.Files {
		f.Raw = t.isRaw(f.Path)
		if !f.Raw && strings.HasSuffix(f.Path, ".json") && f.Value == nil && f.Path != KindsPath {
			t.decode(f)
		}
	}
	return t, nil
}

func (t *Tree) add(code, file, ptr, msg string) {
	t.Findings = append(t.Findings, schema.Finding{Code: code, File: file, Pointer: ptr, Msg: msg})
}

func (t *Tree) addEntry(e specfs.Entry) {
	switch {
	case e.Link:
		t.add(CodeLink, e.Path, "", "a symbolic link under a spec root is refused")
	case e.Odd:
		t.add(CodeOdd, e.Path, "", "neither a regular file nor a folder, or a name outside the path grammar")
	default:
		f := &File{Path: e.Path}
		t.Files = append(t.Files, f)
		t.ByPath[e.Path] = f
	}
}

// isRaw: a file is content under test when it is covered by folder entries and all of them are
// raw.
func (t *Tree) isRaw(p string) bool {
	c := t.Index.Of(p)
	return c.Covered && !c.NonRaw
}

// decode reads and decodes one file and finds its meta-schema.
func (t *Tree) decode(f *File) {
	data, err := t.Repo.ReadFile(f.Path, speclimits.SpecFileMax)
	if err != nil {
		t.add(CodeRead, f.Path, "", err.Error())
		return
	}
	v, err := specjson.Decode(data, specjson.DefaultLimits())
	if err != nil {
		code := CodeRead
		if e, ok := err.(*specjson.Error); ok {
			code = e.Code
		}
		t.add(code, f.Path, "", err.Error())
		return
	}
	f.Value = v
	f.Meta = t.metaOf(f)
}

// metaOf checks top_level_object (a top-level object whose first member is $schema, O-F04-774)
// and returns the repository path of the meta-schema it names.
func (t *Tree) metaOf(f *File) string {
	v := f.Value
	if v.Kind != specjson.Object || len(v.Members) == 0 || v.Members[0].Name != "$schema" {
		t.add(CodeTopLevel, f.Path, "", "a spec file is a top-level object whose first member is $schema")
		if v.Get("$schema") == nil {
			t.add(CodeNoMeta, f.Path, "", "the file names no meta-schema (F-04.md 1.5: no file without a meta-schema)")
			return ""
		}
	}
	name := v.Get("$schema").Text()
	base := strings.TrimPrefix(name, "meta/")
	if base == name || specfs.CheckPath(name) != nil || strings.Contains(base, "/") || !strings.HasSuffix(base, ".schema.json") {
		t.add(CodeNoMeta, f.Path, "/$schema", fmt.Sprintf("$schema %q is not meta/<kind>.schema.json", name))
		return ""
	}
	return path.Join("spec", name)
}

// Spec returns the decoded spec files (not raw, decoded), sorted by path.
func (t *Tree) Spec() []*File {
	var out []*File
	for _, f := range t.Files {
		if f.Value != nil {
			out = append(out, f)
		}
	}
	return out
}

// Schemas returns the schema documents: files whose $schema is the schema meta-schema.
func (t *Tree) Schemas() map[string]*specjson.Value {
	out := map[string]*specjson.Value{}
	for _, f := range t.Spec() {
		if f.Meta == schema.MetaSchemaPath {
			out[f.Path] = f.Value
		}
	}
	return out
}

// MetaName returns the kind name of a meta-schema path (spec/meta/<name>.schema.json → name).
func MetaName(metaPath string) string {
	return strings.TrimSuffix(strings.TrimPrefix(metaPath, "spec/meta/"), ".schema.json")
}
