package golden

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

func sha256Hex(t *testing.T, s string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// T-REV-1: no case without a verdict; an open case states its reason.
func TestEveryCaseReviewed(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("noverdict")
	c.Review.Verdict = ""
	p.mustRefuse("no verdict", c, "verdict")
	c = p.baseCase("openreason")
	c.Review.Verdict, c.Review.KF, c.Expected = goldenfile.VerdictOpen, []string{}, nil
	p.mustRefuse("open without a reason", c, "reason")
	c.Review.Note = "the native default waits for F-04's configuration contract"
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("open case with its reason refused: %v", err)
	}
	c = p.baseCase("noexpected")
	c.Expected = nil
	p.mustRefuse("gating verdict without expected", c, "needs an expected field")
}

// T-REV-2: KF ids exist as complete register entries; proposal ids exist in the brief's list.
func TestFaultIdsExist(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("unknownkf")
	c.Review.KF = []string{"KF-0999"}
	p.mustRefuse("unknown KF id", c, "not an entry of the register")
	c = p.baseCase("unknownproposal")
	c.Review.KF = []string{"F05-P3"}
	p.mustRefuse("proposal not in the brief's list", c, "not in the brief's list")
	c.Review.KF = []string{"F05-P5"}
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("listed proposal refused: %v", err)
	}
	c = p.baseCase("nokf")
	c.Review.KF = []string{}
	p.mustRefuse("python_wrong without an id", c, "names no KF or proposal id")
}

// T-REV-3 (REQ-RM-1169): python_wrong whose expected equals python is a fault frozen; and its
// counterpart, same whose expected differs from python.
func TestPythonWrongNotFrozen(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("frozen")
	c.Expected.Output = map[string]any{"n": 1}
	p.mustRefuse("python_wrong with expected equal to python", c, "frozen")
	c = p.baseCase("same")
	c.Review.Verdict, c.Review.KF = goldenfile.VerdictSame, []string{}
	p.mustRefuse("same with expected different from python", c, "differs from python")
	c.Expected.Output = map[string]any{"n": 1.0}
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("same with equal values refused: %v", err)
	}
}

// T-REV-4: a change of a defining field of an entry makes exactly the cases that name it stale;
// edits of the other fields, of another entry, white space and a CRLF copy make nothing stale.
func TestReviewHashCurrent(t *testing.T) {
	stale := map[string]string{
		"what went wrong":   strings.Replace(plantedRegister, "did a thing twice", "did a thing three times", 1),
		"correct behaviour": strings.Replace(plantedRegister, "does the thing once", "does it once", 1),
		"area":              strings.Replace(plantedRegister, "- Area: Harness\n- What went wrong: The planted", "- Area: Tools\n- What went wrong: The planted", 1),
		"heading":           strings.Replace(plantedRegister, "### KF-0901: A planted fault", "### KF-0901: One planted fault", 1),
		"package":           strings.Replace(plantedRegister, "X-91 (also Y-92)", "X-91 (also Y-93)", 1),
	}
	for name, reg := range stale {
		if got := labelsAfter(t, reg); got != "a:stale b:open" {
			t.Errorf("%s edit: %s, want only the case naming KF-0901 stale", name, got)
		}
	}
	quiet := map[string]string{
		"status go":   strings.Replace(plantedRegister, "- Status, Go: open", "- Status, Go: fixed", 1),
		"status c":    strings.Replace(plantedRegister, "- Status, C: not started", "- Status, C: open", 1),
		"status py":   strings.Replace(plantedRegister, "- Status, Python: open", "- Status, Python: fixed", 1),
		"native go":   strings.Replace(plantedRegister, "- Native test, Go: none yet", "- Native test, Go: TestX", 1),
		"native c":    strings.Replace(plantedRegister, "- Native test, C: none yet (step 2)", "- Native test, C: t_x", 1),
		"spec vector": strings.Replace(plantedRegister, "- Spec vector: none yet (F-07)", "- Spec vector: spec/vectors/x.json", 1),
		"source":      strings.Replace(plantedRegister, "- Source: none", "- Source: somewhere", 1),
		"fix commit":  strings.Replace(plantedRegister, "- Python fix commit: none", "- Python fix commit: abc1234", 1),
		"whitespace":  strings.Replace(plantedRegister, "did a thing twice.", "did a  thing\ttwice. ", 1),
		"crlf":        strings.ReplaceAll(plantedRegister, "\n", "\r\n"),
	}
	for name, reg := range quiet {
		if got := labelsAfter(t, reg); got != "a:open b:open" {
			t.Errorf("%s edit: %s, want nothing stale", name, got)
		}
	}
}

// labelsAfter writes case a (owner X-91, checks KF-0901) and case b (owner Z-93, checks only
// KF-0902), replaces the register, and returns "a:<stale|open> b:<stale|open>".
func labelsAfter(t *testing.T, register string) string {
	t.Helper()
	p := newPlant(t)
	p.write("golden/groups.tsv", plantedGroups+"plantb\tZ-93\t-\tcall\tcalc\t-\t-\t-\t-\t-\t-\n")
	a := p.baseCase("a")
	a.Review.CheckedKF, a.Review.RegisterHashes = []string{"KF-0901"}, p.hashes("KF-0901")
	b := p.baseCase("b")
	b.ID, b.Group, b.Owner = "plantb/b", "plantb", "Z-93"
	b.Review.KF, b.Review.CheckedKF, b.Review.RegisterHashes = []string{"KF-0902"}, []string{"KF-0902"}, p.hashes("KF-0902")
	p.put(a)
	p.put(b)
	p.write("KNOWN_PYTHON_FAULTS.md", register)
	s := p.suite("")
	ca, errA := s.Load(filepath.Join(p.dir, "golden/cases/plant/a.json"))
	cb, errB := s.Load(filepath.Join(p.dir, "golden/cases/plantb/b.json"))
	if errA != nil || errB != nil {
		t.Fatalf("load: %v %v", errA, errB)
	}
	return "a:" + short(ca) + " b:" + short(cb)
}

// short is "stale" for a stale case and "open" for any other.
func short(c *goldenfile.Case) string {
	if strings.Contains(c.Label(), "stale") {
		return "stale"
	}
	return "open"
}
