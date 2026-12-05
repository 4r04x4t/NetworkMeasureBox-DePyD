package routerd

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/sandbox"
	"nmb/internal/testbed/tier"
)

// The tests of the second check of RT-1043b1, finding 1 (B-R02, B-R03), on this package's
// side: the daemon body is behind a proof that cannot be made here or in cmd/nmbd.

// zeroProofLine is the stderr line of Run for the zero proof: the line of brief 3.1 point 2.
const zeroProofLine = "nmbd: sandbox disabled: seccomp filter not installed; refusing to start\n"

// B-R02, B-R03: Run with the proof another package can write down (the zero value, however it
// is spelled) does not enter the body: exit code 1, the one refusal line on stderr, nothing
// on stdout, no call on the run folder (the recorder sees none) and the folder as it was.
// Planted: Run without its check; Run that checks after opening the folder.
func TestRunRefusesTheZeroProof(t *testing.T) {
	var declared sandbox.Proof
	proofs := map[string]sandbox.Proof{
		"literal":  {},
		"declared": declared,
		"new":      *new(sandbox.Proof),
		"copied":   func() sandbox.Proof { p := declared; return p }(),
	}
	if p, err := sandbox.Require(sandbox.Outcome{}); err != nil {
		proofs["of a refused Require"] = p
	} else {
		t.Fatal("sandbox.Require gives a proof for the zero Outcome")
	}
	for name, proof := range proofs {
		b := newBed(t)
		ops := newRecOps()
		b.ops = ops
		before := b.tree()
		d := b.deps()
		d.sandbox = "installed" // what a caller could not even set from outside
		done := make(chan int, 1)
		go func() { done <- Run(proof, d) }()
		select {
		case code := <-done:
			if code != ExitFailure {
				t.Errorf("%s: exit %d, want %d", name, code, ExitFailure)
			}
		case <-tier.RealDeadline(t, waitLimit/2).Done():
			// The body was entered and waits in its loop: stop it, so the test ends.
			b.stopc <- syscall.SIGTERM
			t.Fatalf("%s: Run did not refuse the proof: the daemon runs (exit %d after a stop signal)", name, <-done)
		}
		if got := b.errOut.String(); got != zeroProofLine {
			t.Errorf("%s: stderr %q, want %q", name, got, zeroProofLine)
		}
		if out := b.out.String(); out != "" {
			t.Errorf("%s: stdout %q", name, out)
		}
		if len(ops.roots) != 0 || len(ops.names) != 0 || ops.creates != 0 {
			t.Errorf("%s: the body touched the run folder: opened %v, named %v", name, ops.roots, ops.names)
		}
		if after := b.tree(); !reflect.DeepEqual(after, before) {
			t.Errorf("%s: the run folder changed:\n%v\n%v", name, before, after)
		}
		if b.clk.Pending() != 0 {
			t.Errorf("%s: %d timers left", name, b.clk.Pending())
		}
	}
}

// The zero proof is refused whatever else is missing: no clock, no stderr, no folder.
func TestRunRefusesTheZeroProofWithNoDeps(t *testing.T) {
	if code := Run(sandbox.Proof{}, Deps{}); code != ExitFailure {
		t.Fatalf("exit %d", code)
	}
	b := newBed(t)
	d := b.deps()
	d.Clock = nil
	if code := Run(sandbox.Proof{}, d); code != ExitFailure || b.errOut.String() != zeroProofLine {
		t.Fatalf("without a clock: exit %d, stderr %q", code, b.errOut.String())
	}
}

// RefuseStart is the line of brief 3.1 point 2 for any reason, exit code 1, with or without
// a clock; no reason and no stderr write nothing.
func TestRefuseStartLine(t *testing.T) {
	b := newBed(t)
	reason := errors.New("sandbox unsupported: seccomp filter not installed")
	if code := RefuseStart(b.clk, b.errOut, reason); code != ExitFailure ||
		b.errOut.String() != "nmbd: sandbox unsupported: seccomp filter not installed; refusing to start\n" {
		t.Fatalf("exit %d, stderr %q", code, b.errOut.String())
	}
	b.errOut.reset()
	if code := RefuseStart(nil, b.errOut, reason); code != ExitFailure || !strings.HasSuffix(b.errOut.String(), "; refusing to start\n") {
		t.Fatalf("without a clock: exit %d, stderr %q", code, b.errOut.String())
	}
	b.errOut.reset()
	if RefuseStart(b.clk, b.errOut, nil) != ExitFailure || RefuseStart(b.clk, nil, reason) != ExitFailure || b.errOut.String() != "" {
		t.Fatalf("no reason or no stderr: %q", b.errOut.String())
	}
}

