package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"nmb/tools/speccheck/modules"
	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specjson"
)

// Codes of the modules check (T-MOD-1..4).
const (
	codeModulesMissing      = "modules_missing"
	codeModulesName         = "modules_name"
	codeModulesPaths        = "modules_paths"
	codeModulesUnregistered = "modules_unregistered"
	codeModulesProver       = "modules_prover"
)

const modulesPath = "spec/modules.json"

// processPackages own no module and may prove register entries (brief F-07 4.5).
func processPackages() []string {
	return []string{"F-00", "F-02", "F-03", "F-05", "F-06", "F-07", "P-11", "P-12", "P-13"}
}

// moduleFindings: the registry's names, the exceptions of each tree, every package of a code tree
// inside a registered module, and every register entry's proving package owning a module or
// being a process package.
func moduleFindings(r *run) []schema.Finding {
	pkgs, out := r.codePackages()
	f := r.tree.ByPath[modulesPath]
	if f == nil || f.Value == nil {
		if len(pkgs) > 0 {
			out = append(out, schema.Finding{Code: codeModulesMissing, File: modulesPath,
				Msg: fmt.Sprintf("no module registry, and %d packages of a code tree need a module (first: %s)", len(pkgs), pkgs[0])})
		}
		return out
	}
	mods, nameFindings := readModules(f.Value)
	out = append(out, nameFindings...)
	rows, rowFindings := r.readRows(mods)
	out = append(out, rowFindings...)
	reg := modules.New(mods, rows)
	for _, p := range pkgs {
		if _, ok := reg.Of(p + "/"); !ok {
			out = append(out, schema.Finding{Code: codeModulesUnregistered, File: p, Msg: "a package of a code tree in no registered module"})
		}
	}
	return append(out, r.proverFindings(mods)...)
}

func moduleName() *regexp.Regexp {
	return regexp.MustCompile(`^[a-z][a-z0-9_]*(/[a-z][a-z0-9_]*)*$`)
}

func readModules(v *specjson.Value) ([]modules.Module, []schema.Finding) {
	var mods []modules.Module
	var out []schema.Finding
	list := v.Get("modules")
	if list == nil {
		return nil, nil
	}
	for i, it := range list.Items {
		m := modules.Module{Name: it.Get("module").Text(), Owner: it.Get("owner").Text(), Kind: it.Get("kind").Text()}
		ptr := specjson.Pointer("modules", fmt.Sprint(i))
		if len(m.Name) > 64 || !moduleName().MatchString(m.Name) {
			out = append(out, schema.Finding{Code: codeModulesName, File: modulesPath, Pointer: ptr + "/module", Msg: fmt.Sprintf("%q is not a module name", m.Name)})
		}
		if !packageID().MatchString(m.Owner) {
			out = append(out, schema.Finding{Code: codeModulesName, File: modulesPath, Pointer: ptr + "/owner", Msg: fmt.Sprintf("owner %q is not a package id", m.Owner)})
		}
		mods = append(mods, m)
	}
	return mods, out
}

// readRows reads each tree's MODULE_PATHS.tsv: a row names a registered module, at most once,
// and only when its path differs from the rule's place (one copy, T-MOD-4).
func (r *run) readRows(mods []modules.Module) (map[string][]modules.Row, []schema.Finding) {
	rows := map[string][]modules.Row{}
	var out []schema.Finding
	for _, t := range modules.Trees() {
		ok, err := r.tree.Repo.Exists(t.Exceptions)
		if err == nil && !ok {
			continue
		}
		var data []byte
		if err == nil {
			data, err = r.tree.Repo.ReadFile(t.Exceptions, 1<<20)
		}
		var list []modules.Row
		if err == nil {
			list, err = modules.ParseRows(data)
		}
		if err != nil {
			out = append(out, schema.Finding{Code: codeModulesPaths, File: t.Exceptions, Msg: err.Error()})
			continue
		}
		rows[t.Name] = list
		out = append(out, rowFindings(t, list, mods)...)
	}
	return rows, out
}

