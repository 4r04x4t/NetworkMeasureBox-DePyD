package sandbox

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// productSources parses the non-test files of this package.
func productSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = f
	}
	return files
}

// builtWith lists, for one function, the types among Proof and Outcome it builds with a state
// (a composite literal with a field), and whether it reads the environment.
func builtWith(fn *ast.FuncDecl) (types []string, readsEnv bool) {
	ast.Inspect(fn, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Getenv" || sel.Sel.Name == "Environ") {
			readsEnv = true
		}
		lit, ok := n.(*ast.CompositeLit)
		if !ok || len(lit.Elts) == 0 {
			return true
		}
		if id, ok := lit.Type.(*ast.Ident); ok && (id.Name == "Proof" || id.Name == "Outcome") {
			types = append(types, id.Name)
		}
		return true
	})
	return types, readsEnv
}

// forbiddenImport: packages through which a variable, a flag or a file could reach Require.
func forbiddenImport(path string) bool {
	return path == `"os"` || path == `"flag"` || path == `"io"` || path == `"reflect"`
}

// RT-1043b1, second check finding 1: what the tests of cmd/nmbd and internal/routerd cannot
// catch is a change inside this package, so its own shape is held here. Nothing in it reads
// the environment, the command line or a file (no variable or file can make Require give a
// proof), the only function that builds a Proof with a state is Require, and the only one
// that builds an Outcome with a state is Install (its three returns).
func TestOnlyRequireMakesAProof(t *testing.T) {
	var makers []string
	for name, f := range productSources(t) {
		for _, im := range f.Imports {
			if forbiddenImport(im.Path.Value) {
				t.Errorf("%s imports %s", name, im.Path.Value)
			}
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			types, readsEnv := builtWith(fn)
			if readsEnv {
				t.Errorf("%s: func %s reads the environment", name, fn.Name.Name)
			}
			for _, typ := range types {
				makers = append(makers, fn.Name.Name+" builds "+typ)
			}
		}
	}
	want := "Install builds Outcome, Install builds Outcome, Install builds Outcome, Require builds Proof"
	sort.Strings(makers)
	if got := strings.Join(makers, ", "); got != want {
		t.Errorf("functions that build a Proof or an Outcome with a state:\n  %s\nwant\n  %s", got, want)
	}
}
