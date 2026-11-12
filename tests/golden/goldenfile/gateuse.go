package goldenfile

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The group-level rules of the gate use (brief 5.5 and section 4 rule 6). RunCases checks a case
// only when a component's TestGolden calls it; these rules are checked for every group of
// groups.tsv by tests/golden in every gate run, so a group whose package runs nothing cannot pass
// in silence.

// GroupGate is the gate-use state of one group: the line the gate prints for it.
type GroupGate struct {
	Group string
	Owner string
	Cases int
	Line  string
}

// GateUse checks every group of groups.tsv:
//   - a group without a Go package prints "not built: N cases"; it fails when its owner package is
//     accepted and it has cases, since those cases would have no native result (no silent skip);
//   - a group with a Go package must run its cases there: a Test function of a _test.go file that
//     this platform builds calls RunCases with the group's name, as a statement of its own body,
//     with nothing before it that could end the test quietly (RunsCases);
//   - a stale case fails when the package under gate is responsible for it (rule 6), whether or
//     not its group's package is built.
func (s *Suite) GateUse(root string, accepted map[string]bool) ([]GroupGate, []error) {
	var out []GroupGate
	var errs []error
	for _, name := range s.groups.Order {
		g := s.groups.ByName[name]
		cases, err := s.LoadGroup(name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, c := range cases {
			if f := c.StaleFailure(); f != "" {
				errs = append(errs, fmt.Errorf("%s: %s", c.ID, f))
			}
		}
		gg, err := groupGate(root, g, len(cases), accepted)
		if err != nil {
			errs = append(errs, err)
		}
		out = append(out, gg)
	}
	return out, errs
}

func groupGate(root string, g *Group, n int, accepted map[string]bool) (GroupGate, error) {
	gg := GroupGate{Group: g.Name, Owner: g.Owner, Cases: n}
	if g.GoPackage == "" {
		gg.Line = fmt.Sprintf("group %s (%s): not built: %d cases", g.Name, g.Owner, n)
		if accepted[g.Owner] && n > 0 {
			return gg, fmt.Errorf("group %s: package %s is accepted, but groups.tsv names no Go package for it, so its %d cases have no native result", g.Name, g.Owner, n)
		}
		return gg, nil
	}
	gg.Line = fmt.Sprintf("group %s (%s): %d cases run by %s", g.Name, g.Owner, n, g.GoPackage)
	dir := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(g.GoPackage, "nmb/")))
	ok, err := RunsCases(dir, g.Name)
	if err != nil {
		return gg, fmt.Errorf("group %s: go_package %s: %w", g.Name, g.GoPackage, err)
	}
	if !ok {
		return gg, fmt.Errorf("group %s: go_package %s has no Test function whose body calls RunCases(t, %q) first (only t.Helper() and t.Parallel() before it), so its %d cases have no native result", g.Name, g.GoPackage, g.Name, n)
	}
	return gg, nil
}

// RunsCases reports whether a Test function in a _test.go file of the folder (those the build
// context of this platform selects) calls RunCases with the group's name: a string literal, or a
// string constant declared at the top of one of those files. The call must be a statement of the
// function's own body (not inside a branch, a loop or a closure), and before it only t.Helper()
// and t.Parallel() may stand: a static look for the call alone passes a TestGolden that skips or
// returns first, also through a helper of its own (verifier F-05a round 3, minor 6).
func RunsCases(dir, group string) (bool, error) {
	files, err := testFiles(dir)
	if err != nil {
		return false, err
	}
	consts := stringConstants(files)
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if ok && fn.Recv == nil && fn.Body != nil && strings.HasPrefix(fn.Name.Name, "Test") && runsCasesFirst(fn.Body, group, consts) {
				return true, nil
			}
		}
	}
	return false, nil
}

func runsCasesFirst(body *ast.BlockStmt, group string, consts map[string]string) bool {
	for _, st := range body.List {
		es, ok := st.(*ast.ExprStmt)
		if ok && isRunCases(es.X, group, consts) {
			return true
		}
		if !ok || !isSetupCall(es.X) {
			return false
		}
	}
	return false
}

// isSetupCall: x.Helper() or x.Parallel(), the only statements that may come before RunCases.
func isSetupCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Helper" || sel.Sel.Name == "Parallel")
}

func isRunCases(e ast.Expr, group string, consts map[string]string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "RunCases" {
		return false
	}
	for _, a := range call.Args {
		if v, ok := stringValue(a, consts); ok && v == group {
			return true
		}
	}
	return false
}

// stringValue is the value of a string literal, or of an identifier naming a string constant.
func stringValue(e ast.Expr, consts map[string]string) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			v, err := strconv.Unquote(x.Value)
			return v, err == nil
		}
	case *ast.Ident:
		v, ok := consts[x.Name]
		return v, ok
	}
	return "", false
}

// stringConstants are the top-level constants of the files whose value is a string literal.
func stringConstants(files []*ast.File) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				addConstants(spec.(*ast.ValueSpec), out)
			}
		}
	}
	return out
}

func addConstants(vs *ast.ValueSpec, out map[string]string) {
	for i, name := range vs.Names {
		if i < len(vs.Values) {
			if v, ok := stringValue(vs.Values[i], nil); ok {
				out[name.Name] = v
			}
		}
	}
}

// testFiles parses the _test.go files of a folder that the build context of this platform selects
// (the set "go test" compiles), without starting a nested go command.
func testFiles(dir string) ([]*ast.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	ctx := build.Default
	var out []*ast.File
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "_test.go") || !e.Type().IsRegular() {
			continue
		}
		if ok, err := ctx.MatchFile(dir, e.Name()); err != nil || !ok {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}
