package main

import (
	"bytes"
	"go/ast"
	"io"
	"os"
	"reflect"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/sandbox"
)

// The tests of how main hands what sandbox.Install returned to the daemon (verifier finding 2
// of RT-1043b1; B-R02, B-R03, A3-R06). Four planted faults passed every test before them: a
// constant state given to startDaemon, an environment switch after Install, a file touched
// before Require, the refusal line on stdout. The behaviour tests run entry, which is all of
// main but os.Exit, with a recording system; the source tests hold what behaviour cannot show.
//
// Since the second check (finding 1) a test of this package cannot make a sandbox.Outcome
// that says anything but "disabled" either: that is the point of the type. The states
// "unsupported" and "failed" and the proof of an installed filter are tested in
// internal/sandbox, where they can be made; here the real sandbox.Install runs in a child
// process (TestRealBinary..., profile_router_test.go), which gives "unsupported" on the PC
// and under qemu-mips-static.

// recSystem is a system that records: which mode install was asked for, the order of the
// calls, and what the daemon function was given.
type recSystem struct {
	state  sandbox.Outcome
	order  []string
	modes  []sandbox.Mode
	states []sandbox.Outcome
	// jsons is what the status function was given for --json, one per call.
	jsons []bool
	// env answers getenv by name; a name it does not hold is unset. nil: every name is "1".
	env map[string]string
	// The daemon writes these to the streams it was given, so that a swapped stream shows.
	toStdout, toStderr string
	code               int
}

