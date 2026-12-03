package main

// M-17 and P-10a: the source checks of the speed test commands of the full build: the product
// wires general.Main as the run of --speedtest-direct, behind sandbox.Require, in one place. Read in every build, as
// daemon_source_test.go.

import (
	"go/ast"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// reviewedSpeedDirect is the whole body of startSpeedDirect in profile_full.go (M-17; P-10a,
// owner decision of 2026-12-02): sandbox.Require and the refusal first, then general.Main. The
// foreground run is no way around the fence.
var reviewedSpeedDirect = []string{
	"_, err := sandbox.Require(state)",
	"if err != nil { return routerd.RefuseStart(clock.New(nil, nil), stderr, err) }",
	"return general.Main(stdout, stderr)",
}

// M-17, F11: startSpeedDirect of the full build is exactly the reviewed body, so general.Main
// is the run of --speedtest-direct and is reached behind sandbox.Require only; profile_full.go
// names general.Main nowhere else (--speedtest is the service's client:
// TestFullStartsAreRequireThenRun). general.Once is proven with fake engines in its own package.
func TestFullSpeedDirectRunsGeneralMain(t *testing.T) {
	got := bodyText(t, "profile_full.go", "startSpeedDirect")
	if !reflect.DeepEqual(got, reviewedSpeedDirect) {
		t.Errorf("startSpeedDirect in profile_full.go is\n  %q\nreviewed\n  %q", got, reviewedSpeedDirect)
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
		t.Errorf("profile_full.go refers to general.Main %d times, reviewed once (in startSpeedDirect)", mains)
	}
}

// M-17, F11: machine (what main hands entry) sets speed to startSpeedTest and speedDirect to
// startSpeedDirect of the profile, each once.
func TestMachineWiresTheSpeedTests(t *testing.T) {
	_, files := parseDir(t)
	fn := funcDecl(files["main.go"], "machine")
	found := map[string]int{}
	ast.Inspect(fn, func(n ast.Node) bool {
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			k, _ := kv.Key.(*ast.Ident)
			v, _ := kv.Value.(*ast.Ident)
			if k != nil && v != nil {
				found[k.Name+": "+v.Name]++
			}
		}
		return true
	})
	if found["speed: startSpeedTest"] != 1 || found["speedDirect: startSpeedDirect"] != 1 {
		t.Errorf("machine in main.go wires %v; want speed: startSpeedTest and speedDirect: startSpeedDirect once each", found)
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
