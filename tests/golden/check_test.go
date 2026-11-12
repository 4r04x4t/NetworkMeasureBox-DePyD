// Package golden holds the checks of the Phase 0 golden files (brief F-05 section 8): the case
// schema and its canonical form, privacy, the Phase 0 table, the self-test record, the review
// against the fault register, and the Phase 0 gate rule. They run in every gate run (A-F) and
// need no Python.
package golden

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

func repoSuite(t *testing.T) (*goldenfile.Suite, string) {
	t.Helper()
	root, err := goldenfile.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := goldenfile.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	s, err := goldenfile.NewSuite(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, root
}

// allCases loads every committed case, group by group; a folder under cases/ that is not a group
// of groups.tsv fails.
func allCases(t *testing.T, s *goldenfile.Suite) map[string][]*goldenfile.Case {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.Config().Golden, "cases"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]*goldenfile.Case{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cases, err := s.LoadGroup(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = cases
	}
	return out
}

// T-CASE-1 (committed files): every case parses, is canonical, belongs to a known group with its
// owner, kind and call; its inputs exist; the database manifest lists both variants of every
// description that asks for them; every captured group has its source-search record without an
// unallowed hit.
func TestCaseSchema(t *testing.T) {
	s, root := repoSuite(t)
	for group, cases := range allCases(t, s) {
		if err := s.CheckSearch(group, cases); err != nil {
			t.Error(err)
		}
	}
	if err := goldenfile.CheckManifest(root, s.Config().Golden); err != nil {
		t.Error(err)
	}
}

// T-CASE-1 (planted): each rule refuses its planted case.
func TestCaseSchemaRefusesPlanted(t *testing.T) {
	p := newPlant(t)
	if _, err := p.load(p.baseCase("ok"), ""); err != nil {
		t.Fatalf("the planted base case is refused: %v", err)
	}
	c := p.baseCase("patch")
	c.Input.Patch = []goldenfile.Patch{{Module: "nmb.netd.kernel", Name: "PROCNET", Path: "/tmp/case/proc/sys/net"}}
	p.mustRefuse("unlisted patch constant", c, "not listed for group")
	plantedLocalTimeRules(t, p)
	c = p.baseCase("zone")
	c.Input.Zone, c.Provenance.Runs = "UTC", goldenfile.RunsOf("UTC")
	p.mustRefuse("zone on a call that is not a local-time call", c, "must not declare zone")
	c = p.baseCase("differ")
	c.Review.Verdict = goldenfile.VerdictSame
	c.Python = &goldenfile.Python{Differ: []goldenfile.RunOutput{
		{Runs: []goldenfile.RunID{{Zone: "UTC", Seed: 0}}, Python: *p.baseCase("a").Python.Run},
		{Runs: []goldenfile.RunID{{Zone: "UTC", Seed: 1}}, Python: goldenfile.PythonRun{Output: "x", Encoding: goldenfile.EncText, Log: []goldenfile.LogRecord{}, Events: []goldenfile.Event{}}},
	}}
	p.reviewPython(c)
	p.mustRefuse("runs_differ with verdict same", c, "can only be not_comparable or open")
	c.Review.Verdict, c.Review.KF = goldenfile.VerdictNotComparable, []string{"F05-P5"}
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("runs_differ with not_comparable refused: %v", err)
	}
	plantedInputRules(t, p)
}

// The local-time rule of 5.3 point 4: the time argument as naive ISO text, or a declared zone.
func plantedLocalTimeRules(t *testing.T, p *plant) {
	t.Helper()
	c := p.baseCase("clock")
	c.Input.Call = "clock_call"
	p.mustRefuse("local-time call without time argument or zone", c, "needs its time argument")
	c.Input.Args = map[string]any{"dt": nil}
	p.mustRefuse("local-time call with a null time argument", c, "needs its time argument")
	for _, dt := range []string{"2027-01-01T00:00:00", "2027-01-01", "2027-01-01 08:30", "2027-01-01T08:30:15.250000"} {
		c.Input.Args = map[string]any{"dt": dt}
		if _, err := p.load(c, ""); err != nil {
			t.Errorf("local-time call with its time argument %q refused: %v", dt, err)
		}
	}
	// Naive ISO text only (verifier F-05a round 3, minor 10): an offset, a Z, a word or a number
	// would bring a zone of its own or mean "now".
	for _, dt := range []any{"2027-01-01T00:00:00+01:00", "2027-01-01T00:00:00Z", "now", " ", "01/01/2027", 1798761600} {
		c.Input.Args = map[string]any{"dt": dt}
		p.mustRefuse(fmt.Sprintf("local-time argument %v", dt), c, "naive ISO text")
	}
	c.Input.Args = map[string]any{"x": 1}
	c.Input.Zone, c.Provenance.Runs = "Europe/Berlin", goldenfile.RunsOf("Europe/Berlin")
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("local-time call with a declared zone refused: %v", err)
	}
}

