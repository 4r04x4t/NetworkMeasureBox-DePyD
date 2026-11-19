// Package modules maps the files of the code trees to the modules of spec/modules.json (roadmap
// 6B.8 point 5, brief F-07 4.5): each tree places a module by one rule of its own, with the
// exceptions in that tree's MODULE_PATHS.tsv, so spec/ holds no tree path. Of is the one function
// that speccheck's modules check and the commit check of tools/conformance.sh (F-07c) use.
package modules

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"

	"nmb/tools/speccheck/specfs"
)

// Module is one entry of spec/modules.json.
type Module struct {
	Name, Owner, Kind string
}

// Kinds of module.
const (
	KindComponent = "component"
	KindPlatform  = "platform"
)

// Tree is the placement rule of one code tree.
type Tree struct {
	Name string
	// Roots gives, per module kind, the folder a module of that kind lives in by the rule.
	Roots map[string]string
	// Exceptions is the tree's file of placements that cannot follow the rule.
	Exceptions string
	// Exempt folders hold packages that belong to no module (the test bed, the build facts).
	Exempt []string
	// Exts are the extensions of the tree's source files.
	Exts []string
}

// Trees are the two code trees: Go now, C from step 2 (its root c/ is proposed by F-07 and fixed
// by X2-01; nothing is written there in step 1).
func Trees() []Tree {
	return []Tree{
		{Name: "go", Roots: map[string]string{KindComponent: "internal", KindPlatform: "platform"},
			Exceptions: "internal/MODULE_PATHS.tsv", Exempt: []string{"internal/testbed", "internal/buildinfo"}, Exts: []string{".go"}},
		{Name: "c", Roots: map[string]string{KindComponent: "c/src", KindPlatform: "c/src"},
			Exceptions: "c/MODULE_PATHS.tsv", Exts: []string{".c", ".h"}},
	}
}

// Row is one placement exception: the module, its path and why it cannot follow the rule.
type Row struct {
	Module, Path, Reason string
	Line                 int
}

// maxRows bounds an exceptions file.
const maxRows = 1000

// ParseRows reads a MODULE_PATHS.tsv: one row per line, "module<TAB>path<TAB>reason", every field
// non-empty; empty lines and lines starting with '#' are skipped.
func ParseRows(data []byte) ([]Row, error) {
	var out []Row
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "" || f[2] == "" || specfs.CheckPath(f[1]) != nil {
			return nil, fmt.Errorf("line %d: want module, path and reason separated by tabs", n)
		}
		if len(out) == maxRows {
			return nil, fmt.Errorf("more than %d rows", maxRows)
		}
		out = append(out, Row{Module: f[0], Path: f[1], Reason: f[2], Line: n})
	}
	return out, sc.Err()
}

// Registry is the modules and the exceptions of every tree.
type Registry struct {
	mods []Module
	rows map[string]map[string]Row
}

// New builds a registry; rows are keyed by tree name. A later row for the same module of a tree
// replaces an earlier one (the check refuses the duplicate).
func New(mods []Module, rows map[string][]Row) *Registry {
	r := &Registry{mods: mods, rows: map[string]map[string]Row{}}
	for tree, list := range rows {
		r.rows[tree] = map[string]Row{}
		for _, row := range list {
			r.rows[tree][row.Module] = row
		}
	}
	return r
}

// RulePath is where the tree's rule places a module.
func RulePath(t Tree, m Module) string { return t.Roots[m.Kind] + "/" + m.Name }

// PathOf returns the path of a module in a tree: its exception row, or the rule's place.
func (r *Registry) PathOf(t Tree, m Module) string {
	if row, ok := r.rows[t.Name][m.Name]; ok {
		return row.Path
	}
	return RulePath(t, m)
}

// Of returns the module a file lies in: of the registered modules whose path in a tree contains
// the file, the one with the longest name, so internal/probe/outage/x.go is in probe/outage, not
// probe.
func (r *Registry) Of(file string) (string, bool) {
	best := ""
	for _, t := range Trees() {
		for _, m := range r.mods {
			if strings.HasPrefix(file, r.PathOf(t, m)+"/") && len(m.Name) > len(best) {
				best = m.Name
			}
		}
	}
	return best, best != ""
}

// Has reports whether a module of that name is registered.
func (r *Registry) Has(name string) bool {
	for _, m := range r.mods {
		if m.Name == name {
			return true
		}
	}
	return false
}