// allFiles parses every non-test Go file of this folder, whatever its build constraint, with
// its comments.
func allFiles(t *testing.T) map[string]*ast.File {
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
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = f
	}
	return files
}

// constraint is the //go:build line of a file ("" when it has none).
func constraint(f *ast.File) string {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if c.Pos() < f.Package && strings.HasPrefix(c.Text, "//go:build ") {
				return strings.TrimPrefix(c.Text, "//go:build ")
			}
		}
	}
	return ""
}

// probeFile is the one file with another way into the body; it must carry probeTag.
const (
	probeFile = "probe.go"
	probeTag  = "nmbprobe"
)

// B-R03: the ways into the daemon body, in the source. runBody is called from Run and from
// RunUnfiltered and from nowhere else, and it is never used as a value; RunUnfiltered is in
// probe.go, which is built only with the tag nmbprobe; no other file of the package has a
// build constraint (a file chosen by a tag could hold a third way); and the exported
// functions of the package are exactly the reviewed ones. Planted: an exported function that
// calls runBody; the constraint of probe.go removed.
func TestTheBodyIsReachedThroughRunOnly(t *testing.T) {
	files := allFiles(t)
	var exported, callers []string
	uses := 0
	for name, f := range files {
		if c := constraint(f); (name == probeFile) != (c == probeTag) {
			t.Errorf("%s has the build constraint %q; only %s has one, and it is %s", name, c, probeFile, probeTag)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn.Recv == nil && fn.Name.IsExported() {
				exported = append(exported, name+" "+fn.Name.Name)
			}
			n := namesOf(fn, "runBody") - calledBare(fn, "runBody")
			if fn.Name.Name == "runBody" {
				n-- // its own declaration
			}
			if n != 0 {
				t.Errorf("%s: func %s uses runBody as a value", name, fn.Name.Name)
			}
			if c := calledBare(fn, "runBody"); c > 0 {
				uses += c
				callers = append(callers, name+" "+fn.Name.Name)
			}
		}
	}
	sort.Strings(exported)
	sort.Strings(callers)
	if want := []string{"probe.go RunUnfiltered", "routerd.go Run"}; !reflect.DeepEqual(callers, want) || uses != 2 {
		t.Errorf("runBody is called %d times, from %v; want once each from %v", uses, callers, want)
	}
	// RT-1043b2: Status (the client behind --status, entered with the proof like Run; its own
	// test is TestStatusIsReachedThroughTheProofOnly), its probe twin, and the three readers
	// of the machine cmd/nmbd hands in, none of which is a way into either body. RT-1043b4:
	// RedirectStderr, the descriptor move the body calls behind the proof (no way in either).
	// SPD-1: Results, the results client, which checks the proof first as Status does, and
	// ResultsUnfiltered, which exists only in the nmbprobe build, as StatusUnfiltered.
	// FIX-clock: ClockSyncSource, like ClockSynced a read of the machine (adjtimex, one lstat).
	// M-04a: SpeedTest, the speed test client, which checks the proof first as Status does, and
	// SpeedTestUnfiltered, only in the nmbprobe build.
	want := []string{"bootsrc.go NewBootSource", "callroot_general.go CallRoot", // P-02: root update CLI, called by cmd/nmbd behind Require
		"clocksync.go ClockSyncSource", "clocksync.go ClockSynced", "memory.go ReadMemory", "probe.go ResultsUnfiltered",
		"probe.go RunUnfiltered", "probe.go SpeedTestUnfiltered", "probe.go StatusUnfiltered", "resultscli.go Results",
		"routerd.go RefuseStart", "routerd.go Run", "signals.go Signals", "speedcli.go SpeedTest", "statuscli.go Status",
		"stderrfd.go RedirectStderr"}
	if !reflect.DeepEqual(exported, want) {
		t.Errorf("exported functions of the package:\n  %v\nwant exactly (a new one is a new way in and needs review):\n  %v", exported, want)
	}
}