func plantedInputRules(t *testing.T, p *plant) {
	t.Helper()
	c := p.baseCase("file")
	c.Input.File = "plant/missing.conf"
	p.mustRefuse("missing input file", c, "no such file")
	c.Input.File = "plant/settings.conf"
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("existing input file refused: %v", err)
	}
	if err := os.Symlink("settings.conf", filepath.Join(p.dir, "golden/inputs/plant/link.conf")); err != nil {
		t.Fatal(err)
	}
	c.Input.File = "plant/link.conf"
	p.mustRefuse("input through a symbolic link", c, "symbolic link")
	c.Input.File = "../KNOWN_PYTHON_FAULTS.md"
	p.mustRefuse("input outside inputs/", c, "clean relative path")
	c = p.baseCase("call")
	c.Input.Call = "other"
	p.mustRefuse("call not in the group's list", c, "not in the call list")
	c = p.baseCase("owner")
	c.Owner = "Y-92"
	p.mustRefuse("owner not the group's", c, "groups.tsv gives group")
	p.write("golden/cases/plant/timed.json", strings.Replace(mustEncode(t, p.baseCase("timed")), `"kind": "call"`, `"kind": "call",`+"\n    \"ts\": 5", 1))
	if _, err := p.suite("").Load(filepath.Join(p.dir, "golden/cases/plant/timed.json")); err == nil {
		t.Error("an input with a time field was accepted")
	}
}

