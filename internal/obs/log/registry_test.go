package log

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"
)

type registryFile struct {
	Components []struct {
		Code         string   `json:"code"`
		FileSink     bool     `json:"file_sink"`
		PersistLevel string   `json:"persist_level"`
		Packages     []string `json:"packages"`
	} `json:"components"`
	Libraries []struct {
		Package string `json:"package"`
	} `json:"libraries"`
	NoRuntime []struct {
		Packages []string `json:"packages"`
	} `json:"no_runtime"`
}

// workPlanPackages are the packages of the work plan's tables 3.0-3.6
// (docs/NATIVE_WORK_PLAN.md@8e9675a; U-02 and S-02 stand for their series).
func workPlanPackages() []string {
	var out []string
	add := func(prefix string, from, to int) {
		for i := from; i <= to; i++ {
			out = append(out, fmt.Sprintf("%s-%02d", prefix, i))
		}
	}
	add("F", 0, 7)
	add("C", 1, 11)
	add("M", 1, 14)
	add("N", 1, 18)
	add("R", 1, 5)
	add("S", 1, 13)
	add("U", 1, 2)
	add("P", 1, 13)
	add("I", 1, 10)
	return out
}

// packagesMapped counts how often each package appears in the registry.
func packagesMapped(r registryFile) map[string]int {
	seen := map[string]int{}
	for _, c := range r.Components {
		for _, p := range c.Packages {
			seen[p]++
		}
	}
	for _, l := range r.Libraries {
		seen[l.Package]++
	}
	for _, n := range r.NoRuntime {
		for _, p := range n.Packages {
			seen[p]++
		}
	}
	return seen
}

func loadRegistry(t *testing.T) registryFile {
	t.Helper()
	raw, err := os.ReadFile("../../../spec/log/components.json") // #nosec G304 -- the registry of spec/log
	if err != nil {
		t.Fatal(err)
	}
	var r registryFile
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// T-C03-86 (O-F04-296): the Go table is spec/log/components.json (codes, file_sink and
// persist_level of B7); every package of the work plan maps to exactly one code, a library or
// "no run time"; a Component cannot be made outside this package (its only field is
// unexported, so an unknown code does not compile).
func TestComponentsMatchSpec(t *testing.T) {
	r := loadRegistry(t)
	rows := componentRows()
	if len(rows) != len(r.Components) {
		t.Fatalf("%d codes in Go, %d in the spec", len(rows), len(r.Components))
	}
	for i, c := range r.Components {
		lvl := LevelWarn
		if c.PersistLevel == "info" {
			lvl = LevelInfo
		}
		if rows[i].comp.code != c.Code || rows[i].fileSink != c.FileSink || rows[i].persistLevel != lvl {
			t.Errorf("row %d: Go %+v, spec %+v", i, rows[i], c)
		}
	}
	seen := packagesMapped(r)
	for _, p := range workPlanPackages() {
		if seen[p] == 0 || seen[p] > 1 && p != "P-03" { // P-03 is backup and the legacy usb
			t.Errorf("work plan package %s is mapped %d times", p, seen[p])
		}
	}
	ct := reflect.TypeOf(Component{})
	for i := range ct.NumField() {
		if ct.Field(i).IsExported() {
			t.Errorf("Component has the exported field %s: a code could be made outside the registry", ct.Field(i).Name)
		}
	}
}
