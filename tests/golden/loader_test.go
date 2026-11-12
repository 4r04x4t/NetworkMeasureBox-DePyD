package golden

import (
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// Loader rules found by the verifier of F-05a round 1, each with its planted case.

// T-CASE-1: the four runs of provenance are exactly the four-run rule of 5.3 point 4 (UTC and
// Pacific/Chatham with seeds 0 and 1, or the declared zone with each seed twice).
func TestProvenanceNamesTheFourRuns(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("runs")
	c.Provenance.Runs = []goldenfile.RunID{{Zone: "UTC", Seed: 0}, {Zone: "UTC", Seed: 0}, {Zone: "UTC", Seed: 0}, {Zone: "UTC", Seed: 0}}
	p.mustRefuse("four runs in UTC with seed 0", c, "four-run rule")
	c = p.baseCase("zone")
	c.Input.Call, c.Input.Zone = "clock_call", "Europe/Berlin"
	p.mustRefuse("a zone case with the runs of the two zones", c, "four-run rule")
	c.Provenance.Runs = goldenfile.RunsOf("Europe/Berlin")
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("a zone case with its zone's runs refused: %v", err)
	}
}

// T-REV-3 and rule 7: a reviewed case names the python field it saw; without review.python_sha256
// a python_wrong case whose expected equals python would load as stale instead of being refused.
func TestReviewedCaseNeedsPythonHash(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("frozen")
	c.Expected.Output = map[string]any{"n": 1}
	c.Review.PythonSHA256 = nil
	p.mustRefuse("python_wrong without python_sha256", c, "python_sha256")
	p.reviewPython(c)
	p.mustRefuse("python_wrong with expected equal to python", c, "frozen")
	c = p.baseCase("open")
	c.Review.Verdict, c.Review.KF, c.Review.Note, c.Review.PythonSHA256 = goldenfile.VerdictOpen, []string{}, "not reviewed yet", nil
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("an open case without python_sha256 refused: %v", err)
	}
}

// T-CASE-1: the case id matches its file name.
func TestCaseIDMatchesFileName(t *testing.T) {
	p := newPlant(t)
	data := mustEncode(t, p.baseCase("one"))
	p.write("golden/cases/plant/two.json", data)
	_, err := p.suite("").Load(filepath.Join(p.dir, "golden/cases/plant/two.json"))
	if err == nil || !strings.Contains(err.Error(), "does not match its file name") {
		t.Errorf("case plant/one in file two.json: %v", err)
	}
}

// T-CASE-3: a withheld value carries a SHA-256, not any text.
func TestWithheldValueNeedsSHA256(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("withheld")
	c.Python.Run.Output = map[string]any{"recipient": map[string]any{"withheld": "address at a real domain", "sha256": "not-a-hash"}}
	p.reviewPython(c)
	p.mustRefuse("withheld value with a hash that is not a SHA-256", c, "withheld value")
}

// Brief 3.9 and section 9: a patch names only a constant that groups.tsv lists for the group,
// "today interfaces.SYS_CLASS_NET and kernel.SYSFS_NET" in their owners' groups (decision 1 of the
// notes) and kernel.SYSFS_NET for the self-test's T-CAP-16. A further constant, or one in another
// group, changes this table on purpose (verifier F-05a round 3, minor 11).
func TestPatchColumnIsTheBriefs(t *testing.T) {
	s, _ := repoSuite(t)
	want := map[string]string{
		"selftest": "nmb.netd.kernel.SYSFS_NET",
		"sysctl":   "nmb.netd.kernel.SYSFS_NET",
		"tether":   "nmb.netd.interfaces.SYS_CLASS_NET",
	}
	for _, name := range s.Groups().Order {
		got := strings.Join(s.Groups().ByName[name].Patch, ",")
		if got != want[name] {
			t.Errorf("group %s: patch column %q, want %q", name, got, want[name])
		}
	}
}