func mustEncode(t *testing.T, c *goldenfile.Case) string {
	t.Helper()
	data, err := goldenfile.EncodeCase(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// T-CASE-1, the manifest: a description with "markers": "both" needs exactly the two variants,
// and each listed file must exist with its SHA-256 (REQ-RM-0208, REQ-CL-0141).
func TestManifestNeedsBothVariants(t *testing.T) {
	p := newPlant(t)
	root := p.dir
	p.write("golden/inputs/db/two-rows.json", `{"markers": "both", "tables": {}}`)
	p.write("spec/vectors/db/python/two-rows.db", "planted database bytes")
	sum := sha256Hex(t, "planted database bytes")
	p.write("spec/vectors/db/python/MANIFEST.tsv", "file\tvariant\tsource\tsha256\ntwo-rows.db\tmarkers\tinputs/db/two-rows.json\t"+sum+"\n")
	if err := goldenfile.CheckManifest(root, p.cfg.Golden); err == nil || !strings.Contains(err.Error(), "variants") {
		t.Errorf("one variant missing: %v", err)
	}
	p.write("spec/vectors/db/python/two-rows-nomarkers.db", "other bytes")
	p.write("spec/vectors/db/python/MANIFEST.tsv", "file\tvariant\tsource\tsha256\ntwo-rows.db\tmarkers\tinputs/db/two-rows.json\t"+sum+
		"\ntwo-rows-nomarkers.db\tnomarkers\tinputs/db/two-rows.json\t"+sha256Hex(t, "other bytes")+"\n")
	if err := goldenfile.CheckManifest(root, p.cfg.Golden); err != nil {
		t.Errorf("both variants listed: %v", err)
	}
	p.write("spec/vectors/db/python/two-rows-nomarkers.db", "changed bytes")
	if err := goldenfile.CheckManifest(root, p.cfg.Golden); err == nil {
		t.Error("a file whose SHA-256 differs from the manifest passed")
	}
}

// T-CASE-1, the source search of 5.3 point 6 (host facts, SQL clock): a captured group needs its
// record, and a hit that groups.tsv does not allow fails.
func TestSearchRecordOfCapturedGroups(t *testing.T) {
	p := newPlant(t)
	c, err := p.load(p.baseCase("ok"), "")
	if err != nil {
		t.Fatal(err)
	}
	s := p.suite("")
	if err := s.CheckSearch("plant", []*goldenfile.Case{c}); err == nil {
		t.Error("a captured group without _search.tsv passed")
	}
	allowed := "module\tline\tpattern\tstatus\nnmb/devlog.py\t220\tos.statvfs\tallowed: fit_rotation is not reached\n"
	p.write("golden/cases/plant/_search.tsv", allowed)
	if err := s.CheckSearch("plant", []*goldenfile.Case{c}); err == nil || !strings.Contains(err.Error(), "no longer allows") {
		t.Errorf("an allowed row that groups.tsv does not list: %v, want a refusal (verifier F-05a round 3)", err)
	}
	p.write("golden/groups.tsv", strings.Replace(plantedGroups, "\tnmb.netd.interfaces.SYS_CLASS_NET\t-\t", "\tnmb.netd.interfaces.SYS_CLASS_NET\tnmb/devlog.py:220:os.statvfs=fit_rotation is not reached\t", 1))
	s = p.suite("")
	if err := s.CheckSearch("plant", []*goldenfile.Case{c}); err != nil {
		t.Errorf("allowed hit listed in groups.tsv: %v", err)
	}
	p.write("golden/cases/plant/_search.tsv", "module\tline\tpattern\tstatus\nnmb/db/x.py\t3\tCURRENT_TIMESTAMP\thit\n")
	if err := s.CheckSearch("plant", []*goldenfile.Case{c}); err == nil {
		t.Error("an SQL clock hit passed")
	}
}

// T-CASE-3: provenance holds no path; a withheld value carries a hash and a reason.
func TestNoPathsOrPersonalData(t *testing.T) {
	p := newPlant(t)
	c := p.baseCase("path")
	c.Provenance.Root = "/srv/planted/root"
	p.mustRefuse("path in provenance", c, "without a path")
	c = p.baseCase("withheld")
	c.Python.Run.Output = map[string]any{"recipient": map[string]any{"withheld": "address at a real domain"}}
	p.reviewPython(c)
	p.mustRefuse("withheld value without its hash", c, "withheld value")
	c.Python.Run.Output = map[string]any{"recipient": map[string]any{"withheld": "address at a real domain", "sha256": sha256Hex(t, "x")}}
	p.reviewPython(c)
	if _, err := p.load(c, ""); err != nil {
		t.Errorf("a correctly withheld value refused: %v", err)
	}
}

// T-CASE-4: every row of PHASE0.md names a roadmap line within its requirement's source and the
// owner the register gives; planted rows with a wrong owner, line or id fail.
func TestPhase0TableForm(t *testing.T) {
	_, root := repoSuite(t)
	reqs := requirements(t, root)
	rows := phase0Rows(t, root)
	if err := goldenfile.CheckPhase0Form(rows, reqs); err != nil {
		t.Error(err)
	}
	if len(rows) != 57 {
		t.Errorf("%d rows, the roadmap's Phase 0 lines 626-692 have 57 requirements", len(rows))
	}
	for name, row := range map[string]goldenfile.Phase0Row{
		"wrong owner":   {Line: 629, Req: "REQ-RM-1171", Owner: "C-02"},
		"wrong line":    {Line: 630, Req: "REQ-RM-1171", Owner: "C-01"},
		"unknown id":    {Line: 629, Req: "REQ-RM-9999", Owner: "C-01"},
		"not a roadmap": {Line: 629, Req: "REQ-WP-0049", Owner: "F-05"},
	} {
		if err := goldenfile.CheckPhase0Form([]goldenfile.Phase0Row{row}, reqs); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}

func requirements(t *testing.T, root string) map[string]goldenfile.Requirement {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "docs/requirements/parts/*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("register parts: %v", err)
	}
	var texts []string
	for _, f := range files {
		data, err := readTestFile(f)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, string(data))
	}
	return goldenfile.ParseRequirements(texts)
}

func phase0Rows(t *testing.T, root string) []goldenfile.Phase0Row {
	t.Helper()
	data, err := readTestFile(filepath.Join(root, "tests/golden/PHASE0.md"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := goldenfile.ParsePhase0(string(data))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// T-CASE-5: the self-test record exists, every test passed, and the harness is unchanged since;
// every committed case was captured by the Python of the recorded Debian 13 root.
func TestPyrefSelftestCurrent(t *testing.T) {
	s, root := repoSuite(t)
	data, err := readTestFile(filepath.Join(root, goldenfile.SelftestFile))
	if err != nil {
		t.Fatalf("%v: run tools/pyref.sh selftest", err)
	}
	rec, err := goldenfile.ParseSelftest(string(data))
	if err != nil {
		t.Fatal(err)
	}
	h, err := goldenfile.HarnessHash(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := goldenfile.CheckSelftest(rec, h); err != nil {
		t.Error(err)
	}
	for _, cases := range allCases(t, s) {
		for _, c := range cases {
			if c.Provenance != nil && c.Provenance.Python != rec.Meta["python"] {
				t.Errorf("%s: captured with Python %s, the capture root has %s (trials only on the PC's Python)", c.ID, c.Provenance.Python, rec.Meta["python"])
			}
		}
	}
	rec.Results["T-CAP-3"] = "fail"
	if err := goldenfile.CheckSelftest(rec, h); err == nil {
		t.Error("a failed self-test line passed")
	}
	rec.Results["T-CAP-3"] = "pass"
	if err := goldenfile.CheckSelftest(rec, strings.Repeat("0", 64)); err == nil {
		t.Error("a changed harness passed with the old record")
	}
}

// T-CL-1 (REQ-RM-1235): once F-05 is merged, the changelog names the Phase 0 suite under
// [Unreleased] / Added (brief section 8: "once F-05 is merged"). The merge is what WORK_STATUS.md
// says: F-05 or one of its parts marked accepted. Before that the line is the orchestrator's merge
// step (shared file, notes request 6.1), so a package branch only reports that it is missing.
func TestChangelogPhase0Entry(t *testing.T) {
	_, root := repoSuite(t)
	changelog, err := readTestFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	status, err := readTestFile(filepath.Join(root, "WORK_STATUS.md"))
	if err != nil {
		t.Fatal(err)
	}
	applies, err := changelogRule(string(changelog), string(status))
	if err != nil {
		t.Error(err)
	}
	if !applies {
		t.Log("T-CL-1 not applied: WORK_STATUS.md marks no F-05 part accepted yet; the changelog line is the merge's")
	}
	if changelogHasPhase0("## [Unreleased]\n\n### Fixed\n\n- Phase 0 reference: golden cases\n") {
		t.Error("an entry under Fixed counted as Added")
	}
}

// T-CL-1, planted: the rule applies as soon as an F-05 part is accepted, and only then.
func TestChangelogRulePlanted(t *testing.T) {
	const with = "## [Unreleased]\n\n### Added\n\n- Phase 0 reference: golden cases\n"
	const without = "## [Unreleased]\n\n### Added\n\n- Something else\n"
	const merged = "| F-05a | Phase 0 harness | accepted | merge 0000000 | gate rc 0 | — |\n"
	const branch = "| F-05 | Phase 0 reference | brief accepted (code waits for F-04) | brief merged | — | — |\n"
	for _, c := range []struct {
		name, changelog, status string
		applies, fails          bool
	}{
		{"merged without the line", without, merged, true, true},
		{"merged with the line", with, merged, true, false},
		{"branch without the line", without, branch, false, false},
		{"branch with the line", with, branch, true, false},
	} {
		applies, err := changelogRule(c.changelog, c.status)
		if applies != c.applies || (err != nil) != c.fails {
			t.Errorf("%s: applies %v, error %v", c.name, applies, err)
		}
	}
}

// changelogRule reports whether T-CL-1 applies (an F-05 part is accepted, or the line is there)
// and fails when it applies and the line is missing.
func changelogRule(changelog, status string) (bool, error) {
	if changelogHasPhase0(changelog) {
		return true, nil
	}
	for id := range goldenfile.AcceptedPackages(status) {
		if id == "F-05" || (strings.HasPrefix(id, "F-05") && len(id) == 5) {
			return true, fmt.Errorf("%s is accepted, but CHANGELOG.md has no Phase 0 entry under [Unreleased] / Added (REQ-RM-1235)", id)
		}
	}
	return false, nil
}

// changelogHasPhase0: a line starting "- Phase 0 reference" in the Added section of [Unreleased].
func changelogHasPhase0(text string) bool {
	_, rest, ok := strings.Cut(text, "## [Unreleased]")
	if !ok {
		return false
	}
	if i := strings.Index(rest, "\n## ["); i >= 0 {
		rest = rest[:i]
	}
	section := ""
	for _, line := range strings.Split(rest, "\n") {
		if strings.HasPrefix(line, "### ") {
			section = strings.TrimPrefix(line, "### ")
			continue
		}
		if section == "Added" && strings.HasPrefix(line, "- Phase 0 reference") {
			return true
		}
	}
	return false
}
