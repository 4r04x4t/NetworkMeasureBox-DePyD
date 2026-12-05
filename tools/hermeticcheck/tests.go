package main

import (
	"go/ast"
	"go/token"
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

// firstNeed returns the tier.Need call that is the first statement of a test function: the only
// place a declaration is allowed (rule tierneed).
func firstNeed(f *file, fd *ast.FuncDecl) *ast.CallExpr {
	if !isTestFunc(fd) || len(fd.Body.List) == 0 {
		return nil
	}
	if es, ok := fd.Body.List[0].(*ast.ExprStmt); ok {
		if c, ok := callTo(f, es.X, tierPath, "Need"); ok {
			return c
		}
	}
	return nil
}

// checkTestFuncs runs the rules on the test functions of a test file: no skip without tier.Need;
// tier.Need only as the first statement of a test function, with literal arguments; and a netns
// test is tier.Need followed by one netns.Run, whose arguments run nothing, and nothing else.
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
		first := firstNeed(r.f, fd)
		var run *ast.CallExpr
		if isTestFunc(fd) && need != nil && declares(r.f, need, "netns") {
			run = checkNetnsShape(r, fd)
		}
		checkPlacement(r, fd, first, run)
		if first != nil {
			checkNeedArgs(r, fd, first)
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

// checkPlacement: every tier.Need but the first statement of a test function, and every netns.Run
// but the one of a netns test's shape, is a finding. A declaration in a helper, a block or a
// subtest is not seen by -list-tier netns, so run N would never run the test (5.4.1 (a)); a bed
// outside that shape runs code of the test outside its bed.
func checkPlacement(r reporter, fd *ast.FuncDecl, first, run *ast.CallExpr) {
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if _, isNeed := callTo(r.f, c, tierPath, "Need"); isNeed && c != first {
			r.add(c.Pos(), RuleTierNeed, "tier.Need is only allowed as the first statement of a test function, where -list-tier sees it")
		}
		if _, isRun := callTo(r.f, c, netnsPath, "Run"); isRun && c != run {
			r.add(c.Pos(), RuleNetnsShape, "netns.Run is only allowed as the second statement of a test that is tier.Need(t, tier.Netns, ...) and that call")
		}
		return true
	})
}

// testParam is the name of a test function's *testing.T parameter.
func testParam(fd *ast.FuncDecl) string {
	if ps := fd.Type.Params.List; len(ps) == 1 && len(ps[0].Names) == 1 {
		return ps[0].Names[0].Name
	}
	return ""
}

// isIdent reports the identifier name.
func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && name != "" && id.Name == name
}

// isLit reports a basic literal of the kind.
func isLit(e ast.Expr, kind token.Token) bool {
	l, ok := e.(*ast.BasicLit)
	return ok && l.Kind == kind
}

// checkNeedArgs: tier.Need takes the test's t, then tier.Netns, tier.Unit or tier.Harness, and tier.Feature or
// tier.Guest of a string literal: its arguments run before the test's tier is known, in run N in
// the host's namespaces (5.4.1 (b)).
func checkNeedArgs(r reporter, fd *ast.FuncDecl, c *ast.CallExpr) {
	for i, a := range c.Args {
		if i == 0 {
			if !isIdent(a, testParam(fd)) {
				r.add(a.Pos(), RuleTierNeed, "the first argument of tier.Need is the test's own "+testParam(fd))
			}
			continue
		}
		if p, n, ok := r.f.selector(a); ok && p == tierPath && (n == "Netns" || n == "Unit" || n == "Harness") {
			continue
		}
		if ac, ok := callTo(r.f, a, tierPath, "Feature"); ok && len(ac.Args) == 1 && isLit(ac.Args[0], token.STRING) {
			continue
		}
		if ac, ok := callTo(r.f, a, tierPath, "Guest"); ok && len(ac.Args) == 1 && isLit(ac.Args[0], token.STRING) {
			continue
		}
		r.add(a.Pos(), RuleTierNeed, "an argument of tier.Need is tier.Netns, tier.Unit, tier.Harness, or tier.Feature or tier.Guest of a string literal")
	}
}

// checkNetnsShape: a netns test is tier.Need and one netns.Run, nothing else; it returns that
// netns.Run call. Go evaluates the arguments of netns.Run in the test process, which in run N is
// in the host's namespaces, before the bed exists (5.4.1 (b)): so they are the test's t, one
// function literal (the bed's function), and the options netns.Users(<integer literal>),
// netns.Role(<string literal>, <function literal>) and netns.NoUnprivICMP(), and nothing else.
func checkNetnsShape(r reporter, fd *ast.FuncDecl) *ast.CallExpr {
	body := fd.Body.List
	var run *ast.CallExpr
	if len(body) == 2 {
		if es, ok := body[1].(*ast.ExprStmt); ok {
			run, _ = callTo(r.f, es.X, netnsPath, "Run")
		}
	}
	if run == nil {
		r.add(fd.Pos(), RuleNetnsShape, fd.Name.Name+": a netns test is tier.Need and one netns.Run, nothing else")
		return nil
	}
	for i, a := range run.Args {
		if !runArgAllowed(r.f, fd, i, a) {
			r.add(a.Pos(), RuleNetnsShape, "an argument of netns.Run runs in the host's namespaces before the bed exists: only t, a function literal, netns.Users(<integer>), netns.Role(<string>, <function literal>) and netns.NoUnprivICMP()")
		}
	}
	return run
}

func runArgAllowed(f *file, fd *ast.FuncDecl, i int, a ast.Expr) bool {
	switch i {
	case 0:
		return isIdent(a, testParam(fd))
	case 1:
		_, ok := a.(*ast.FuncLit)
		return ok
	}
	if c, ok := callTo(f, a, netnsPath, "Users"); ok {
		return len(c.Args) == 1 && isLit(c.Args[0], token.INT)
	}
	if c, ok := callTo(f, a, netnsPath, "Role"); ok {
		_, fn := c.Args[min(1, len(c.Args)-1)].(*ast.FuncLit)
		return len(c.Args) == 2 && isLit(c.Args[0], token.STRING) && fn
	}
	c, ok := callTo(f, a, netnsPath, "NoUnprivICMP")
	return ok && len(c.Args) == 0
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
