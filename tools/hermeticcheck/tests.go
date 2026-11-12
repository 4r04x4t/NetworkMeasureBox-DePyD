package main

import (
	"go/ast"
	"sort"
	"strings"
)

// Import paths of the test bed packages the rules name.
const (
	tierPath  = "nmb/internal/testbed/tier"
	hostPath  = "nmb/internal/testbed/host"
	netnsPath = "nmb/internal/testbed/netns"
)

// isTestFunc reports a top-level func TestXxx(t *testing.T).
func isTestFunc(fd *ast.FuncDecl) bool {
	return fd.Recv == nil && strings.HasPrefix(fd.Name.Name, "Test") && fd.Name.Name != "TestMain" && fd.Body != nil
}

// callTo reports whether the call is pkgPath.name(...).
func callTo(f *file, e ast.Expr, pkgPath, name string) (*ast.CallExpr, bool) {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return nil, false
	}
	p, n, ok := f.selector(c.Fun)
	return c, ok && p == pkgPath && n == name
}

// declares reports whether a tier.Need call declares the tier: tier.Netns, or a tier.Guest(...)
// call when tierName is "guest".
func declares(f *file, c *ast.CallExpr, tierName string) bool {
	for _, a := range c.Args[min(1, len(c.Args)):] {
		if p, n, ok := f.selector(a); ok && p == tierPath && tierName == "netns" && n == "Netns" {
			return true
		}
		if ac, ok := a.(*ast.CallExpr); ok && tierName == "guest" {
			if p, n, ok := f.selector(ac.Fun); ok && p == tierPath && n == "Guest" {
				return true
			}
		}
	}
	return false
}

// needOf returns the top-level tier.Need call of a test function.
func needOf(f *file, fd *ast.FuncDecl) *ast.CallExpr {
	for _, st := range fd.Body.List {
		if es, ok := st.(*ast.ExprStmt); ok {
			if c, ok := callTo(f, es.X, tierPath, "Need"); ok {
				return c
			}
		}
	}
	return nil
}

// checkTestFuncs runs the rules on the test functions of a test file: no skip without tier.Need,
// and a netns test is tier.Need followed by one netns.Run and nothing else.
func checkTestFuncs(r reporter) {
	for _, d := range r.f.ast.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		need := needOf(r.f, fd)
		if need == nil {
			checkBareSkip(r, fd)
		}
		if isTestFunc(fd) && need != nil && declares(r.f, need, "netns") {
			checkNetnsShape(r, fd)
		}
	}
}

// checkBareSkip refuses t.Skip, t.Skipf and t.SkipNow, called or taken as a value (skip :=
// t.Skip), in a function without tier.Need.
func checkBareSkip(r reporter, fd *ast.FuncDecl) {
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		s, ok := n.(*ast.SelectorExpr)
		if !ok || r.f.pkgOf(s.X) != "" {
			return true
		}
		switch s.Sel.Name {
		case "Skip", "Skipf", "SkipNow":
			r.add(s.Pos(), RuleBareSkip, s.Sel.Name+" without tier.Need: no silent skips")
		}
		return true
	})
}

func checkNetnsShape(r reporter, fd *ast.FuncDecl) {
	body := fd.Body.List
	ok := len(body) == 2
	if ok {
		es, isExpr := body[1].(*ast.ExprStmt)
		ok = isExpr
		if ok {
			_, ok = callTo(r.f, es.X, netnsPath, "Run")
		}
	}
	if !ok {
		r.add(fd.Pos(), RuleNetnsShape, fd.Name.Name+": a netns test is tier.Need and one netns.Run, nothing else")
	}
}

// checkTestMain runs the two TestMain rows of brief 5.8, each with its own scope. testmain: a test
// package under internal/ or cmd/ has a TestMain that calls host.Main (5.2.2). netnsmain, in every
// folder of the module: a package that declares netns tests has a TestMain that is exactly
// host.Main(m), m being TestMain's own parameter (5.4.1 (e)): run N runs TestMain in the host's
// network namespace, so no other statement, no other argument and no missing TestMain.
func checkTestMain(m *module, pk *pkg, relaxed func(*file) []string, out *[]Finding) {
	var tests []*file
	for _, f := range pk.files {
		if f.test {
			tests = append(tests, f)
		}
	}
	if len(tests) == 0 {
		return
	}
	guarded := strings.HasPrefix(pk.dir, "internal/") || strings.HasPrefix(pk.dir, "cmd/")
	hasNetns := len(listTier(pk, "netns")) > 0
	f, fd := findTestMain(tests)
	if fd != nil {
		r := reporter{m: m, f: f, relaxed: relaxed(f), out: out}
		if guarded && !callsHostMain(f, fd, pk.path) {
			r.add(fd.Pos(), RuleTestMain, "TestMain does not call host.Main")
		}
		if hasNetns && !isExactHostMain(f, fd, pk.path) {
			r.add(fd.Pos(), RuleNetnsMain, "a package with netns tests has TestMain = host.Main(m) only")
		}
		return
	}
	r := reporter{m: m, f: tests[0], relaxed: relaxed(tests[0]), out: out}
	if guarded {
		r.add(tests[0].ast.Package, RuleTestMain, "test package "+pk.path+" has no TestMain calling host.Main")
	}
	if hasNetns {
		r.add(tests[0].ast.Package, RuleNetnsMain, "test package "+pk.path+" declares netns tests and has no TestMain = host.Main(m)")
	}
}

// findTestMain returns the TestMain of the package's test files and its file, or nil.
func findTestMain(tests []*file) (*file, *ast.FuncDecl) {
	for _, f := range tests {
		for _, d := range f.ast.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if ok && fd.Recv == nil && fd.Name.Name == "TestMain" && fd.Body != nil {
				return f, fd
			}
		}
	}
	return nil, nil
}

// callsHostMain reports whether TestMain calls host.Main anywhere in its body.
func callsHostMain(f *file, fd *ast.FuncDecl, pkgPath string) bool {
	found := false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && isHostMain(f, c, pkgPath) {
			found = true
		}
		return !found
	})
	return found
}

// isExactHostMain reports a TestMain whose whole body is host.Main(m), with m its own parameter.
func isExactHostMain(f *file, fd *ast.FuncDecl, pkgPath string) bool {
	params := fd.Type.Params.List
	if len(fd.Body.List) != 1 || len(params) != 1 || len(params[0].Names) != 1 {
		return false
	}
	es, ok := fd.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	c, ok := es.X.(*ast.CallExpr)
	if !ok || !isHostMain(f, c, pkgPath) || len(c.Args) != 1 || c.Ellipsis.IsValid() {
		return false
	}
	arg, ok := c.Args[0].(*ast.Ident)
	return ok && arg.Name == params[0].Names[0].Name && arg.Name != "_"
}

// isHostMain reports host.Main(...), or Main(...) inside the host package itself.
func isHostMain(f *file, c *ast.CallExpr, pkgPath string) bool {
	if p, n, ok := f.selector(c.Fun); ok && p == hostPath && n == "Main" {
		return true
	}
	id, ok := c.Fun.(*ast.Ident)
	return ok && pkgPath == hostPath && id.Name == "Main"
}

// listTier returns the tests of a package that declare the tier, sorted.
func listTier(pk *pkg, tierName string) []string {
	var out []string
	for _, f := range pk.files {
		if !f.test {
			continue
		}
		for _, d := range f.ast.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || !isTestFunc(fd) {
				continue
			}
			if need := needOf(f, fd); need != nil && declares(f, need, tierName) {
				out = append(out, fd.Name.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}
