package spectree

import (
	"fmt"
	"path"
	"strings"

	"nmb/tools/speccheck/specjson"
)

// Bounds of spec/kinds.json (the maxItems of spec/meta/kinds.schema.json, TestKindsBoundsMatch):
// they are enforced before the registry is used, so a hostile registry cannot make every file
// of the tree compared with millions of folder entries (review round 2, N2).
const (
	MaxKinds   = 64
	MaxFolders = 64
	MaxNames   = 64
	MaxMetas   = 64
	// MaxPattern is the x-maxBytes of a name pattern.
	MaxPattern = 64
)

// CodeKindsBounds refuses a kinds registry over its bounds.
const CodeKindsBounds = "kinds_bounds"

// CheckKindsBounds reports the first bound of spec/kinds.json the decoded registry exceeds, by
// counting only (no folder entry is built).
func CheckKindsBounds(v *specjson.Value) error {
	list := v.Get("kinds")
	if list == nil {
		return nil
	}
	if len(list.Items) > MaxKinds {
		return fmt.Errorf("%d kinds, at most %d", len(list.Items), MaxKinds)
	}
	for i, k := range list.Items {
		fs := k.Get("folders")
		if fs == nil {
			continue
		}
		if len(fs.Items) > MaxFolders {
			return fmt.Errorf("kind %d has %d folders, at most %d", i, len(fs.Items), MaxFolders)
		}
		for j, f := range fs.Items {
			if err := folderBounds(f); err != nil {
				return fmt.Errorf("kind %d folder %d: %w", i, j, err)
			}
		}
	}
	return nil
}

func folderBounds(f *specjson.Value) error {
	if n := f.Get("names"); n != nil {
		if len(n.Items) > MaxNames {
			return fmt.Errorf("%d names, at most %d", len(n.Items), MaxNames)
		}
		for _, it := range n.Items {
			if len(it.Str) > MaxPattern {
				return fmt.Errorf("a name pattern of %d bytes, at most %d", len(it.Str), MaxPattern)
			}
		}
	}
	if m := f.Get("metas"); m != nil && len(m.Items) > MaxMetas {
		return fmt.Errorf("%d metas, at most %d", len(m.Items), MaxMetas)
	}
	return nil
}

// Index answers which folder entries cover a file through maps keyed by folder and name, so a
// lookup costs the depth of the file's folder times the lengths of the name patterns, never
// files times folders times names.
type Index struct {
	exact map[string]*dirEntry // folders without sub, by path
	sub   map[string]*dirEntry // folders with sub, by path
}

// dirEntry holds the patterns of every folder entry of one path.
type dirEntry struct {
	names  map[string]*Coverage
	star   *Coverage
	suffix map[string]*Coverage // "*.json" under ".json"
	lens   map[int]bool         // the lengths of the suffixes
}

// Coverage is what the folder entries that match a file say about it.
type Coverage struct {
	// Covered: at least one entry covers the file.
	Covered bool
	// NonRaw: at least one covering entry is not raw.
	NonRaw bool
	// Metas: the meta-schemas the non-raw covering entries allow.
	Metas map[string]bool
}

func (c *Coverage) merge(o *Coverage) {
	c.Covered = c.Covered || o.Covered
	c.NonRaw = c.NonRaw || o.NonRaw
	for m := range o.Metas {
		c.Metas[m] = true
	}
}

// NewIndex builds the index of the folder entries (bounded by CheckKindsBounds).
func NewIndex(kinds []Kind) *Index {
	ix := &Index{exact: map[string]*dirEntry{}, sub: map[string]*dirEntry{}}
	for _, k := range kinds {
		for _, f := range k.Folders {
			ix.add(f)
		}
	}
	return ix
}

func (ix *Index) add(f Folder) {
	m := ix.exact
	if f.Sub {
		m = ix.sub
	}
	d := m[f.Path]
	if d == nil {
		d = &dirEntry{names: map[string]*Coverage{}, suffix: map[string]*Coverage{}, lens: map[int]bool{}}
		m[f.Path] = d
	}
	own := &Coverage{Covered: true, NonRaw: !f.Raw, Metas: map[string]bool{}}
	if !f.Raw {
		for _, meta := range f.Metas {
			own.Metas[meta] = true
		}
	}
	for _, pat := range f.Names {
		switch {
		case pat == "*":
			d.star = mergeInto(d.star, own)
		case strings.HasPrefix(pat, "*"):
			d.suffix[pat[1:]] = mergeInto(d.suffix[pat[1:]], own)
			d.lens[len(pat)-1] = true
		default:
			d.names[pat] = mergeInto(d.names[pat], own)
		}
	}
}

func mergeInto(c, o *Coverage) *Coverage {
	if c == nil {
		c = &Coverage{Metas: map[string]bool{}}
	}
	c.merge(o)
	return c
}

// Match is what the folder entries that cover one file say about it. It points at the index's
// own coverage of each matching pattern and copies none of it, so a lookup costs the patterns
// that match, never the metas they allow (review round 3, N2).
type Match struct {
	// Covered: at least one entry covers the file.
	Covered bool
	// NonRaw: at least one covering entry is not raw.
	NonRaw bool
	parts  []*Coverage
}

// Allows reports whether a non-raw covering entry allows the meta-schema name.
func (m Match) Allows(meta string) bool {
	for _, c := range m.parts {
		if c.Metas[meta] {
			return true
		}
	}
	return false
}

func (m *Match) add(c *Coverage) {
	if c == nil {
		return
	}
	m.Covered = m.Covered || c.Covered
	m.NonRaw = m.NonRaw || c.NonRaw
	m.parts = append(m.parts, c)
}

// Of returns what the folder entries say about the file at p (Covered false: none covers it).
func (ix *Index) Of(p string) Match {
	var out Match
	if !cleanPath(p) {
		return out
	}
	dir, name := path.Split(p)
	dir = strings.TrimSuffix(dir, "/")
	if d := ix.exact[dir]; d != nil {
		d.match(name, &out)
	}
	for a := dir; ; a = path.Dir(a) {
		if d := ix.sub[a]; d != nil {
			d.match(name, &out)
		}
		if !strings.Contains(a, "/") {
			break
		}
	}
	return out
}

func (d *dirEntry) match(name string, out *Match) {
	out.add(d.names[name])
	out.add(d.star)
	for n := range d.lens {
		if len(name) > n {
			out.add(d.suffix[name[len(name)-n:]])
		}
	}
}
