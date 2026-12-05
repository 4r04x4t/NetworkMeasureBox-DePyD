package spectree

import (
	"path"
	"strconv"
	"strings"

	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/specjson"
)

// KindsPath is the registry of the kinds of spec file (brief F-07 4.6, B1).
const KindsPath = "spec/kinds.json"

// Kind is one entry of spec/kinds.json.
type Kind struct {
	ID      string
	Folders []Folder
}

// Folder is one registered folder of a kind: its path, the package that owns it, the file name
// patterns it holds, the meta-schemas those files may name, whether the files are content under
// test (raw) and whether the folders below it count (sub).
type Folder struct {
	Kind    string
	Path    string
	Owner   string
	Names   []string
	Metas   []string
	Raw     bool
	Sub     bool
	Pointer string
}

// ParseKinds reads the kinds from the decoded registry; members of the wrong type are left out
// here (the meta-schema check reports them).
func ParseKinds(v *specjson.Value) []Kind {
	var out []Kind
	list := v.Get("kinds")
	if list == nil {
		return nil
	}
	for i, k := range list.Items {
		kind := Kind{ID: k.Get("kind").Text()}
		if fs := k.Get("folders"); fs != nil {
			for j, f := range fs.Items {
				kind.Folders = append(kind.Folders, Folder{
					Kind: kind.ID, Path: f.Get("path").Text(), Owner: f.Get("owner").Text(),
					Names: texts(f.Get("names")), Metas: texts(f.Get("metas")),
					Raw: isTrue(f.Get("raw")), Sub: isTrue(f.Get("sub")),
					Pointer: specjson.Pointer("kinds", itoa(i), "folders", itoa(j)),
				})
			}
		}
		out = append(out, kind)
	}
	return out
}

func texts(v *specjson.Value) []string {
	if v == nil {
		return nil
	}
	var out []string
	for _, it := range v.Items {
		out = append(out, it.Text())
	}
	return out
}

func isTrue(v *specjson.Value) bool { return v != nil && v.Kind == specjson.Bool && v.Bool }

func itoa(i int) string { return strconv.Itoa(i) }

// Covers reports whether the folder entry holds the file at p, a clean path (cleanPath).
func (f Folder) Covers(p string) bool {
	if !cleanPath(p) {
		return false
	}
	dir, name := path.Split(p)
	dir = strings.TrimSuffix(dir, "/")
	inside := dir == f.Path || (f.Sub && strings.HasPrefix(dir, f.Path+"/"))
	if !inside {
		return false
	}
	for _, pat := range f.Names {
		if MatchName(pat, name) {
			return true
		}
	}
	return false
}

// MatchName matches a file name against a pattern of spec/kinds.json: the name itself, "*" for
// any name, or "*" followed by the end of a name ("*.schema.json").
func MatchName(pattern, name string) bool {
	switch {
	case pattern == "*":
		return true
	case strings.HasPrefix(pattern, "*"):
		return strings.HasSuffix(name, pattern[1:]) && len(name) > len(pattern)-1
	}
	return pattern == name
}

// ValidPattern reports whether a name pattern has one of the three forms.
func ValidPattern(pattern string) bool {
	rest := strings.TrimPrefix(pattern, "*")
	if rest == "" {
		return pattern == "*"
	}
	return !strings.Contains(rest, "*") && !strings.Contains(rest, "/") && specfs.CheckPath(rest) == nil
}

// cleanPath reports whether p is written in its one clean form ("spec/x/y.json", not
// "spec//x/y.json" or "./spec/x"); any other spelling is covered by no folder, so the folder
// entries and the index, which walks path.Dir, answer alike (gate INT-2d, FuzzKinds).
func cleanPath(p string) bool {
	return p != "" && path.Clean(p) == p
}
