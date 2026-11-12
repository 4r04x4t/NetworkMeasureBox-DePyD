package golden

import (
	"path/filepath"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// T-P0-2 (REQ-WP-0049, "the checks that apply"): every PHASE0.md row of a package that
// WORK_STATUS.md marks accepted names a golden case that exists and gates, or a Go test that
// exists in the named folder.
func TestPhase0RowsCovered(t *testing.T) {
	s, root := repoSuite(t)
	status, err := readTestFile(filepath.Join(root, "WORK_STATUS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPhase0Covered(root, phase0Rows(t, root), goldenfile.AcceptedPackages(string(status))); err != nil {
		t.Error(err)
	}
}

func TestPhase0RowsCoveredPlanted(t *testing.T) {
	p := newPlant(t)
	s := p.suite("")
	accepted := goldenfile.AcceptedPackages("| X-91 | Planted | accepted | merge 0000000 | gate rc 0 | — |\n| Y-92 | Other | code | - | - | - |\n")
	if !accepted["X-91"] || accepted["Y-92"] {
		t.Fatalf("accepted packages read as %v", accepted)
	}
	none := []goldenfile.Phase0Row{{Line: 629, Req: "REQ-RM-1171", Owner: "X-91"}}
	if err := s.CheckPhase0Covered(p.dir, none, accepted); err == nil {
		t.Error("a row of an accepted package without evidence passed")
	}
	if err := s.CheckPhase0Covered(p.dir, []goldenfile.Phase0Row{{Line: 629, Req: "REQ-RM-1171", Owner: "Y-92"}}, accepted); err != nil {
		t.Errorf("a row of a package that is not accepted failed: %v", err)
	}
	p.write("pkg/x/x_test.go", "package x\n\nimport \"testing\"\n\nfunc TestSettingsLoad(t *testing.T) {}\n")
	p.write("pkg/x/ignored_test.go", "//go:build ignore\n\npackage x\n\nimport \"testing\"\n\nfunc TestIgnored(t *testing.T) {}\n")
	for ev, ok := range map[string]bool{"test:pkg/x.TestSettingsLoad": true, "test:pkg/x.TestMissing": false, "test:pkg/x.TestIgnored": false} {
		err := s.CheckPhase0Covered(p.dir, []goldenfile.Phase0Row{{Line: 629, Req: "REQ-RM-1171", Owner: "X-91", Evidence: []string{ev}}}, accepted)
		if (err == nil) != ok {
			t.Errorf("evidence %s: %v, want pass=%v", ev, err, ok)
		}
	}
	p.put(p.baseCase("gating"))
	open := p.baseCase("open")
	open.Review.Verdict, open.Review.Note = goldenfile.VerdictOpen, "planted"
	p.put(open)
	for ev, ok := range map[string]bool{"case:plant/gating": true, "case:plant/open": false, "case:plant/missing": false} {
		err := s.CheckPhase0Covered(p.dir, []goldenfile.Phase0Row{{Line: 629, Req: "REQ-RM-1171", Owner: "X-91", Evidence: []string{ev}}}, accepted)
		if (err == nil) != ok {
			t.Errorf("evidence %s: %v, want pass=%v", ev, err, ok)
		}
	}
}
