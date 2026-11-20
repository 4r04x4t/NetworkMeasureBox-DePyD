package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/sandbox"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// runRoot makes a run root with the daemon's folder, as router:seccomp-trace does.
func runRoot(t *testing.T) string {
	t.Helper()
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(run, "root")
	for _, d := range []struct {
		path string
		mode os.FileMode
	}{{root, 0o700}, {filepath.Join(root, folderName), folderMode}} {
		if err := os.Mkdir(d.path, d.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d.path, d.mode); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The trace workload: --once runs the daemon through its start and its clean stop, in a state
// in which nmbd itself refuses (the probe skips sandbox.Require by design), and says so in its
// sandbox_state line. A second run finds the clean marker of the first.
func TestOnceRunsStartAndCleanStop(t *testing.T) {
	root := runRoot(t)
	for run, wantStop := range []string{"clean", "clean"} {
		var out, errOut bytes.Buffer
		if code := runProbe(&out, &errOut, root); code != 0 || errOut.Len() != 0 {
			t.Fatalf("run %d: exit %d, stderr %q", run, code, errOut.String())
		}
		text := out.String()
		for _, want := range []string{`"event":"component_start"`, `"event":"sandbox_state"`, `"state":"unsupported"`, `"event":"component_stop"`} {
			if !strings.Contains(text, want) {
				t.Errorf("run %d: no %s in %s", run, want, text)
			}
		}
		data, err := os.ReadFile(filepath.Join(root, folderName, "run.json")) // #nosec G304 -- a file of the test's own folder
		var marker map[string]any
		if err != nil || json.Unmarshal(data, &marker) != nil || marker["stop"] != wantStop {
			t.Fatalf("run %d: run.json %q, %v", run, data, err)
		}
	}
}

func runProbe(out, errOut *bytes.Buffer, root string) int {
	return run([]string{"--run-root", root, "--uid", strconv.Itoa(os.Getuid()), "--once"}, out, errOut, sandbox.Unsupported)
}

func TestUsage(t *testing.T) {
	root := runRoot(t)
	for _, args := range [][]string{{}, {"--once"}, {"--run-root", "relative", "--uid", "1"}, {"--run-root"}, {"--bogus"},
		{"--run-root", root}, {"--run-root", root, "--uid", "-1"}, {"--run-root", root, "--uid", "4294967295"}, {"--run-root", root, "--uid", "1", "extra"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut, sandbox.Unsupported); code != exitUsage || out.Len() != 0 {
			t.Errorf("%q: exit %d, stdout %q", args, code, out.String())
		}
	}
}

// The probe installs the filter as its first statement, exactly as nmbd does, so the trace
// after the first seccomp call is the daemon's own path.
func TestInstallIsFirst(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" {
			continue
		}
		as, ok := fn.Body.List[0].(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 {
			t.Fatal("the first statement of main is not state := sandbox.Install(sandbox.On)")
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		sel, isSel := call.Fun.(*ast.SelectorExpr)
		if !ok || !isSel || sel.Sel.Name != "Install" {
			t.Fatal("the first statement of main is not state := sandbox.Install(sandbox.On)")
		}
		return
	}
	t.Fatal("no func main")
}

// The trace must hold only calls the daemon makes: the probe asks for no uid itself.
func TestProbeDoesNotCallGetuid(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "os.Getuid") || strings.Contains(string(src), "syscall.Getuid") {
		t.Fatal("daemonprobe calls getuid: the trace would allow a call nmbd does not make")
	}
}

// B-R03, verifier finding 12: router:probes finds this helper inside a package by its marker,
// whatever the file is called. The step's list and the program must name the same text, and a
// usage error prints it.
func TestMarkerIsWhatTheBuildStepLooksFor(t *testing.T) {
	script, err := os.ReadFile("../probes.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "'"+marker+"'") {
		t.Fatalf("tools/router/probes.sh does not look for %q", marker)
	}
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut, sandbox.Unsupported); code != exitUsage || !strings.HasPrefix(errOut.String(), marker) {
		t.Fatalf("usage error: exit %d, stderr %q", code, errOut.String())
	}
}
