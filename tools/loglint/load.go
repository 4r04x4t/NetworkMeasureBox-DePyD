package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// file is one parsed Go file.
type file struct {
	name    string // slash path relative to the module root
	pkgDir  string // slash path of its folder
	test    bool
	ast     *ast.File
	imports map[string]string // local name -> import path
}

// module is the parsed module: every Go file below the root, without testdata, vendor, hidden
// folders and nested modules.
type module struct {
	root   string
	path   string
	fset   *token.FileSet
	files  []*file
	consts map[string]map[string]string // package folder -> const name -> string value
}

func findRoot(dir string) (string, string, error) {
	for d := dir; ; d = filepath.Dir(d) {
		data, err := os.ReadFile(filepath.Join(d, "go.mod")) // #nosec G304 -- the module's own go.mod, found by walking up
		if err == nil {
			if p := modulePath(data); p != "" {
				return d, p, nil
			}
			return "", "", fmt.Errorf("%s/go.mod has no module line", d)
		}
		if filepath.Dir(d) == d {
			return "", "", errors.New("no go.mod above the folder")
		}
	}
}

func modulePath(gomod []byte) string {
	for _, line := range strings.Split(string(gomod), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return f[1]
		}
	}
	return ""
}

// open loads the module at dir; modPath overrides the module path (the tests' own module).
func open(dir, modPath string) (*module, error) {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := abs
	if modPath == "" {
		if root, modPath, err = findRoot(abs); err != nil {
			return nil, err
		}
	}
	m := &module{root: root, path: modPath, fset: token.NewFileSet(), consts: map[string]map[string]string{}}
	err = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if p != root && skipDir(p, e.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(e.Name(), ".go") {
			return nil
		}
		return m.parse(p)
	})
	sort.Slice(m.files, func(i, j int) bool { return m.files[i].name < m.files[j].name })
	return m, err
}

func skipDir(p, name string) bool {
	if name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	_, err := os.Stat(filepath.Join(p, "go.mod"))
	return err == nil
}

func (m *module) parse(full string) error {
	rel, err := filepath.Rel(m.root, full)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	af, err := parser.ParseFile(m.fset, full, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", rel, err)
	}
	f := &file{name: rel, pkgDir: path.Dir(rel), test: strings.HasSuffix(rel, "_test.go"), ast: af,
		imports: map[string]string{}}
	for _, im := range af.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			return fmt.Errorf("%s: bad import %s", rel, im.Path.Value)
		}
		name := path.Base(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		f.imports[name] = p
	}
	m.files = append(m.files, f)
	m.collectConsts(f)
	return nil
}

// collectConsts keeps the package's string constants (event codes given by name).
func (m *module) collectConsts(f *file) {
	cs := m.consts[f.pkgDir]
	if cs == nil {
		cs = map[string]string{}
		m.consts[f.pkgDir] = cs
	}
	for _, d := range f.ast.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			addConsts(cs, s.(*ast.ValueSpec))
		}
	}
}

func addConsts(cs map[string]string, vs *ast.ValueSpec) {
	for i, n := range vs.Names {
		if i >= len(vs.Values) {
			continue
		}
		if v, ok := stringLit(vs.Values[i]); ok {
			cs[n.Name] = v
		}
	}
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// pkgDirOf is the folder of an import path of this module.
func (m *module) pkgDirOf(importPath string) (string, bool) {
	if importPath == m.path {
		return ".", true
	}
	rel, ok := strings.CutPrefix(importPath, m.path+"/")
	return rel, ok
}
