package main

// M-17: the source checks of --speedtest of the full build: the reviewed test hook speedTestMain
// and the default general.Main. Read in every build, as daemon_source_test.go.

import (
	"go/ast"
	"go/printer"
	"go/token"
	"reflect"
	"strings"
	"testing"
)

// reviewedVars are the reviewed package-level variables, by file: name and the exact type.
// M-17: speedTestMain stays nil in the product (--speedtest then runs general.Main); only the
// test sets it, to put fake engines behind --speedtest of the full build. It has no initialiser,
// and no product file may assign it (checkDecls).
var reviewedVars = map[string]map[string]string{"profile_full.go": {"speedTestMain": "func(stdout, stderr io.Writer) int"}}

// reviewedVar: a var declaration that is exactly one reviewed name of this file, of its reviewed
// type, without a value.
func reviewedVar(fset *token.FileSet, name string, x *ast.GenDecl) bool {
	if len(x.Specs) != 1 {
		return false
	}
	v, ok := x.Specs[0].(*ast.ValueSpec)
	if !ok || len(v.Names) != 1 || len(v.Values) != 0 || v.Type == nil {
		return false
	}
	want, found := reviewedVars[name][v.Names[0].Name]
	var b strings.Builder
	return found && printer.Fprint(&b, fset, v.Type) == nil && b.String() == want
}

// reviewedSpeedTest is the whole body of startSpeedTest in profile_full.go (M-17): the default
// is general.Main, and the two reads of speedTestMain (the nil test and the read into run) are
// the only uses of the variable in any product file (checkReviewedUses).
var reviewedSpeedTest = []string{
	`if cancel { return usageError(stderr, errors.New("--speedtest-cancel is not available in this build")) }`,
	`run := general.Main`,
	`if speedTestMain != nil { run = speedTestMain }`,
	`return run(stdout, stderr)`,
}

// identUses counts the identifiers of a name in a node.
func identUses(n ast.Node, name string) int {
	count := 0
	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			count++
		}
		return true
	})
	return count
}

// usesOutside: the identifier uses of name in f outside its reviewed declaration and outside
// the function allowed (nil: none allowed).
func usesOutside(f *ast.File, name string, allowed *ast.FuncDecl) int {
	count := 0
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn == allowed {
			continue
		}
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR && len(g.Specs) == 1 {
			if v, ok := g.Specs[0].(*ast.ValueSpec); ok && len(v.Names) == 1 && v.Names[0].Name == name {
				count += identUses(v.Type, name)
				continue
			}
		}
		count += identUses(d, name)
	}
	return count
}

// checkReviewedUses refuses any use of a reviewed variable in a product file (a write, &v, an
// argument, a read in another function) but the two reads in the reviewed startSpeedTest.
func checkReviewedUses(t *testing.T, name string, f *ast.File) {
	t.Helper()
	for v := range reviewedVars["profile_full.go"] {
		var allowed *ast.FuncDecl
		if name == "profile_full.go" {
			allowed = funcDecl(f, "startSpeedTest")
		}
		if n := usesOutside(f, v, allowed); n != 0 {
			t.Errorf("%s uses the reviewed variable %s %d time(s) outside the reviewed reads", name, v, n)
		}
		if allowed != nil && identUses(allowed.Body, v) != 2 {
			t.Errorf("%s: startSpeedTest uses %s other than the two reviewed reads", name, v)
		}
	}
}

// M-17: startSpeedTest of the full build is exactly the reviewed body, so general.Main is the run
// used when the test hook is nil (the product); profile_full.go names general.Main nowhere else.
// TestEntrySpeedTestRunsTheGeneralRun proves the rest of the path with fake engines.
func TestFullSpeedTestRunsGeneralMain(t *testing.T) {
	got := bodyText(t, "profile_full.go", "startSpeedTest")
	if !reflect.DeepEqual(got, reviewedSpeedTest) {
		t.Errorf("startSpeedTest in profile_full.go is\n  %q\nreviewed\n  %q", got, reviewedSpeedTest)
	}
	_, files := parseDir(t)
	mains := 0
	ast.Inspect(files["profile_full.go"], func(n ast.Node) bool {
		if isSel(asExpr(n), "general", "Main") {
			mains++
		}
		return true
	})
	if mains != 1 {
		t.Errorf("profile_full.go refers to general.Main %d times, reviewed once (run := general.Main)", mains)
	}
}

// asExpr is n as an expression, or nil.
func asExpr(n ast.Node) ast.Expr {
	e, _ := n.(ast.Expr)
	return e
}
