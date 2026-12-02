package main

import (
	"go/ast"
	"strings"
)

// scrubMethods is what a receiver type of one package declares of the Scrubber interface.
type scrubMethods struct {
	scrub, refused bool
	f              *file
	pos            ast.Node
}

// scrubberImpls refuses a type outside C-04 and the test bed with both methods of the Scrubber
// interface (brief 3.1.6: no pass-through in a build; T-C03-67). Test files are never product.
func (c *checker) scrubberImpls() {
	byType := map[string]*scrubMethods{}
	for _, f := range c.m.files {
		if f.test || strings.HasPrefix(f.pkgDir, redactPkgDir) || strings.HasPrefix(f.pkgDir, testbedPkgDirs) {
			continue
		}
		for _, d := range f.ast.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && len(fn.Recv.List) == 1 {
				noteMethod(byType, f, fn)
			}
		}
	}
	for key, m := range byType {
		if m.scrub && m.refused {
			c.add(m.f, m.pos.Pos(), RuleScrubber, key+" implements the Scrubber interface outside C-04")
		}
	}
}

// noteMethod records a Scrub(dst, src []byte) []byte or a RefusedName(string) bool method.
func noteMethod(byType map[string]*scrubMethods, f *file, fn *ast.FuncDecl) {
	key := f.pkgDir + "." + recvName(fn.Recv.List[0].Type)
	m := byType[key]
	if m == nil {
		m = &scrubMethods{f: f, pos: fn}
		byType[key] = m
	}
	switch {
	case fn.Name.Name == "Scrub" && params(fn) == "[]byte,[]byte" && results(fn) == "[]byte":
		m.scrub = true
	case fn.Name.Name == "RefusedName" && params(fn) == "string" && results(fn) == "bool":
		m.refused = true
	}
}

func recvName(e ast.Expr) string {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return "?"
}

func params(fn *ast.FuncDecl) string { return fieldTypes(fn.Type.Params) }

func results(fn *ast.FuncDecl) string { return fieldTypes(fn.Type.Results) }

// fieldTypes writes the types of a field list, one per name, comma-joined.
func fieldTypes(fl *ast.FieldList) string {
	if fl == nil {
		return ""
	}
	var out []string
	for _, fd := range fl.List {
		n := max(len(fd.Names), 1)
		for range n {
			out = append(out, typeText(fd.Type))
		}
	}
	return strings.Join(out, ",")
}

func typeText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.ArrayType:
		if x.Len == nil {
			return "[]" + typeText(x.Elt)
		}
	}
	return "?"
}
