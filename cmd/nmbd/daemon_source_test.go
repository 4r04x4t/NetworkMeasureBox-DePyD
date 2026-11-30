package main

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strconv"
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
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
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

// bodyText is the statements of a top-level function of a product file, each as its source
// text with the white space folded.
func bodyText(t *testing.T, file, name string) []string {
	t.Helper()
	src, err := os.ReadFile(file) // #nosec G304 -- a source file of this package, named by the test
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	fn := funcDecl(f, name)
	if fn == nil {
		t.Fatalf("no func %s in %s", name, file)
	}
	var out []string
	for _, st := range fn.Body.List {
		out = append(out, strings.Join(strings.Fields(string(src[fset.Position(st.Pos()).Offset:fset.Position(st.End()).Offset])), " "))
	}
	return out
}

// B-R02, B-R03: startDaemon of the router profile is sandbox.Require on what install returned,
// the refusal, and routerd.Run with the proof Require gave: these three statements and nothing
// else. The compiler holds the rest: Run takes a sandbox.Proof, and nothing in this package
// can make one that Run accepts (second check of RT-1043b1, finding 1).
func TestStartDaemonIsRequireThenRun(t *testing.T) {
	want := []string{
		"proof, err := sandbox.Require(state)",
		"if err != nil { return routerd.RefuseStart(clock.New(nil, nil), stderr, err) }",
		"return routerd.Run(proof, routerDeps(stdout, stderr))",
	}
	if got := bodyText(t, routerSource, "startDaemon"); !reflect.DeepEqual(got, want) {
		t.Fatalf("func startDaemon is\n  %s\nwant exactly\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// B-R25: startStatus is the same three statements with routerd.Status in the place of Run.
	want[2] = "return routerd.Status(proof, statusDeps(asJSON, stdout, stderr))"
	if got := bodyText(t, routerSource, "startStatus"); !reflect.DeepEqual(got, want) {
		t.Fatalf("func startStatus is\n  %s\nwant exactly\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// SPD-1: startResults is the same three statements with routerd.Results.
	want[2] = "return routerd.Results(proof, routerd.ResultsDeps{Folder: routerFolder(), Out: stdout, Stderr: stderr, Outages: outages})"
	if got := bodyText(t, routerSource, "startResults"); !reflect.DeepEqual(got, want) {
		t.Fatalf("func startResults is\n  %s\nwant exactly\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// S-01r: startWebPassword is the same Require and refusal, then the login's client.
	want[0], want[2] = "_, err := sandbox.Require(state)", "return setWebPassword(clear, stdout, stderr)"
	if got := bodyText(t, routerSource, "startWebPassword"); !reflect.DeepEqual(got, want) {
		t.Fatalf("func startWebPassword is\n  %s\nwant exactly\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	want[0] = "proof, err := sandbox.Require(state)"
	// M-04a: startSpeedTest is the same three statements with routerd.SpeedTest.
	want[2] = "return routerd.SpeedTest(proof, routerd.SpeedDepsCLI{Folder: routerFolder(), Out: stdout, Stderr: stderr, Cancel: cancel})"
	if got := bodyText(t, routerSource, "startSpeedTest"); !reflect.DeepEqual(got, want) {
		t.Fatalf("func startSpeedTest is\n  %s\nwant exactly\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// B-R03: what cmd/nmbd names of package routerd, and where: Run once (in startDaemon), Status
// once (in startStatus), RefuseStart once in each, and the types, the signal function and the
// readers of the machine (boot source, clock sync, memory) that routerDeps, statusDeps,
// routerFolder and routerPeers hand over.
// Only the router profile's file imports the package. A second call of Run, or a new name
// (another way into the daemon), fails here.
func TestRouterdNamesAreTheReviewedOnes(t *testing.T) {
	_, files := parseDir(t)
	uses := map[string]int{}
	for name, f := range files {
		for sel, n := range namesOfPackage(f, "routerd") {
			uses[name+" "+sel] += n
		}
		if name != routerSource && importsPath(f, "nmb/internal/routerd") {
			t.Errorf("%s imports nmb/internal/routerd; only %s may", name, routerSource)
		}
	}
	want := map[string]int{
		routerSource + " Run": 1, routerSource + " Status": 1, routerSource + " RefuseStart": 5, routerSource + " Signals": 1,
		routerSource + " Deps": 2, routerSource + " StatusDeps": 2, routerSource + " Folder": 2, routerSource + " PeerTable": 2,
		routerSource + " NewBootSource": 2, routerSource + " ClockSynced": 1, routerSource + " ReadMemory": 1,
		routerSource + " Component": 1, routerSource + " RootComponent": 1,
		// RT-1043b4: the descriptor move handed into Deps, called by the body behind the proof.
		routerSource + " RedirectStderr": 1,
		// M-01: the probe's configuration handed into Deps (routerProbe), read by the body behind
		// the proof; it holds data and two functions of the probe's own packages, no way in.
		routerSource + " ProbeConfig": 2, routerSource + " DataPlace": 1,
		// SPD-1: the results client (entered with the proof, as Status) and the speed foundation's wiring.
		routerSource + " Results": 1, routerSource + " ResultsDeps": 1, routerSource + " SpeedDeps": 2,
		// M-04a: the speed test client (entered with the proof, as Status) and the runner's wiring.
		routerSource + " SpeedTest": 1, routerSource + " SpeedDepsCLI": 1, routerSource + " RunDeps": 3,
		// M-02a: the outage engine's part of the probe's configuration (data and the stick's opener).
		routerSource + " OutageConfig": 1,
		// RT-WEB-1: the web server's wiring (the embedded UI and the function that opens TCP 8080),
		// handed into Deps and used by the body behind the proof.
		routerSource + " WebDeps": 2, // round 3: the UI loads lazily, no empty WebDeps
	}
	if !reflect.DeepEqual(uses, want) {
		t.Fatalf("names of package routerd in cmd/nmbd: %v, want exactly %v", uses, want)
	}
}

// namesOfPackage counts the selectors pkg.Name of one file, by name.
func namesOfPackage(f *ast.File, pkg string) map[string]int {
	uses := map[string]int{}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); ok && x.Name == pkg {
			uses[sel.Sel.Name]++
		}
		return true
	})
	return uses
}

func importsPath(f *ast.File, path string) bool {
	for _, im := range f.Imports {
		if im.Path.Value == strconv.Quote(path) {
			return true
		}
	}
	return false
}

// buildConstraint is the //go:build line of a file ("" when it has none).
func buildConstraint(f *ast.File) string {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if c.Pos() < f.Package && strings.HasPrefix(c.Text, "//go:build ") {
				return strings.TrimPrefix(c.Text, "//go:build ")
			}
		}
	}
	return ""
}

// reviewedFiles are the product files of cmd/nmbd with their build constraints and imports.
var reviewedFiles = map[string]struct {
	constraint string
	imports    []string
}{
	"main.go":         {"", []string{"errors", "flag", "fmt", "io", "nmb/internal/buildinfo", "nmb/internal/sandbox", "os", "runtime", "runtime/debug", "strings"}},
	"profile_full.go": {"!router", []string{"errors", "io", "nmb/internal/sandbox", "nmb/internal/speed/general"}}, // M-17: --speedtest runs LibreSpeed
	// M-01: net/netip (the router's targets), the probe's echo, engine and sock (its socket) and
	// statefile's kernrand (its nonce: never crypto/rand); SPD-1: speedconf, netx and speedstore;
	// M-04a: the iPerf3 engine and the runner (kernrand is the engine's random source too);
	// RT-WEB-1: net for the one net.ListenTCP of the web port (routerWeb) and the embedded UI;
	// S-01r: the web page's login (routerWeb, setWebPassword)
	"profile_router.go": {"router", []string{"fmt", "io", "net", "net/netip", "nmb/internal/clock", "nmb/internal/config/speedconf",
		"nmb/internal/netx", "nmb/internal/probe/echo", "nmb/internal/probe/engine", "nmb/internal/probe/sock",
		"nmb/internal/routerd", "nmb/internal/sandbox", "nmb/internal/speed/iperf3", "nmb/internal/speed/runner",
		"nmb/internal/speedstore", "nmb/internal/statefile", "nmb/internal/statefile/kernrand", "nmb/internal/web/login", "nmb/internal/web/ui", "os", "runtime/debug",
		"strconv", "strings", "time"}},
}

// B-R03, second check finding 1 (plants a, b and c): the product files of cmd/nmbd are the
// reviewed ones, each with its reviewed build constraint and imports. A new file (the init()
// that wires a hidden path, a file chosen by another build tag), a new import (a new package
// that wraps the daemon; reflect or unsafe, which could forge the proof), a function init, a
// package-level variable (the switch a hidden flag sets) or a go:linkname line each fail
// here: they are not forbidden for ever, they need a review and a new line in this list.
func TestProductFilesAreTheReviewedOnes(t *testing.T) {
	_, files := parseDir(t)
	for name, f := range files {
		want, ok := reviewedFiles[name]
		if !ok {
			t.Errorf("%s is a new product file of cmd/nmbd: review it and add it to reviewedFiles", name)
			continue
		}
		if got := buildConstraint(f); got != want.constraint {
			t.Errorf("%s: build constraint %q, reviewed %q", name, got, want.constraint)
		}
		var imports []string
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			imports = append(imports, path)
			if im.Name != nil {
				t.Errorf("%s imports %s under the name %s", name, path, im.Name.Name)
			}
		}
		sort.Strings(imports)
		if !reflect.DeepEqual(imports, want.imports) {
			t.Errorf("%s imports\n  %v\nreviewed\n  %v", name, imports, want.imports)
		}
		checkDecls(t, name, f)
	}
	for name := range reviewedFiles {
		if files[name] == nil {
			t.Errorf("%s is gone: take it out of reviewedFiles", name)
		}
	}
}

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

// checkNoReviewedAssign refuses an assignment to a reviewed variable in one product file.
func checkNoReviewedAssign(t *testing.T, name string, f *ast.File) {
	t.Helper()
	ast.Inspect(f, func(n ast.Node) bool {
		if a, ok := n.(*ast.AssignStmt); ok {
			for _, l := range a.Lhs {
				if id, ok := l.(*ast.Ident); ok && reviewedVars["profile_full.go"][id.Name] != "" {
					t.Errorf("%s assigns the reviewed variable %s", name, id.Name)
				}
			}
		}
		return true
	})
}

// checkDecls refuses func init, package-level variables (but the reviewed ones), assignments to
// a reviewed variable and go:linkname in one file.
func checkDecls(t *testing.T, name string, f *ast.File) {
	t.Helper()
	checkNoReviewedAssign(t, name, f)
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			if x.Recv == nil && x.Name.Name == "init" {
				t.Errorf("%s has a func init", name)
			}
		case *ast.GenDecl:
			if x.Tok == token.VAR && !reviewedVar(token.NewFileSet(), name, x) {
				t.Errorf("%s has a package-level variable", name)
			}
		}
	}
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.Contains(c.Text, "go:linkname") || strings.Contains(c.Text, "go:embed") {
				t.Errorf("%s has the directive %s", name, c.Text)
			}
		}
	}
}

// flagMethods are the methods of flag.FlagSet (and functions of package flag) that define a flag.
var flagMethods = map[string]bool{"Bool": true, "BoolVar": true, "BoolFunc": true, "Int": true, "IntVar": true, "Int64": true,
	"Int64Var": true, "Uint": true, "UintVar": true, "Uint64": true, "Uint64Var": true, "String": true, "StringVar": true,
	"Float64": true, "Float64Var": true, "Duration": true, "DurationVar": true, "TextVar": true, "Func": true, "Var": true}

// literalArg is the n-th argument of a call when it is a string literal.
func literalArg(call *ast.CallExpr, n int) (string, bool) {
	if len(call.Args) <= n {
		return "", false
	}
	lit, ok := call.Args[n].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// flagUse is what one file does with package flag: the flags it defines ("file name"), the
// other names of the package it uses, and definitions whose name is no string literal.
type flagUse struct {
	file           string
	flags, other   []string
	withoutLiteral int
}

func (u *flagUse) visit(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.CallExpr:
		u.define(x)
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && id.Name == "flag" {
			u.other = append(u.other, u.file+" flag."+x.Sel.Name)
		}
	}
	return true
}

// define notes a call that defines a flag: a method of flagMethods on anything but strconv
// and fmt, which have functions of the same names.
func (u *flagUse) define(call *ast.CallExpr) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !flagMethods[sel.Sel.Name] || isSel(sel, "strconv", sel.Sel.Name) || isSel(sel, "fmt", sel.Sel.Name) {
		return
	}
	// The name is the first argument, or the second of the Var forms.
	arg := 0
	if strings.HasSuffix(sel.Sel.Name, "Var") {
		arg = 1
	}
	name, ok := literalArg(call, arg)
	if !ok {
		u.withoutLiteral++
	}
	u.flags = append(u.flags, u.file+" "+name)
}

