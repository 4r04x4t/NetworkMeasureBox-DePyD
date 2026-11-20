package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// routerSource is the file of the router profile; the test reads it in every build, so the
// rule is checked on the PC and under qemu-mips-static alike.
const routerSource = "profile_router.go"

// parseDir parses the non-test Go files of this folder, whatever their build tags.
func parseDir(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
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
	return fset, files
}

// isSel reports whether e is pkg.name.
func isSel(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == pkg
}

// funcDecl finds a top-level function of a file.
func funcDecl(f *ast.File, name string) *ast.FuncDecl {
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
			return fn
		}
	}
	return nil
}

// B-R02, B-R03: daemonMode is "if err := sandbox.Require(state); err != nil { ...; return
// exitFailure }" followed by "return body()" and nothing else: no flag, variable or file can
// lead around the check.
func TestDaemonModeIsRequireThenBody(t *testing.T) {
	_, files := parseDir(t)
	fn := funcDecl(files[routerSource], "daemonMode")
	if fn == nil || len(fn.Body.List) != 2 {
		t.Fatal("daemonMode is not the two statements: the Require check and return body()")
	}
	check, ok := fn.Body.List[0].(*ast.IfStmt)
	if !ok || check.Else != nil || !requireInit(check.Init) || !returnsFailure(check.Body) {
		t.Fatal("the first statement of daemonMode is not the sandbox.Require check that returns exitFailure")
	}
	ret, ok := fn.Body.List[1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		t.Fatal("the second statement of daemonMode is not return body()")
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if id, isID := call.Fun.(*ast.Ident); !ok || !isID || id.Name != "body" || len(call.Args) != 0 {
		t.Fatal("the second statement of daemonMode is not return body()")
	}
}

// requireInit: "err := sandbox.Require(state)".
func requireInit(st ast.Stmt) bool {
	as, ok := st.(*ast.AssignStmt)
	if !ok || len(as.Rhs) != 1 {
		return false
	}
	call, ok := as.Rhs[0].(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !isSel(call.Fun, "sandbox", "Require") {
		return false
	}
	arg, ok := call.Args[0].(*ast.Ident)
	return ok && arg.Name == "state"
}

// returnsFailure: the block ends with "return exitFailure".
func returnsFailure(b *ast.BlockStmt) bool {
	if len(b.List) == 0 {
		return false
	}
	ret, ok := b.List[len(b.List)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	id, ok := ret.Results[0].(*ast.Ident)
	return ok && id.Name == "exitFailure"
}

// B-R03: nothing in cmd/nmbd names a function of package routerd except startDaemon, which
// calls routerd.Run only inside the function it hands to daemonMode, and daemonMode is called
// from nowhere else. A second call of routerd.Run, or one outside that literal, fails here.
func TestRouterdRunOnlyBehindRequire(t *testing.T) {
	_, files := parseDir(t)
	total := runUse{}
	for name, f := range files {
		ast.Inspect(f, total.visit)
		if name != routerSource && importsRouterd(f) {
			t.Errorf("%s imports nmb/internal/routerd; only %s may", name, routerSource)
		}
	}
	if total.runs != 1 || total.behind != 1 || total.modes != 1 {
		t.Fatalf("routerd.Run named %d times, %d of them in the function given to daemonMode, daemonMode called %d times; want 1, 1, 1",
			total.runs, total.behind, total.modes)
	}
	start := funcDecl(files[routerSource], "startDaemon")
	if start == nil || len(start.Body.List) != 1 {
		t.Fatal("startDaemon is not the one statement return daemonMode(...)")
	}
}

// runUse counts where routerd.Run and daemonMode are named.
type runUse struct{ runs, behind, modes int }

func (u *runUse) visit(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.SelectorExpr:
		if isSel(x, "routerd", "Run") {
			u.runs++
		}
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "daemonMode" {
			u.modes++
			u.behind += runsInBody(x)
		}
	}
	return true
}

// runsInBody counts routerd.Run inside the function literal that is the last argument of a
// daemonMode call.
func runsInBody(call *ast.CallExpr) int {
	if len(call.Args) == 0 {
		return 0
	}
	lit, ok := call.Args[len(call.Args)-1].(*ast.FuncLit)
	if !ok {
		return 0
	}
	n := 0
	ast.Inspect(lit, func(x ast.Node) bool {
		if sel, ok := x.(*ast.SelectorExpr); ok && isSel(sel, "routerd", "Run") {
			n++
		}
		return true
	})
	return n
}

func importsRouterd(f *ast.File) bool {
	for _, im := range f.Imports {
		if im.Path.Value == `"nmb/internal/routerd"` {
			return true
		}
	}
	return false
}
