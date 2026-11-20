package main

import (
	"bytes"
	"go/ast"
	"io"
	"os"
	"reflect"
	"runtime/debug"
	"sort"
	"strings"
	"testing"

	"nmb/internal/sandbox"
)

// The tests of how main hands the sandbox state to the daemon (verifier finding 2 of
// RT-1043b1; B-R02, B-R03, A3-R06). Four planted faults passed every test before them: a
// constant state given to startDaemon, an environment switch after Install, a file touched
// before Require, the refusal line on stdout. The behaviour tests run entry, which is all of
// main but os.Exit, with a recording system; the source tests hold what behaviour cannot show.

// recSystem is a system that records: which mode install was asked for, the order of the
// calls, and what the daemon function was given.
type recSystem struct {
	state  sandbox.State
	order  []string
	modes  []sandbox.Mode
	states []sandbox.State
	// The daemon writes these to the streams it was given, so that a swapped stream shows.
	toStdout, toStderr string
	code               int
}

func (r *recSystem) system() system {
	note := func(what string) { r.order = append(r.order, what) }
	return system{
		install: func(m sandbox.Mode) sandbox.State {
			note("install")
			r.modes = append(r.modes, m)
			return r.state
		},
		// Every variable is set and valid, so that a switch on any name would be taken.
		getenv:   func(string) string { note("getenv"); return "1" },
		setProcs: func(int) int { note("set"); return 0 },
		setLimit: func(int64) int64 { note("set"); return 0 },
		setGC:    func(int) int { note("set"); return 0 },
		writeOOM: func(string) error { note("oom"); return nil },
		build:    func() (*debug.BuildInfo, bool) { note("build"); return fakeInfo() },
		daemon: func(state sandbox.State, stdout, stderr io.Writer) int {
			note("daemon")
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
	}
}

// allStates are the states of sandbox.Install and one that does not exist.
func allStates() []sandbox.State {
	return []sandbox.State{sandbox.Disabled, sandbox.Installed, sandbox.Unsupported, sandbox.Failed, sandbox.State(99)}
}

// B-R02, A3-R06: entry installs the filter first, with the profile's mode, exactly once, and
// --daemon gets the state install returned, whatever it is, and the two streams as they are;
// its code is the exit code. A constant state, a state changed on the way, or a swapped stream
// fails here.
func TestEntryHandsTheInstalledStateToTheDaemon(t *testing.T) {
	// The variable of the planted fault, and the three of the profile: none may switch anything.
	for _, name := range []string{"NMB_NO_SANDBOX", "NMB_SANDBOX", "NMBD_DEBUG"} {
		t.Setenv(name, "1")
	}
	for _, state := range allStates() {
		rec := &recSystem{state: state, toStdout: "to stdout\n", toStderr: "to stderr\n", code: 41}
		var out, errOut bytes.Buffer
		code := entry(rec.system(), []string{"--daemon"}, &out, &errOut)
		if !reflect.DeepEqual(rec.states, []sandbox.State{state}) {
			t.Errorf("install returned %s: the daemon was given %v", state, rec.states)
		}
		if !reflect.DeepEqual(rec.modes, []sandbox.Mode{sandboxMode}) || rec.order[0] != "install" {
			t.Errorf("state %s: install modes %v, call order %v; want one install with the profile's mode, first", state, rec.modes, rec.order)
		}
		if code != 41 || out.String() != "to stdout\n" || errOut.String() != "to stderr\n" {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q", state, code, out.String(), errOut.String())
		}
	}
}

// A3-R06: the filter is asked for in every mode of the program, before anything else, and the
// daemon function is entered by --daemon only.
func TestEntryInstallsFirstInEveryMode(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"--version"}, {"--bogus"}, {}, {"--daemon", "--help"}} {
		rec := &recSystem{state: sandbox.Unsupported}
		var out, errOut bytes.Buffer
		entry(rec.system(), args, &out, &errOut)
		if len(rec.order) == 0 || rec.order[0] != "install" || len(rec.modes) != 1 || len(rec.states) != 0 {
			t.Errorf("%q: call order %v, daemon entered %d times", args, rec.order, len(rec.states))
		}
	}
}

// machine is the real system: sandbox.Install and the profile's startDaemon, nothing between.
func TestMachineIsTheRealSystem(t *testing.T) {
	sys := machine()
	same := func(a, b any) bool { return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer() }
	if !same(sys.install, sandbox.Install) || !same(sys.daemon, startDaemon) || !same(sys.getenv, os.Getenv) || !same(sys.writeOOM, writeOOM) {
		t.Fatal("machine() does not hand out sandbox.Install, startDaemon, os.Getenv and writeOOM themselves")
	}
	v := reflect.ValueOf(sys)
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).IsNil() {
			t.Errorf("machine() leaves %s unset", v.Type().Field(i).Name)
		}
	}
}