// namesOf counts the identifiers called name in a declaration.
func namesOf(d ast.Decl, name string) int {
	n := 0
	ast.Inspect(d, func(x ast.Node) bool {
		if id, ok := x.(*ast.Ident); ok && id.Name == name {
			n++
		}
		return true
	})
	return n
}

// calledBare counts the calls name(...) in a declaration.
func calledBare(d ast.Decl, name string) int {
	n := 0
	ast.Inspect(d, func(x ast.Node) bool {
		if call, ok := x.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == name {
				n++
			}
		}
		return true
	})
	return n
}

// B-R02, B-R03: Run is the check of the proof, the state text taken from the proof (and, for the
// status record, the default action the proof's own question saw the kernel take), and the
// body: its first statement is "if err := p.Check(); err != nil { return RefuseStart(...) }".
// A statement before the check, or a check that does not return, fails here whatever it does.
func TestRunChecksTheProofFirst(t *testing.T) {
	src, err := os.ReadFile("routerd.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "routerd.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"if err := p.Check(); err != nil { return RefuseStart(d.Clock, d.Stderr, err) }",
		"d.sandbox, d.seccompDefault = p.State().String(), seccompDefaultErrno",
		"return runBody(d)",
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "Run" {
			continue
		}
		var got []string
		for _, st := range fn.Body.List {
			got = append(got, strings.Join(strings.Fields(string(src[fset.Position(st.Pos()).Offset:fset.Position(st.End()).Offset])), " "))
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("func Run is\n  %s\nwant exactly\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
		params := fn.Type.Params.List
		if len(params) != 2 || !selects(params[0].Type, "sandbox", "Proof") {
			t.Fatal("the first parameter of Run is not a sandbox.Proof, by value")
		}
		return
	}
	t.Fatal("no func Run in routerd.go")
}

// B-R03: the proof cannot be forged with the language's back doors from here: no file of this
// package, with or without a build constraint, imports reflect or unsafe, uses cgo, or carries
// a go:linkname line (which could name sandbox's unexported parts or runBody from elsewhere).
// cmd/nmbd has the same test. A package that does import them and reaches this one is a new
// package of the router build, which router:deps refuses.
func TestNoBackDoorImports(t *testing.T) {
	for name, f := range allFiles(t) {
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if path == "reflect" || path == "unsafe" || path == "C" {
				t.Errorf("%s imports %s", name, path)
			}
		}
		if hasDirective(f, "go:linkname") {
			t.Errorf("%s has a go:linkname line", name)
		}
	}
}

// hasDirective reports whether a comment of the file holds the text.
func hasDirective(f *ast.File, text string) bool {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.Contains(c.Text, text) {
				return true
			}
		}
	}
	return false
}

// envCall: a selector that reads the process environment.
func envCall(n ast.Node) string {
	for _, name := range []string{"Getenv", "LookupEnv", "Environ", "ExpandEnv", "Clearenv", "Setenv"} {
		if selects(n, "os", name) || selects(n, "syscall", name) {
			return name
		}
	}
	return ""
}

// B-R03, second check finding 1 (plant b): the daemon body reads no variable of the
// environment (brief 3.2: only the three of applyProfile are read, in cmd/nmbd), so no
// variable can switch anything in it. Neither does it read the command line.
func TestTheBodyReadsNoEnvironment(t *testing.T) {
	for name, f := range allFiles(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			if call := envCall(n); call != "" {
				t.Errorf("%s reads the environment (%s)", name, call)
			}
			if selects(n, "os", "Args") {
				t.Errorf("%s reads the command line", name)
			}
			return true
		})
		for _, im := range f.Imports {
			if im.Path.Value == `"flag"` {
				t.Errorf("%s imports flag", name)
			}
		}
	}
}
