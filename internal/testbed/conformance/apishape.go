package conformance

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// APIShape lists the exported declarations of the Go package in dir (its non-test files), one
// line each, sorted: the shape a contract package keeps (F-04d T-CLK-1, "API shape check"). A
// contract package's test compares it with the contract's list, so a changed name, field or
// signature fails that test instead of passing silently (KF-0074). Parameter and result names
// are left out; unexported struct fields show as one "(unexported)" entry.
func APIShape(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("conformance: %w", err)
	}
	fset := token.NewFileSet()
	var out []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("conformance: %w", err)
		}
		for _, d := range f.Decls {
			out = append(out, declShape(fset, d)...)
		}
	}
	sort.Strings(out)
	return out, nil
}

func declShape(fset *token.FileSet, d ast.Decl) []string {
	switch x := d.(type) {
	case *ast.FuncDecl:
		if !x.Name.IsExported() || (x.Recv != nil && !recvExported(x.Recv)) {
			return nil
		}
		recv := ""
		if x.Recv != nil {
			recv = "(" + expr(fset, x.Recv.List[0].Type) + ") "
		}
		return []string{"func " + recv + x.Name.Name + signature(fset, x.Type)}
	case *ast.GenDecl:
		return genShape(fset, x)
	}
	return nil
}

func recvExported(fl *ast.FieldList) bool {
	t := fl.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	id, ok := t.(*ast.Ident)
	return ok && id.IsExported()
}

func genShape(fset *token.FileSet, g *ast.GenDecl) []string {
	var out []string
	for _, s := range g.Specs {
		switch x := s.(type) {
		case *ast.TypeSpec:
			if x.Name.IsExported() {
				out = append(out, "type "+x.Name.Name+typeShape(fset, x))
			}
		case *ast.ValueSpec:
			out = append(out, valueShapes(g.Tok, x)...)
		}
	}
	return out
}

// valueShapes lists the exported names of a const or var spec ("const Name", "var Name").
func valueShapes(tok token.Token, vs *ast.ValueSpec) []string {
	var out []string
	for _, n := range vs.Names {
		if n.IsExported() {
			out = append(out, tok.String()+" "+n.Name)
		}
	}
	return out
}

func typeShape(fset *token.FileSet, ts *ast.TypeSpec) string {
	switch t := ts.Type.(type) {
	case *ast.StructType:
		return " struct{" + strings.Join(fieldShapes(fset, t.Fields), "; ") + "}"
	case *ast.InterfaceType:
		var ms []string
		for _, m := range t.Methods.List {
			ft, ok := m.Type.(*ast.FuncType)
			if !ok {
				ms = append(ms, expr(fset, m.Type))
				continue
			}
			for _, n := range m.Names {
				ms = append(ms, n.Name+signature(fset, ft))
			}
		}
		return " interface{" + strings.Join(ms, "; ") + "}"
	}
	if ts.Assign.IsValid() {
		return " = " + expr(fset, ts.Type)
	}
	return " " + expr(fset, ts.Type)
}

func fieldShapes(fset *token.FileSet, fl *ast.FieldList) []string {
	var out []string
	hidden := false
	for _, f := range fl.List {
		if len(f.Names) == 0 {
			out = append(out, expr(fset, f.Type))
			continue
		}
		for _, n := range f.Names {
			if n.IsExported() {
				out = append(out, n.Name+" "+expr(fset, f.Type))
			} else {
				hidden = true
			}
		}
	}
	if hidden {
		out = append(out, "(unexported)")
	}
	return out
}

// signature renders a function type without parameter names: "(A, B) (C, D)".
func signature(fset *token.FileSet, ft *ast.FuncType) string {
	params := typeList(fset, ft.Params)
	s := "(" + strings.Join(params, ", ") + ")"
	res := typeList(fset, ft.Results)
	switch len(res) {
	case 0:
		return s
	case 1:
		return s + " " + res[0]
	}
	return s + " (" + strings.Join(res, ", ") + ")"
}

func typeList(fset *token.FileSet, fl *ast.FieldList) []string {
	if fl == nil {
		return nil
	}
	var out []string
	for _, f := range fl.List {
		t := expr(fset, f.Type)
		for range max(len(f.Names), 1) {
			out = append(out, t)
		}
	}
	return out
}

func expr(fset *token.FileSet, e ast.Expr) string {
	var b bytes.Buffer
	if err := printer.Fprint(&b, fset, e); err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	return b.String()
}