// stmtText is the source text of a node of main.go.
func stmtText(t *testing.T, src []byte, files map[string]*ast.File, n ast.Node) string {
	t.Helper()
	base := int(files["main.go"].FileStart)
	return strings.Join(strings.Fields(string(src[int(n.Pos())-base:int(n.End())-base])), " ")
}

// B-R02, B-R03, A3-R06 in the source: main is the one call of entry with the real system, and
// entry is exactly its three statements: install, applyProfile, run with the daemon closure that
// passes the state on. A statement added before, between or after them (a variable read that
// replaces the state, a file touched before sandbox.Require) fails here, whatever it does.
func TestMainAndEntryAreExactlyTheHandOff(t *testing.T) {
	_, files := parseDir(t)
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"main": {"os.Exit(entry(machine(), os.Args[1:], os.Stdout, os.Stderr))"},
		"entry": {
			"state := sys.install(sandboxMode)",
			"applyProfile(sys.getenv, sys.setProcs, sys.setLimit, sys.setGC, sys.writeOOM, stderr)",
			"return run(args, stdout, stderr, sys.build, func(out, errOut io.Writer) int { return sys.daemon(state, out, errOut) })",
		},
	}
	for name, stmts := range want {
		fn := funcDecl(files["main.go"], name)
		if fn == nil {
			t.Fatalf("no func %s in main.go", name)
		}
		var got []string
		for _, st := range fn.Body.List {
			got = append(got, stmtText(t, src, files, st))
		}
		if !reflect.DeepEqual(got, stmts) {
			t.Errorf("func %s is\n  %s\nwant exactly\n  %s", name, strings.Join(got, "\n  "), strings.Join(stmts, "\n  "))
		}
	}
}

// pkgSelector is "pkg.Name" when n is a selector on a plain name.
func pkgSelector(n ast.Node) (pkg, name string, ok bool) {
	sel, isSel := n.(*ast.SelectorExpr)
	if !isSel {
		return "", "", false
	}
	x, isID := sel.X.(*ast.Ident)
	if !isID {
		return "", "", false
	}
	return x.Name, sel.Sel.Name, true
}

// processPackage: the packages that reach the process, the environment and the file system.
func processPackage(pkg string) bool {
	return pkg == "os" || pkg == "syscall" || pkg == "filepath" || pkg == "ioutil"
}

// declUse adds "where: pkg.Name" for every use of a process package in one declaration.
func declUse(where string, d ast.Decl, seen map[string]bool) {
	if fn, ok := d.(*ast.FuncDecl); ok {
		where += " " + fn.Name.Name
	} else {
		where += " (not in a function)"
	}
	ast.Inspect(d, func(n ast.Node) bool {
		if pkg, name, ok := pkgSelector(n); ok && processPackage(pkg) {
			seen[where+": "+pkg+"."+name] = true
		}
		return true
	})
}

// osUse lists "file function: os.Name" for every use of package os, syscall or filepath in the
// product files of cmd/nmbd.
func osUse(t *testing.T) []string {
	t.Helper()
	_, files := parseDir(t)
	seen := map[string]bool{}
	for name, f := range files {
		for _, d := range f.Decls {
			declUse(name, d, seen)
		}
	}
	var out []string
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// B-R02, B-R03: cmd/nmbd touches the process and the file system in these places only. A read
// of the environment anywhere but the one handed to applyProfile, or a file call (os.Stat,
// os.Open, ...) anywhere, is a new line here and fails: nothing is opened before
// sandbox.Require, and no variable or file leads around it.
func TestEveryUseOfTheProcessIsListed(t *testing.T) {
	want := []string{
		"main.go machine: os.Getenv",
		"main.go main: os.Args",
		"main.go main: os.Exit",
		"main.go main: os.Stderr",
		"main.go main: os.Stdout",
		"main.go writeOOM: os.WriteFile",
		"profile_router.go routerDeps: os.Getpid",
	}
	if got := osUse(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("uses of os, syscall and filepath in cmd/nmbd:\n  %s\nwant exactly:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// B-R03: no product file of cmd/nmbd names a sandbox state or builds one: the state comes from
// sandbox.Install (named once, in machine) and goes to sandbox.Require (named once, in
// daemonMode) untouched.
func TestNoSandboxStateIsNamed(t *testing.T) {
	_, files := parseDir(t)
	uses := map[string]int{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if pkg, name, ok := pkgSelector(n); ok && pkg == "sandbox" {
				uses[name]++
			}
			return true
		})
	}
	if uses["Install"] != 1 || uses["Require"] != 1 {
		t.Fatalf("sandbox.Install named %d times and sandbox.Require %d times in cmd/nmbd; want 1 and 1 (all uses: %v)", uses["Install"], uses["Require"], uses)
	}
	for name := range uses {
		switch name {
		case "Install", "Require", "State", "Mode", "On", "Off":
		default:
			t.Errorf("cmd/nmbd names sandbox.%s", name)
		}
	}
}
