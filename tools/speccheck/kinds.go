package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/spectree"
)

// Codes of the kinds check.
const (
	codeKindsMissing   = "kinds_missing"
	codeKindsNoMeta    = "kinds_meta_none"
	codeKindsCountries = "kinds_countries"
	codeKindsPath      = "kinds_path"
	codeKindsPattern   = "kinds_pattern"
	codeKindsOwner     = "kinds_owner"
	codeKindsUncovered = "kinds_uncovered"
	codeKindsMeta      = "kinds_meta"
)

// requiredKinds are the kinds of roadmap 6B.8 point 1 (DEPYTHONIZATION_ROADMAP.md@ad3758c:921):
// the configuration keys and their checks, the database schema and file formats, the API routes
// and their answers, the CSV columns, the status, verdict and setup codes, the protocol details,
// the size and time limits, the texts in all languages and the country data (T-KIND-1).
func requiredKinds() []string {
	return []string{"api", "codes", "config", "countries", "csv", "formats", "limits", "protocols", "texts"}
}

// The country data kind has its two folders (brief F-07 4.11): the format and meta-schemas, and
// the files of the shared root.
func countryFolders() []string { return []string{"data/countries", "spec/countries"} }

// kindFindings: the kinds registry names every kind of 6B.8 point 1 with a folder, an owner and
// a meta-schema; every file under the spec roots belongs to a kind; every spec file names a
// meta-schema its folder allows (T-KIND-1, T-KIND-2).
func kindFindings(r *run) []schema.Finding {
	t := r.tree
	if t.ByPath[spectree.KindsPath] == nil {
		return []schema.Finding{{Code: codeKindsMissing, File: spectree.KindsPath, Msg: "the kinds registry does not exist"}}
	}
	if t.KindsErr != nil {
		return []schema.Finding{{Code: spectree.CodeKindsBounds, File: spectree.KindsPath, Pointer: "/kinds",
			Msg: "the kinds registry exceeds its bounds and is not used: " + t.KindsErr.Error()}}
	}
	out := registryFindings(t.Kinds)
	for _, f := range t.Files {
		out = append(out, fileKindFindings(t, f)...)
	}
	r.notes = append(r.notes, plannedMetas(t)...)
	return out
}

func registryFindings(kinds []spectree.Kind) []schema.Finding {
	var out []schema.Finding
	add := func(code, ptr, msg string) {
		out = append(out, schema.Finding{Code: code, File: spectree.KindsPath, Pointer: ptr, Msg: msg})
	}
	byID := map[string]spectree.Kind{}
	for _, k := range kinds {
		byID[k.ID] = k
		for _, f := range k.Folders {
			folderForms(f, add)
		}
	}
	for _, id := range requiredKinds() {
		k, ok := byID[id]
		if !ok {
			add(codeKindsMissing, "/kinds", fmt.Sprintf("kind %q of roadmap 6B.8 point 1 is not registered", id))
			continue
		}
		if !slices.ContainsFunc(k.Folders, func(f spectree.Folder) bool { return len(f.Metas) > 0 }) {
			add(codeKindsNoMeta, "/kinds", fmt.Sprintf("kind %q names no meta-schema", id))
		}
	}
	var paths []string
	for _, f := range byID["countries"].Folders {
		paths = append(paths, f.Path)
	}
	for _, want := range countryFolders() {
		if !slices.Contains(paths, want) {
			add(codeKindsCountries, "/kinds", "the country data kind registers "+want)
		}
	}
	return out
}

// folderForms checks one folder entry: a path under a spec root, name patterns of the three
// forms, an owner of the package-id grammar.
func folderForms(f spectree.Folder, add func(code, ptr, msg string)) {
	under := false
	for _, root := range spectree.Roots() {
		under = under || f.Path == root || strings.HasPrefix(f.Path, root+"/")
	}
	if !under || specfs.CheckPath(f.Path) != nil {
		add(codeKindsPath, f.Pointer+"/path", fmt.Sprintf("%q is not a folder under a spec root", f.Path))
	}
	for _, n := range f.Names {
		if !spectree.ValidPattern(n) {
			add(codeKindsPattern, f.Pointer+"/names", fmt.Sprintf("name pattern %q is not a name, * or *<end of a name>", n))
		}
	}
	if !packageID().MatchString(f.Owner) {
		add(codeKindsOwner, f.Pointer+"/owner", fmt.Sprintf("owner %q is not a package id", f.Owner))
	}
}

// packageID is the grammar of a work package id (C-01, F-04a, S-13).
func packageID() *regexp.Regexp { return regexp.MustCompile(`^[A-Z]-[0-9]{2}[a-z]?$`) }

// fileKindFindings: the file is covered by a folder entry, and a spec file's meta-schema is one
// of the metas of a non-raw entry that covers it.
func fileKindFindings(t *spectree.Tree, f *spectree.File) []schema.Finding {
	c := t.Index.Of(f.Path)
	if !c.Covered {
		return []schema.Finding{{Code: codeKindsUncovered, File: f.Path, Msg: "no kind of spec/kinds.json covers this file"}}
	}
	if f.Raw || f.Meta == "" {
		return nil
	}
	name := spectree.MetaName(f.Meta)
	if c.Allows(name) {
		return nil
	}
	return []schema.Finding{{Code: codeKindsMeta, File: f.Path, Pointer: "/$schema",
		Msg: fmt.Sprintf("meta-schema %q is not one its folder's kind allows", name)}}
}

// plannedMetas: meta-schemas the registry names that are not written yet (allowed while no file
// names them; a file that names one fails the schema check).
func plannedMetas(t *spectree.Tree) []string {
	var missing []string
	for _, k := range t.Kinds {
		for _, f := range k.Folders {
			missing = append(missing, slices.DeleteFunc(slices.Clone(f.Metas), func(m string) bool {
				return t.ByPath["spec/meta/"+m+".schema.json"] != nil
			})...)
		}
	}
	slices.Sort(missing)
	missing = slices.Compact(missing)
	if len(missing) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("kinds: %d meta-schemas named and not written yet: %s", len(missing), strings.Join(missing, ", "))}
}
