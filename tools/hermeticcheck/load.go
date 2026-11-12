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
	test    bool   // a _test.go file
	ast     *ast.File
	imports map[string]string // local name -> import path
}

// pkg is the files of one folder.
type pkg struct {
	dir   string // slash path relative to the module root ("." for the root)
	path  string // import path
	files []*file
}

// module is the parsed module: every package folder below the root, without testdata, hidden
// folders and nested modules.
type module struct {
	root  string
	path  string
	fset  *token.FileSet
	pkgs  map[string]*pkg // by import path
	order []string
}

// findRoot walks up from dir to the folder with go.mod and reads its module path.
func findRoot(dir string) (root, modPath string, err error) {
	for d := dir; ; d = filepath.Dir(d) {
		data, rerr := os.ReadFile(filepath.Join(d, "go.mod")) // #nosec G304 -- the module's own go.mod, found by walking up
		if rerr == nil {
			if p := modulePath(data); p != "" {
				return d, p, nil
			}
			return "", "", fmt.Errorf("%s/go.mod has no module line", d)
		}
		if filepath.Dir(d) == d {
			return "", "", errors.New("no go.mod above the current folder")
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

// load parses every package of the module.
func load(root, modPath string) (*module, error) {
	m := &module{root: root, path: modPath, fset: token.NewFileSet(), pkgs: map[string]*pkg{}}
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.IsDir() {
			return nil
		}
		if p != root && skipDir(p, e.Name()) {
			return filepath.SkipDir
		}
		return m.loadDir(p)
	})
	sort.Strings(m.order)
	return m, err
}

func skipDir(p, name string) bool {
	if name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	_, err := os.Stat(filepath.Join(p, "go.mod"))
	return err == nil // a nested module is checked on its own
}

func (m *module) loadDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(m.root, dir)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	ip := m.path
	if rel != "." {
		ip = m.path + "/" + rel
	}
	pk := &pkg{dir: rel, path: ip}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		f, err := m.parseFile(filepath.Join(dir, e.Name()), path.Join(rel, e.Name()))
		if err != nil {
			return err
		}
		pk.files = append(pk.files, f)
	}
	if len(pk.files) > 0 {
		m.pkgs[ip] = pk
		m.order = append(m.order, ip)
	}
	return nil
}

func (m *module) parseFile(full, rel string) (*file, error) {
	af, err := parser.ParseFile(m.fset, full, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", rel, err)
	}
	f := &file{name: rel, test: strings.HasSuffix(rel, "_test.go"), ast: af, imports: map[string]string{}}
	for _, im := range af.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: bad import %s", rel, im.Path.Value)
		}
		name := defaultName(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		f.imports[name] = p
	}
	return f, nil
}

// defaultName is the package name an import gets without a local name: the last element, or
// the one before a major-version element.
func defaultName(p string) string {
	parts := strings.Split(p, "/")
	last := parts[len(parts)-1]
	if len(parts) > 1 && len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == "" {
		return parts[len(parts)-2]
	}
	return last
}

// pkgOf resolves X of a selector X.Sel to the import path it names in f, or "".
func (f *file) pkgOf(e ast.Expr) string {
	id, ok := e.(*ast.Ident)
	if !ok {
		return ""
	}
	return f.imports[id.Name]
}

// selector returns the import path and the name of a qualified identifier pkg.Name.
func (f *file) selector(e ast.Expr) (string, string, bool) {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	p := f.pkgOf(s.X)
	return p, s.Sel.Name, p != ""
}
