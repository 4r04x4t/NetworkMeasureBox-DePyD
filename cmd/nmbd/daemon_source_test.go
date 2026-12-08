package main

import (
	"go/ast"
	"go/parser"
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

// fullSource is the file of the full profile; read in every build, as routerSource.
const fullSource = "profile_full.go"

// P-10a (REQ-RE-0234, -0235, -0244 in their native form; brief 2.1, B1): the full profile's
// --daemon, --status, --results, --outages, --speedtest and --web-password are wired exactly as the
// router's: sandbox.Require on what install returned, the refusal, and then the one routerd
// entry with the proof and the values internal/fulld builds on the product's places. The
// places are looked up as an argument of that last statement, so nothing is opened before the
// proof. --speedtest and --speedtest-cancel are the service's client the same way, and
// --speedtest-direct (M-17's foreground run) and --web-password come behind the same Require.
func TestFullStartsAreRequireThenRun(t *testing.T) {
	require := "proof, err := sandbox.Require(state)"
	refuse := "if err != nil { return routerd.RefuseStart(clock.New(nil, nil), stderr, err) }"
	for fn, want := range map[string][]string{
		"startDaemon":      {require, refuse, "return routerd.Run(proof, fulld.WithSignals(fulld.Deps(fulld.System(), stdout, stderr)))"},
		"startStatus":      {require, refuse, "return routerd.Status(proof, fulld.StatusDeps(fulld.System(), asJSON, stdout, stderr))"},
		"startResults":     {require, refuse, "return routerd.Results(proof, fulld.ResultsDeps(fulld.System(), outages, stdout, stderr))"},
		"startSpeedTest":   {require, refuse, "return routerd.SpeedTest(proof, fulld.SpeedTestDeps(fulld.System(), cancel, stdout, stderr))"},
		"startSpeedDirect": {"_, err := sandbox.Require(state)", refuse, "return general.Main(stdout, stderr)"},
		"startWebPassword": {"_, err := sandbox.Require(state)", refuse, "return setWebPassword(fulld.System(), os.Stdin, clear, stdout, stderr)"},
	} {
		if got := bodyText(t, fullSource, fn); !reflect.DeepEqual(got, want) {
			t.Errorf("func %s of %s is\n  %s\nwant exactly\n  %s", fn, fullSource, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
}

// B-R03: what cmd/nmbd names of package routerd, and where: Run once (in startDaemon), Status
// once (in startStatus), RefuseStart once in each, and the types, the signal function and the
// readers of the machine (boot source, clock sync, memory) that routerDeps, statusDeps,
// routerFolder and routerPeers hand over.
// Only the two profiles' files import the package. A second call of Run, or a new name
// (another way into the daemon), fails here.
func TestRouterdNamesAreTheReviewedOnes(t *testing.T) {
	_, files := parseDir(t)
	uses := map[string]int{}
	for name, f := range files {
		for sel, n := range namesOfPackage(f, "routerd") {
			uses[name+" "+sel] += n
		}
		if name != routerSource && name != fullSource && importsPath(f, "nmb/internal/routerd") {
			t.Errorf("%s imports nmb/internal/routerd; only %s and %s may", name, routerSource, fullSource)
		}
	}
	want := map[string]int{
		routerSource + " Run": 1, routerSource + " Status": 1, routerSource + " RefuseStart": 5, routerSource + " Signals": 1,
		routerSource + " Deps": 2, routerSource + " StatusDeps": 2, routerSource + " Folder": 2, routerSource + " PeerTable": 2,
		routerSource + " NewBootSource": 2, routerSource + " ClockSynced": 1, routerSource + " ClockSyncSource": 1, routerSource + " ReadMemory": 1,
		routerSource + " Component": 1, routerSource + " RootComponent": 1,
		// RT-BOT-1: the component code of the peer table's third row (uid 373); a constant, no way in.
		routerSource + " BotComponent": 1,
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
		// P-10a: the full profile's file names the four ways in, each once and behind
		// sandbox.Require (TestFullStartsAreRequireThenRun), and the refusal; every value they
		// are given is built by internal/fulld, which names no way in (its TestOnlyValuesOfRouterd).
		fullSource + " Run": 1, fullSource + " Status": 1, fullSource + " Results": 1, fullSource + " SpeedTest": 1,
		fullSource + " CallRoot":    1,  // P-02: updateEntry; N-07: wifiEntry asks the daemon, behind Require
		fullSource + " RefuseStart": 16, // SETTINGS-ALL: startConfig; M-10: --ookla-*; N-03: modeEntry; C-02c: importPython; P-02: updateEntry; N-07: wifiEntry; P-09s: addonCheck; TS-INSTALL: --tailscale-key-login; G6: selftest
		// RT-WEB-2: where the web page's own speed settings live (the stick's mount-checked opener,
		// the file's rule, the engine's limits): the result type of routerWebSettings and its literal.
		// It is handed into WebDeps and its reader into the settings read; nothing is opened here.
		routerSource + " WebSettings": 2,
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
	"main.go": {"", []string{"errors", "flag", "fmt", "io", "nmb/internal/buildinfo", "nmb/internal/sandbox", "os", "runtime", "runtime/debug", "strings"}},
	// SUPPORT: --donate of the full build, the addresses only (no file, no socket, no root)
	"donate_full.go": {"!router", []string{"errors", "io", "nmb/internal/donate"}},
	// M-17: --speedtest runs LibreSpeed (general); P-10a: the daemon body and its clients
	// (routerd, behind sandbox.Require), their values (fulld), the refusal's clock, and the web
	// page's login client on standard input (login, os, fmt)
	"profile_full.go": {"!router", []string{"context", "errors", "fmt", "io", "nmb/internal/addons/check", "nmb/internal/clock", "nmb/internal/fulld", "nmb/internal/routerd",
		"nmb/internal/sandbox", "nmb/internal/speed/general", "nmb/internal/web/login", "os", "strings"}},
	// SETTINGS-ALL: the parser of --config-list, --config-get and --config-set (the run is
	// profile_full.go's startConfig, behind sandbox.Require)
	"config_full.go": {"!router", []string{"errors", "flag", "fmt", "io", "nmb/internal/fulld", "strings"}},
	// N-03 part 3: the parser of --mode and --mode-confirm (the run is profile_full.go's
	// modeEntry, behind sandbox.Require; nmb-netd decides)
	"mode_full.go": {"!router", []string{"errors", "flag", "io", "nmb/internal/fulld", "strings"}},
	"wifi_full.go": {"!router", []string{"errors", "strings"}},
	// P-10a: the --help text of each profile, a constant and nothing else
	"usage_full.go":   {"!router", nil},
	"usage_router.go": {"router", nil},
	// M-01: net/netip (the router's targets), the probe's echo, engine and sock (its socket) and
	// statefile's kernrand (its nonce: never crypto/rand); SPD-1: speedconf, netx and speedstore;
	// M-04a: the iPerf3 engine and the runner (kernrand is the engine's random source too);
	// RT-WEB-1: net for the one net.ListenTCP of the web port (routerWeb) and the embedded UI;
	// S-01r: the web page's login (routerWeb, setWebPassword)
	"speed_router.go": {"router", []string{"context", "net/netip", "nmb/internal/config/speedconf", "nmb/internal/fetchspool", "nmb/internal/netx",
		"nmb/internal/speed", "nmb/internal/speed/brokered", "nmb/internal/speed/librespeed", "nmb/internal/speed/memguard", "nmb/internal/speed/runner", "nmb/internal/statefile/kernrand", "time"}},
	"profile_router.go": {"router", []string{"fmt", "io", "net", "net/netip", "nmb/internal/clock", "nmb/internal/config/speedconf",
		"nmb/internal/netx", "nmb/internal/probe/echo", "nmb/internal/probe/engine", "nmb/internal/probe/sock",
		"nmb/internal/routerd", "nmb/internal/sandbox", "nmb/internal/speed/iperf3", "nmb/internal/speed/memguard", "nmb/internal/speed/runner",
		"nmb/internal/speedstore", "nmb/internal/statefile", "nmb/internal/statefile/kernrand", "nmb/internal/sysop", "nmb/internal/web/login", "nmb/internal/web/ui", "os", "runtime/debug",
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

// checkDecls refuses func init, package-level variables and go:linkname in one file.
func checkDecls(t *testing.T, name string, f *ast.File) {
	t.Helper()
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			if x.Recv == nil && x.Name.Name == "init" {
				t.Errorf("%s has a func init", name)
			}
		case *ast.GenDecl:
			if x.Tok == token.VAR {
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
	wantFlags := []string{"config_full.go config-get", "config_full.go config-list", "config_full.go config-set", "main.go daemon", "main.go h", "main.go help", "main.go json", "main.go outages", "main.go results", "main.go rtr-accept", "main.go rtr-withdraw", "main.go speedtest", "main.go speedtest-cancel", "main.go speedtest-direct", "main.go status", "main.go version", "main.go web-password", "main.go web-password-clear",
		"mode_full.go dmz", "mode_full.go lan", "mode_full.go mode", "mode_full.go mode-confirm", "mode_full.go wan"}
	wantOther := []string{"config_full.go flag.ContinueOnError", "config_full.go flag.Flag", "config_full.go flag.NewFlagSet", "main.go flag.ContinueOnError", "main.go flag.NewFlagSet",
		"mode_full.go flag.ContinueOnError", "mode_full.go flag.NewFlagSet"}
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
