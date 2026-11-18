package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// pkgSrc is the non-test Go files of one folder of the module.
type pkgSrc struct {
	path    string // import path
	dir     string // the folder on disk
	rels    []string
	files   []*ast.File
	product bool // outside the test bed (internal/testbed/) and the development tools (tools/)
}

// loadModule parses every non-test Go file below root, by folder. Skipped: hidden and "_"
// folders, testdata, vendor, nested modules, and the untracked output folders build/ and dist/
// at the root (git-ignored; the gate keeps its run folders there, with the go command's work
// folders and the tests' temporary folders, which come and go while the check runs).
func loadModule(root, mod string, fset *token.FileSet) (map[string]*pkgSrc, error) {
	pkgs := map[string]*pkgSrc{}
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			return skip(root, p, rel, e.Name())
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		return addFile(pkgs, fset, mod, p, rel)
	})
	return pkgs, err
}

// untracked are the root folders of build output (.gitignore), never part of the tree.
func untracked() []string { return []string{"build", "dist"} }

func skip(root, p, rel, name string) error {
	switch {
	case p == root:
		return nil
	case strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "vendor":
		return filepath.SkipDir
	case !strings.Contains(rel, "/") && slices.Contains(untracked(), rel):
		return filepath.SkipDir
	}
	if _, err := fs.Stat(osFS(p), "go.mod"); err == nil {
		return filepath.SkipDir // a nested module
	}
	return nil
}

func addFile(pkgs map[string]*pkgSrc, fset *token.FileSet, mod, p, rel string) error {
	f, err := parser.ParseFile(fset, p, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", rel, err)
	}
	dir := path.Dir(rel)
	ip := mod
	if dir != "." {
		ip = mod + "/" + dir
	}
	src := pkgs[ip]
	if src == nil {
		product := !strings.HasPrefix(rel, "tools/") && !strings.HasPrefix(rel, "internal/testbed/")
		src = &pkgSrc{path: ip, dir: filepath.Dir(p), product: product}
		pkgs[ip] = src
	}
	src.rels = append(src.rels, rel)
	src.files = append(src.files, f)
	return nil
}

// typer type-checks the module's packages with go/types so that every constant the compiler
// evaluates is known, across packages too. Packages outside the module (the standard library)
// are empty stand-ins: their names are unknown and give type errors, which are ignored; a
// constant of the module never depends on them for its text.
type typer struct {
	fset   *token.FileSet
	pkgs   map[string]*pkgSrc
	done   map[string]*types.Package
	infos  map[string]*types.Info
	fakes  map[string]*types.Package
	busy   map[string]bool
	naming map[types.Object]string // package-level variables whose initial value is a constant text
}

func newTyper(fset *token.FileSet, pkgs map[string]*pkgSrc) *typer {
	t := &typer{fset: fset, pkgs: pkgs, done: map[string]*types.Package{}, infos: map[string]*types.Info{},
		fakes: map[string]*types.Package{}, busy: map[string]bool{}, naming: map[types.Object]string{}}
	paths := make([]string, 0, len(pkgs))
	for p := range pkgs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		t.check(p)
	}
	for _, p := range paths {
		t.constVars(pkgs[p], t.infos[p])
	}
	return t
}

// Import is the importer of go/types: the module's packages are checked from source.
func (t *typer) Import(path string) (*types.Package, error) {
	if _, ok := t.pkgs[path]; ok && !t.busy[path] {
		return t.check(path), nil
	}
	return t.fake(path), nil
}

func (t *typer) check(path string) *types.Package {
	if p, ok := t.done[path]; ok {
		return p
	}
	t.busy[path] = true
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{},
		Defs: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: t, Error: func(error) {}}
	p, _ := conf.Check(path, t.fset, t.pkgs[path].files, info) // errors: the stand-ins, see typer
	t.busy[path] = false
	t.done[path], t.infos[path] = p, info
	return p
}

func versionRe() *regexp.Regexp { return regexp.MustCompile(`^v[0-9]+$`) }

func (t *typer) fake(path string) *types.Package {
	if p, ok := t.fakes[path]; ok {
		return p
	}
	parts := strings.Split(path, "/")
	name := parts[len(parts)-1]
	if len(parts) > 1 && versionRe().MatchString(name) {
		name = parts[len(parts)-2]
	}
	name = strings.NewReplacer(".", "_", "-", "_").Replace(name)
	p := types.NewPackage(path, name)
	p.MarkComplete()
	t.fakes[path] = p
	return p
}

// constVars records the package-level variables whose initial value is a constant text, so a
// use of such a variable in another package counts as that text.
func (t *typer) constVars(src *pkgSrc, info *types.Info) {
	for _, f := range src.files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, s := range g.Specs {
				t.constVarSpec(s.(*ast.ValueSpec), info)
			}
		}
	}
}

func (t *typer) constVarSpec(s *ast.ValueSpec, info *types.Info) {
	if len(s.Values) != len(s.Names) {
		return
	}
	for i, n := range s.Names {
		tv := info.Types[s.Values[i]]
		if obj := info.Defs[n]; obj != nil && tv.Value != nil && tv.Value.Kind() == constant.String {
			t.naming[obj] = constant.StringVal(tv.Value)
		}
	}
}