// B-R01, B-R03, second check finding 1 (plant a): every flag the program defines, in any
// build, is in this list. A flag defined with a name that is no string literal, a flag of a
// new name, or any use of package flag but the parser's own, fails.
func TestEveryFlagIsListed(t *testing.T) {
	_, files := parseDir(t)
	var flags, other []string
	for name, f := range files {
		use := flagUse{file: name}
		ast.Inspect(f, use.visit)
		if use.withoutLiteral > 0 {
			t.Errorf("%s: %d flags are defined with a name that is not a string literal", name, use.withoutLiteral)
		}
		flags, other = append(flags, use.flags...), append(other, use.other...)
	}
	sort.Strings(flags)
	sort.Strings(other)
	wantFlags := []string{"main.go daemon", "main.go h", "main.go help", "main.go json", "main.go outages", "main.go results", "main.go speedtest", "main.go speedtest-cancel", "main.go status", "main.go version", "main.go web-password", "main.go web-password-clear"}
	wantOther := []string{"main.go flag.ContinueOnError", "main.go flag.NewFlagSet"}
	if !reflect.DeepEqual(flags, wantFlags) || !reflect.DeepEqual(other, wantOther) {
		t.Fatalf("flags defined in cmd/nmbd: %v, uses of package flag: %v; reviewed: %v and %v", flags, other, wantFlags, wantOther)
	}
}

