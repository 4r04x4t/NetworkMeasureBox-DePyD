//go:build !router

package rtr

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// T-08-02 (REQ-RM-0060, REQ-RM-1416, REQ-RM-0064, M08-R1): no process, no external client, no
// cgo in the engine's tree; nothing of components/open-rmbt.
func TestNoProcessNoCgo(t *testing.T) {
	for _, dir := range []string{".", "rmbt"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v", dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			checkFile(t, f)
		}
	}
}

func checkFile(t *testing.T, f string) {
	t.Helper()
	src, err := os.ReadFile(f) // #nosec G304 -- the package's own files
	if err != nil {
		t.Fatal(err)
	}
	af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range af.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		if p == "os/exec" || p == "C" || p == "syscall" || p == "net/http" {
			t.Errorf("%s imports %s", f, p)
		}
	}
	if strings.Contains(string(src), "rmbt-client") {
		t.Errorf("%s names the external client", f)
	}
}