func rowFindings(t modules.Tree, list []modules.Row, mods []modules.Module) []schema.Finding {
	var out []schema.Finding
	seen := map[string]bool{}
	for _, row := range list {
		ptr := fmt.Sprintf("line %d", row.Line)
		i := slices.IndexFunc(mods, func(m modules.Module) bool { return m.Name == row.Module })
		switch {
		case i < 0:
			out = append(out, schema.Finding{Code: codeModulesPaths, File: t.Exceptions, Pointer: ptr, Msg: fmt.Sprintf("module %q is not registered", row.Module)})
		case seen[row.Module]:
			out = append(out, schema.Finding{Code: codeModulesPaths, File: t.Exceptions, Pointer: ptr, Msg: fmt.Sprintf("module %q has a second row", row.Module)})
		case row.Path == modules.RulePath(t, mods[i]):
			out = append(out, schema.Finding{Code: codeModulesPaths, File: t.Exceptions, Pointer: ptr, Msg: fmt.Sprintf("module %q follows the rule; the row holds its path a second time", row.Module)})
		}
		seen[row.Module] = true
	}
	return out
}

// codePackages lists the folders of the code trees that hold source files (outside the exempt
// folders).
func (r *run) codePackages() ([]string, []schema.Finding) {
	var pkgs []string
	var out []schema.Finding
	for _, t := range modules.Trees() {
		for _, root := range uniqueRoots(t) {
			found, err := r.packagesIn(t, root)
			if err != nil {
				out = append(out, schema.Finding{Code: codeModulesUnregistered, File: root, Msg: err.Error()})
			}
			pkgs = append(pkgs, found...)
		}
	}
	slices.Sort(pkgs)
	return slices.Compact(pkgs), out
}

func (r *run) packagesIn(t modules.Tree, root string) ([]string, error) {
	entries, err := r.tree.Repo.Walk(root)
	var pkgs []string
	for _, e := range entries {
		dir := path.Dir(e.Path)
		if slices.Contains(t.Exts, path.Ext(e.Path)) && !exempt(t, dir) {
			pkgs = append(pkgs, dir)
		}
	}
	return pkgs, err
}

func uniqueRoots(t modules.Tree) []string {
	var out []string
	for _, root := range t.Roots {
		if !slices.Contains(out, root) {
			out = append(out, root)
		}
	}
	slices.Sort(out)
	return out
}

func exempt(t modules.Tree, dir string) bool {
	for _, e := range t.Exempt {
		if dir == e || strings.HasPrefix(dir, e+"/") {
			return true
		}
	}
	return false
}

// proverFindings: every register entry's proving package (the first id of its *Package that
// proves it* line) owns a module or is a process package (T-MOD-3).
func (r *run) proverFindings(mods []modules.Module) []schema.Finding {
	data, err := r.tree.Repo.ReadFile("KNOWN_PYTHON_FAULTS.md", maxRegisterBytes)
	if err != nil {
		return []schema.Finding{{Code: codeModulesProver, File: "KNOWN_PYTHON_FAULTS.md", Msg: err.Error()}}
	}
	line := regexp.MustCompile(`(?m)^- Package that proves it: ([A-Z]-[0-9]{2}[a-z]?)`)
	var out []schema.Finding
	lineNo, last := 1, 0
	for _, m := range line.FindAllSubmatchIndex(data, -1) {
		lineNo += strings.Count(string(data[last:m[0]]), "\n")
		last = m[0]
		id := string(data[m[2]:m[3]])
		parent := strings.TrimRight(id, "abcdefghijklmnopqrstuvwxyz")
		owns := slices.ContainsFunc(mods, func(mo modules.Module) bool { return mo.Owner == id || mo.Owner == parent })
		if !owns && !slices.Contains(processPackages(), parent) {
			out = append(out, schema.Finding{Code: codeModulesProver, File: "KNOWN_PYTHON_FAULTS.md", Pointer: fmt.Sprintf("line %d", lineNo),
				Msg: fmt.Sprintf("%s proves this entry and owns no module", id)})
		}
	}
	return out
}
