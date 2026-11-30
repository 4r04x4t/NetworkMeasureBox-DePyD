package main

// M-17: the source checks of --speedtest of the full build: the product wires general.Main as
// the run, through an argument and not through a package-level hook. Read in every build, as
// daemon_source_test.go.

import (
	"go/ast"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// reviewedSpeedTest is the whole body of startSpeedTest in profile_full.go (M-17): it hands
// general.Main to speedTest. main wires startSpeedTest (TestMachineWiresTheFullSpeedTest).
var reviewedSpeedTest = []string{`return speedTest(general.Main, cancel, stdout, stderr)`}

// M-17: startSpeedTest of the full build is exactly the reviewed body, so general.Main is the run
// of the product; profile_full.go names general.Main nowhere else. TestEntrySpeedTestRunsTheGeneralRun
// proves speedTest with fake engines.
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
		t.Errorf("profile_full.go refers to general.Main %d times, reviewed once (in startSpeedTest)", mains)
	}
}

// M-17: machine (what main hands entry) sets speed to startSpeedTest of the profile.
func TestMachineWiresTheFullSpeedTest(t *testing.T) {
	_, files := parseDir(t)
	fn := funcDecl(files["main.go"], "machine")
	found := 0
	ast.Inspect(fn, func(n ast.Node) bool {
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			k, _ := kv.Key.(*ast.Ident)
			v, _ := kv.Value.(*ast.Ident)
			if k != nil && k.Name == "speed" && v != nil && v.Name == "startSpeedTest" {
				found++
			}
		}
		return true
	})
	if found != 1 {
		t.Errorf("machine in main.go sets speed: startSpeedTest %d times, want 1", found)
	}
}

// No assembly, C or object file can sit beside the Go files of cmd/nmbd (a .s file could
// define or overwrite a symbol of package main past every Go source check).
func TestNoNonGoSources(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".s", ".c", ".h", ".cc", ".cpp", ".cxx", ".m", ".f", ".syso", ".swig", ".swigcxx", ".o", ".a":
			t.Errorf("%s: a non-Go source in cmd/nmbd", e.Name())
		}
	}
}

// asExpr is n as an expression, or nil.
func asExpr(n ast.Node) ast.Expr {
	e, _ := n.(ast.Expr)
	return e
}