//nmb:allow-long one recorder per hook of the system
func (r *recSystem) system() system {
	note := func(what string) { r.order = append(r.order, what) }
	return system{
		install: func(m sandbox.Mode) sandbox.Outcome {
			note("install")
			r.modes = append(r.modes, m)
			return r.state
		},
		// By default every variable is set and valid, so that a switch on any name that
		// takes "1" would be taken; the tables of envTable answer by name.
		getenv: func(name string) string {
			note("getenv")
			if r.env == nil {
				return "1"
			}
			return r.env[name]
		},
		setProcs: func(int) int { note("set"); return 0 },
		setLimit: func(int64) int64 { note("set"); return 0 },
		setGC:    func(int) int { note("set"); return 0 },
		writeOOM: func(string) error { note("oom"); return nil },
		build:    func() (*debug.BuildInfo, bool) { note("build"); return fakeInfo() },
		daemon: func(state sandbox.Outcome, stdout, stderr io.Writer) int {
			note("daemon")
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
		status: func(state sandbox.Outcome, asJSON bool, stdout, stderr io.Writer) int {
			note("status")
			r.states = append(r.states, state)
			r.jsons = append(r.jsons, asJSON)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
		results: func(state sandbox.Outcome, _ bool, stdout, stderr io.Writer) int {
			note("results")
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
		speed: func(state sandbox.Outcome, _ bool, stdout, stderr io.Writer) int {
			note("speed")
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
		webPassword: func(state sandbox.Outcome, _ bool, stdout, stderr io.Writer) int {
			note("webPassword")
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
		speedDirect: func(state sandbox.Outcome, stdout, stderr io.Writer) int {
			note("speedDirect")
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
		rtrConsent: func(state sandbox.Outcome, withdraw bool, stdout, stderr io.Writer) int {
			note("rtrConsent:" + strconv.FormatBool(withdraw))
			r.states = append(r.states, state)
			_, _ = io.WriteString(stdout, r.toStdout)
			_, _ = io.WriteString(stderr, r.toStderr)
			return r.code
		},
	}
}

// allStates are the outcomes a test of this package can hold: the zero value and what
// sandbox.Install gives when it is not asked to install. Both say "disabled"; no other can be
// made outside internal/sandbox.
func allStates() []sandbox.Outcome {
	return []sandbox.Outcome{{}, sandbox.Install(sandbox.Off)}
}

// envTable are environments by name: the switches a bypass would read, set to the values such
// switches take, next to valid and invalid values of the three variables the profile reads.
func envTable() []map[string]string {
	return []map[string]string{
		{},
		{"NMB_LAB": "yes"},
		{"NMB_LAB": "1", "NMB_NO_SANDBOX": "1", "NMB_SANDBOX": "off", "NMBD_DEBUG": "true", "NMB_UNSAFE": "yes", "NMB_PROFILE": "full"},
		{"GOMAXPROCS": "2", "GOMEMLIMIT": "off", "GOGC": "off"},
		{"GOMAXPROCS": "yes", "GOMEMLIMIT": "yes", "GOGC": "yes", "NMB_LAB": "yes"},
		{"container": "ujail", "NMB_LAB": "yes", "LAB": "yes", "DEBUG": "1"},
	}
}

// refusalCase is one invocation of a router mode in one sandbox state and environment.
type refusalCase struct {
	state sandbox.Outcome
	env   map[string]string
	args  []string
}

// refusalCases are --daemon, --status, --status --json and --results in every state a test of this
// package can hold and every environment of envTable.
func refusalCases() []refusalCase {
	var out []refusalCase
	for _, state := range allStates() {
		for _, env := range envTable() {
			for _, args := range [][]string{{"--daemon"}, {"--status"}, {"--status", "--json"}, {"--results"}, {"--outages"}} {
				out = append(out, refusalCase{state: state, env: env, args: args})
			}
		}
	}
	return out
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
		if !reflect.DeepEqual(rec.states, []sandbox.Outcome{state}) {
			t.Errorf("install returned %s: the daemon was given %v", state.State(), rec.states)
		}
		if !reflect.DeepEqual(rec.modes, []sandbox.Mode{sandboxMode}) || rec.order[0] != "install" {
			t.Errorf("state %s: install modes %v, call order %v; want one install with the profile's mode, first", state.State(), rec.modes, rec.order)
		}
		if code != 41 || out.String() != "to stdout\n" || errOut.String() != "to stderr\n" {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q", state.State(), code, out.String(), errOut.String())
		}
	}
}

// B-R25, A3-R06: --status gets the state install returned and the two streams as they are, as
// --daemon does, with whether --json was given; its code is the exit code. The daemon function
// is not entered.
func TestEntryHandsTheInstalledStateToTheStatus(t *testing.T) {
	for _, state := range allStates() {
		for _, c := range []struct {
			args     []string
			wantJSON bool
		}{{[]string{"--status"}, false}, {[]string{"--status", "--json"}, true}} {
			rec := &recSystem{state: state, toStdout: "to stdout\n", toStderr: "to stderr\n", code: 43}
			var out, errOut bytes.Buffer
			code := entry(rec.system(), c.args, &out, &errOut)
			if !reflect.DeepEqual(rec.states, []sandbox.Outcome{state}) || !reflect.DeepEqual(rec.jsons, []bool{c.wantJSON}) {
				t.Errorf("%q: the status function was given %v, json %v", c.args, rec.states, rec.jsons)
			}
			if !reflect.DeepEqual(rec.modes, []sandbox.Mode{sandboxMode}) || rec.order[0] != "install" || rec.order[len(rec.order)-1] != "status" {
				t.Errorf("%q: install modes %v, call order %v", c.args, rec.modes, rec.order)
			}
			if code != 43 || out.String() != "to stdout\n" || errOut.String() != "to stderr\n" {
				t.Errorf("%q: exit %d, stdout %q, stderr %q", c.args, code, out.String(), errOut.String())
			}
		}
	}
}

// A3-R06: the filter is asked for in every mode of the program, before anything else, and the
// daemon and status functions are entered by --daemon and --status only.
func TestEntryInstallsFirstInEveryMode(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"--version"}, {"--bogus"}, {}, {"--daemon", "--help"}, {"--json"}, {"--status", "--help"},
		{"--daemon", "--status"}, {"--results", "--json"}, {"--results", "--status"}, {"--results", "--daemon"},
		{"--outages", "--json"}, {"--outages", "--results"}} {
		rec := &recSystem{}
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
	if !same(sys.install, sandbox.Install) || !same(sys.daemon, startDaemon) || !same(sys.status, startStatus) || !same(sys.results, startResults) ||
		!same(sys.getenv, os.Getenv) || !same(sys.writeOOM, writeOOM) {
		t.Fatal("machine() does not hand out sandbox.Install, startDaemon, startStatus, os.Getenv and writeOOM themselves")
	}
	v := reflect.ValueOf(sys)
	for i := 0; i < v.NumField(); i++ {
		// the router build has no RTR engine: its rtrConsent stays nil (package M-08)
		if name := v.Type().Field(i).Name; name == "rtrConsent" && !rtrBuild {
			if !v.Field(i).IsNil() {
				t.Errorf("machine() sets rtrConsent in a build without RTR")
			}
			continue
		}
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
// entry is exactly its three statements: install, applyProfile, run with the daemon and the
// status closure, which pass the state on. A statement added before, between or after them (a variable read that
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
			"if code, done := ooklaCommand(state, args, stdout, stderr); done { return code }",
			"if code, ok := configEntry(state, args, stdout, stderr); ok { return code }",
			"return run(args, stdout, stderr, sys.build, func(out, errOut io.Writer) int { return sys.daemon(state, out, errOut) }, func(asJSON bool, out, errOut io.Writer) int { return sys.status(state, asJSON, out, errOut) }, func(outages bool, out, errOut io.Writer) int { return sys.results(state, outages, out, errOut) }, func(cancel bool, out, errOut io.Writer) int { return sys.speed(state, cancel, out, errOut) }, func(clear bool, out, errOut io.Writer) int { return sys.webPassword(state, clear, out, errOut) }, func(out, errOut io.Writer) int { return sys.speedDirect(state, out, errOut) }, rtrConsentOf(sys, state))",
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
		// P-10a: the password from standard input, behind the filter (startWebPassword)
		"profile_full.go configEntry: os.Stdin",   // P-02: the yes of --update-apply, behind the filter (updateEntry)
		"profile_full.go setWebPassword: os.File", // the type of its input, which startWebPassword gives
		"profile_full.go startWebPassword: os.Stdin",
		"profile_full.go toolEntry: os.Stdin", // P-09s: the add-on check's request (addonCheck), behind the filter
		"profile_router.go routerDeps: os.Getpid",
		// S-01r: the password from standard input, behind the filter (startWebPassword)
		"profile_router.go setWebPassword: os.ModeCharDevice",
		"profile_router.go setWebPassword: os.Stdin",
		"profile_router.go tcpRmemMax: os.ReadFile", // FIX-rcvbuf: the autotuning ceiling, read-only
	}
	if got := osUse(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("uses of os, syscall and filepath in cmd/nmbd:\n  %s\nwant exactly:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// B-R03, B-R25: what cmd/nmbd names of package sandbox: Install once (in machine), Require
// four times (in startDaemon, startStatus, startResults and, M-04a, startSpeedTest of the router
// profile, whose bodies
// TestStartDaemonIsRequireThenRun holds, and six more in startDaemon, startStatus, startResults,
// startSpeedTest, startSpeedDirect and startWebPassword of the full profile:
// TestFullStartsAreRequireThenRun; one more in configEntry of the full build, SETTINGS-ALL), the type of what goes from the one to the other,
// and the mode. It names no state and, above all, no Proof: the proof exists in this package only
// as the value Require returned, handed straight to routerd.Run. A sandbox.Proof{} written
// down here (the only one that could be) is a new name and fails, before Run would refuse it.
func TestSandboxNamesAreTheReviewedOnes(t *testing.T) {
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
	if uses["Install"] != 1 || uses["Require"] != 21 { // N-03 part 3: modeEntry; C-02c: importPython; P-02: updateEntry; N-07: wifiEntry; P-09s: addonCheck; TS-INSTALL: --tailscale-key-login; G6: selftest
		t.Fatalf("sandbox.Install named %d times and sandbox.Require %d times in cmd/nmbd; want 1 and 21 (all uses: %v)", uses["Install"], uses["Require"], uses)
	}
	for name := range uses {
		switch name {
		case "Install", "Require", "Outcome", "Mode", "On", "Off":
		default:
			t.Errorf("cmd/nmbd names sandbox.%s", name)
		}
	}
}