// envReads lists "function name" for every read of the environment in one function, and
// counts the reads whose name is no string literal.
func envReads(fn *ast.FuncDecl) (names []string, withoutLiteral int) {
	ast.Inspect(fn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !readsEnv(call.Fun) {
			return true
		}
		name, ok := literalArg(call, 0)
		if !ok {
			withoutLiteral++
		}
		names = append(names, fn.Name.Name+" "+name)
		return true
	})
	return names, withoutLiteral
}

// B-R03, second check finding 1 (plant b): every name of the environment the program reads is
// in this list: the three Go variables of the router profile, read through the getenv handed
// to applyProfile and nowhere else. (os.Getenv itself is named once, in machine:
// TestEveryUseOfTheProcessIsListed.) A read with a name that is no string literal fails. What
// the Go runtime reads by itself (GODEBUG, GOTRACEBACK and the three above) is not in the
// source of this package; the packages the daemon links are checked in their own tests.
func TestEveryEnvironmentNameIsListed(t *testing.T) {
	_, files := parseDir(t)
	var names []string
	for file, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			read, withoutLiteral := envReads(fn)
			if withoutLiteral > 0 {
				t.Errorf("%s: func %s reads the environment with a name that is not a string literal", file, fn.Name.Name)
			}
			for _, r := range read {
				names = append(names, file+" "+r)
			}
		}
	}
	sort.Strings(names)
	want := []string{"profile_router.go applyProfile GOGC", "profile_router.go applyProfile GOMAXPROCS", "profile_router.go applyProfile GOMEMLIMIT"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("environment names read in cmd/nmbd:\n  %v\nreviewed:\n  %v", names, want)
	}
}

// readsEnv: a call of getenv, <x>.getenv, or one of the environment functions of os and syscall.
func readsEnv(fun ast.Expr) bool {
	switch x := fun.(type) {
	case *ast.Ident:
		return x.Name == "getenv"
	case *ast.SelectorExpr:
		switch x.Sel.Name {
		case "getenv", "Getenv", "LookupEnv", "Environ", "ExpandEnv":
			return true
		}
	}
	return false
}

// M-17: startSpeedTest of the full build runs general.Main when the test hook is nil (the
// product); TestEntrySpeedTestRunsTheGeneralRun proves the rest of the path with fake engines.
func TestFullSpeedTestRunsGeneralMain(t *testing.T) {
	_, files := parseDir(t)
	found := false
	for _, d := range files["profile_full.go"].Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "startSpeedTest" {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Main" {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "general" {
						found = true
					}
				}
				return true
			})
		}
	}
	if !found {
		t.Error("startSpeedTest in profile_full.go does not run general.Main")
	}
}
