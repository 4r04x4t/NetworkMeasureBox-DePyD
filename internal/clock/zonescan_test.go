package clock_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// zoneCalls are the calls that load a zone outside the confined loader (brief C-05 3.3).
func zoneCalls() []string { return []string{"LoadLocation", "LoadLocationFromTZData"} }

// zoneAllowed reports whether a module-relative folder may load zones: the clock (the confined
// loader) and the test bed (its embedded fixture zones, F-06a notes 2 point 3).
func zoneAllowed(dir string) bool {
	return dir == "internal/clock" || dir == "internal/testbed" || strings.HasPrefix(dir, "internal/testbed/")
}

// zoneFindings lists the zone loads of one Go source.
func zoneFindings(fset *token.FileSet, name string, src any) ([]string, error) {
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	local := ""
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "time" {
			local = "time"
			if im.Name != nil {
				local = im.Name.Name
			}
		}
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := n.(*ast.SelectorExpr)
		if !ok || local == "" {
			return true
		}
		if id, ok := s.X.(*ast.Ident); ok && id.Name == local && slices.Contains(zoneCalls(), s.Sel.Name) {
			out = append(out, fset.Position(s.Pos()).String()+": time."+s.Sel.Name)
		}
		return true
	})
	return out, nil
}

// T-C05-15, zone half (treecheck.Zones of the brief, here as a test of the clock: see the notes):
// no Go file of the module outside the two allowed places loads a zone.
func TestNoZoneLoadsOutsideClock(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	var found []string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() && (strings.HasPrefix(e.Name(), ".") && rel != "." || e.Name() == "testdata") {
			return filepath.SkipDir
		}
		if e.IsDir() || !strings.HasSuffix(p, ".go") || zoneAllowed(path.Dir(rel)) {
			return nil
		}
		hits, ferr := zoneFindings(fset, p, nil)
		found = append(found, hits...)
		return ferr
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("zones loaded outside internal/clock and internal/testbed:\n%s", strings.Join(found, "\n"))
	}
}

// T-C05-15: the fixtures that must fail are found (a product file and a test file).
func TestZoneScanFindsFixtures(t *testing.T) {
	fixtures := map[string]string{
		"product.go": "package p\nimport \"time\"\nvar _, _ = time.LoadLocation(\"UTC\")\n",
		"x_test.go":  "package p\nimport tm \"time\"\nvar _, _ = tm.LoadLocationFromTZData(\"UTC\", nil)\n",
	}
	for name, src := range fixtures {
		got, err := zoneFindings(token.NewFileSet(), name, src)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %v %v", name, got, err)
		}
	}
	if zoneAllowed("internal/netaddr") || !zoneAllowed("internal/testbed/clock") {
		t.Fatal("the allowed places are wrong")
	}
}
