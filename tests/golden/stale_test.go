package golden

import (
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

const newEntry = `
### KF-0903: A planted fault found later

- Area: Harness
- What went wrong: A new planted fault.
- Correct behaviour: The planted code is right.
- Source: none
- Python fix commit: none
- Package that proves it: W-94 (also X-91)
- Spec vector: none yet (F-07)
- Native test, Go: none yet
- Native test, C: none yet (step 2)
- Status, Go: open
- Status, C: not started
- Status, Python: open
`

// T-REV-5 (rule 6 b): a new entry naming the case's owner makes its cases stale, reported with
// the new id; a case reviewed while every such entry is in checked_kf is not stale.
func TestCheckedKfCoversPackage(t *testing.T) {
	p := newPlant(t)
	path := p.put(p.baseCase("a"))
	c, err := p.suite("").Load(path)
	if err != nil || !c.Gating() {
		t.Fatalf("reviewed case: %v, gating %v", err, c != nil && c.Gating())
	}
	p.write("KNOWN_PYTHON_FAULTS.md", plantedRegister+newEntry)
	c, err = p.suite("").Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Gating() || !strings.Contains(c.Label(), "new entry KF-0903") {
		t.Errorf("after a new entry naming X-91: gating %v, label %q", c.Gating(), c.Label())
	}
	again := p.baseCase("a")
	again.Review.CheckedKF = append(again.Review.CheckedKF, "KF-0903")
	again.Review.RegisterHashes = p.hashes("KF-0901", "KF-0902", "KF-0903")
	c, err = p.load(again, "")
	if err != nil || !c.Gating() {
		t.Errorf("case reviewed against the new entry: %v, label %q", err, c.Label())
	}
}

// T-REV-6 (rule 6): a stale case is reported as open everywhere, and fails only in the gate of
// the package that proves the changed (a) or new (b) entry, or that owns the case (c); a
// malformed NMB_GATE_PACKAGE is a usage error.
func TestStaleGatesOnlyOwner(t *testing.T) {
	reasons := map[string]struct {
		register    string
		edit        func(*goldenfile.Case)
		responsible string
	}{
		"a changed entry": {strings.Replace(plantedRegister, "The value is exact.", "The value is exact to 1 ms.", 1), nil, "Z-93"},
		"b new entry":     {plantedRegister + newEntry, nil, "W-94"},
		"c python changed": {plantedRegister, func(c *goldenfile.Case) {
			c.Python.Run.Output = map[string]any{"n": 3}
		}, "X-91"},
	}
	for name, r := range reasons {
		p := newPlant(t)
		c := p.baseCase("s")
		if r.edit != nil {
			r.edit(c)
		}
		path := p.put(c)
		p.write("KNOWN_PYTHON_FAULTS.md", r.register)
		for _, pkg := range []string{"", "Q-99", r.responsible} {
			got, err := p.suite(pkg).Load(path)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			wantFail := pkg == r.responsible
			if got.Gating() || !strings.HasPrefix(got.Label(), "open (stale: ") || (got.StaleFailure() != "") != wantFail {
				t.Errorf("%s, gate package %q: gating %v, label %q, failure %q", name, pkg, got.Gating(), got.Label(), got.StaleFailure())
			}
		}
	}
	t.Setenv("NMB_GATE_PACKAGE", "not-a-package")
	if _, err := goldenfile.DefaultConfig(); err == nil {
		t.Error("a malformed NMB_GATE_PACKAGE was accepted")
	}
	p := newPlant(t)
	cfg := p.cfg
	cfg.GatePackage = "x"
	if _, err := goldenfile.NewSuite(cfg); err == nil {
		t.Error("a malformed gate package was accepted by NewSuite")
	}

}
