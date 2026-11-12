package golden

import (
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// Brief 5.5, gate use, and section 4 rule 6, at group level (REQ-WP-0049): every group of
// groups.tsv either runs its cases in its Go package or prints "not built: N cases"; a group of an
// accepted package without a native result fails; a stale case fails the gate of the package
// responsible for it even when no package runs its group. The lines are printed with -v.
func TestGateUseOfEveryGroup(t *testing.T) {
	s, root := repoSuite(t)
	status, err := readTestFile(filepath.Join(root, "WORK_STATUS.md"))
	if err != nil {
		t.Fatal(err)
	}
	lines, errs := s.GateUse(root, goldenfile.AcceptedPackages(string(status)))
	for _, l := range lines {
		t.Log(l.Line)
	}
	for _, e := range errs {
		t.Error(e)
	}
	if len(lines) != len(s.Groups().Order) {
		t.Errorf("%d group lines for %d groups", len(lines), len(s.Groups().Order))
	}
}

// The group-level rules on a planted folder: one case of group plant, owner X-91.
func TestGateUsePlanted(t *testing.T) {
	const accepted = "| X-91 | Planted | accepted | merge 0000000 | gate rc 0 | — |\n"
	const coding = "| X-91 | Planted | code | - | - | - |\n"
	p := newPlant(t)
	p.put(p.baseCase("one"))
	check := func(name, status, gate string, wantFail bool, wantLine string) {
		t.Helper()
		lines, errs := p.suite(gate).GateUse(p.dir, goldenfile.AcceptedPackages(status))
		if (len(errs) > 0) != wantFail {
			t.Errorf("%s: errors %v, want failure %v", name, errs, wantFail)
		}
		if len(lines) != 1 || !strings.Contains(lines[0].Line, wantLine) {
			t.Errorf("%s: lines %v, want one with %q", name, lines, wantLine)
		}
	}
	check("not built, owner not accepted", coding, "", false, "not built: 1 cases")
	check("not built, owner accepted", accepted, "", true, "not built: 1 cases")

	p.write("golden/groups.tsv", strings.Replace(plantedGroups, "\tX-91\t-\t", "\tX-91\tnmb/pkg/plant\t", 1))
	p.write("pkg/plant/plant_test.go", "package plant\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n")
	check("go package without RunCases", coding, "", true, "run by nmb/pkg/plant")
	p.write("pkg/plant/golden_test.go", "package plant\n\nimport (\n\t\"testing\"\n\n\t\"nmb/tests/golden/goldenfile\"\n)\n\nfunc TestGolden(t *testing.T) { goldenfile.RunCases(t, \"other\") }\n")
	check("RunCases of another group", coding, "", true, "run by nmb/pkg/plant")
	p.write("pkg/plant/golden_test.go", "//go:build ignore\n\npackage plant\n\nimport (\n\t\"testing\"\n\n\t\"nmb/tests/golden/goldenfile\"\n)\n\nfunc TestGolden(t *testing.T) { goldenfile.RunCases(t, \"plant\") }\n")
	check("RunCases in a file this platform does not build", coding, "", true, "run by nmb/pkg/plant")
	p.write("pkg/plant/golden_test.go", "package plant\n\nimport (\n\t\"testing\"\n\n\t\"nmb/tests/golden/goldenfile\"\n)\n\nfunc TestGolden(t *testing.T) { goldenfile.RunCases(t, \"plant\") }\n")
	check("RunCases of the group", accepted, "", false, "1 cases run by nmb/pkg/plant")
	p.write("pkg/plant/golden_test.go", "package plant\n\nimport (\n\t\"testing\"\n\n\t\"nmb/tests/golden/goldenfile\"\n)\n\nconst group = \"plant\"\n\nfunc TestGolden(t *testing.T) { goldenfile.RunCases(t, group) }\n")
	check("RunCases of the group through a constant", accepted, "", false, "1 cases run by nmb/pkg/plant")
	plantedQuietEnds(t, check, p, accepted)

	p.write("golden/groups.tsv", plantedGroups)
	p.write("KNOWN_PYTHON_FAULTS.md", plantedRegister+newEntry)
	check("stale case, unrelated gate", coding, "Q-99", false, "not built: 1 cases")
	check("stale case, gate of the package that proves the new entry", coding, "W-94", true, "not built: 1 cases")
}

// No silent skip (verifier F-05a round 3, minor 6): a TestGolden that may end before RunCases
// without a failure (directly or through a helper of its own), or that calls it only in a branch
// or a closure, does not run the group's cases; t.Helper() and t.Parallel() before the call and a
// Skip after it do no harm.
func plantedQuietEnds(t *testing.T, check func(string, string, string, bool, string), p *plant, accepted string) {
	t.Helper()
	body := func(b string) string {
		return "package plant\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"nmb/tests/golden/goldenfile\"\n)\n\nvar _ = os.Exit\n\nfunc TestGolden(t *testing.T) {\n" + b + "\n}\n"
	}
	for name, b := range map[string]string{
		"t.Skip before RunCases":         "\tt.Skip(\"later\")\n\tgoldenfile.RunCases(t, \"plant\")",
		"conditional SkipNow before":     "\tif testing.Short() {\n\t\tt.SkipNow()\n\t}\n\tgoldenfile.RunCases(t, \"plant\")",
		"return before RunCases":         "\tif os.Getenv(\"X\") == \"\" {\n\t\treturn\n\t}\n\tgoldenfile.RunCases(t, \"plant\")",
		"os.Exit before RunCases":        "\tos.Exit(0)\n\tgoldenfile.RunCases(t, \"plant\")",
		"RunCases only inside a branch":  "\tif !testing.Short() {\n\t\tgoldenfile.RunCases(t, \"plant\")\n\t}",
		"RunCases only inside a closure": "\tt.Run(\"g\", func(t *testing.T) { goldenfile.RunCases(t, \"plant\") })",
		"a helper of its own before":     "\tskipUnlessX(t)\n\tgoldenfile.RunCases(t, \"plant\")",
	} {
		p.write("pkg/plant/golden_test.go", body(b))
		check(name, accepted, "", true, "run by nmb/pkg/plant")
	}
	p.write("pkg/plant/golden_test.go", body("\tt.Helper()\n\tt.Parallel()\n\tgoldenfile.RunCases(t, \"plant\")\n\tt.Skip(\"after the cases\")"))
	check("Helper and Parallel before, Skip after RunCases", accepted, "", false, "1 cases run by nmb/pkg/plant")
}
