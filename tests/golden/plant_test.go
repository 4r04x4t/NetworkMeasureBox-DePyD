package golden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// A planted golden folder for the negative cases: its own groups.tsv, register, brief, inputs and
// cases, all made up, in a temporary folder.

const plantedGroups = "group\towner\tgo_package\tkinds\tcalls\tlocal_time\tsinks\tpatch\thost_fact_allow\tbridge\terrors\n" +
	"plant\tX-91\t-\tcall,text,exchange\tcalc,clock_call,parse\tclock_call:dt\twhich\tnmb.netd.interfaces.SYS_CLASS_NET\t-\t-\t-\n"

const plantedRegister = `# planted register

### KF-0901: A planted fault of the harness

- Area: Harness
- What went wrong: The planted code did a thing twice.
- Correct behaviour: The planted code does the thing once.
- Source: none
- Python fix commit: none
- Package that proves it: X-91 (also Y-92)
- Spec vector: none yet (F-07)
- Native test, Go: none yet
- Native test, C: none yet (step 2)
- Status, Go: open
- Status, C: not started
- Status, Python: open

### KF-0902: A second planted fault, proved by another package

- Area: Harness
- What went wrong: The second planted value was off.
- Correct behaviour: The value is exact.
- Source: none
- Python fix commit: none
- Package that proves it: Z-93
- Spec vector: none yet (F-07)
- Native test, Go: none yet
- Native test, C: none yet (step 2)
- Status, Go: open
- Status, C: not started
- Status, Python: fixed
`

const plantedBrief = "| Id | Fault | Source |\n| :--- | :--- | :--- |\n| F05-P5 | planted proposal | none |\n"

type plant struct {
	t   *testing.T
	dir string
	cfg goldenfile.Config
}

func newPlant(t *testing.T) *plant {
	t.Helper()
	dir := t.TempDir()
	p := &plant{t: t, dir: dir, cfg: goldenfile.Config{
		Golden: filepath.Join(dir, "golden"), Register: filepath.Join(dir, "KNOWN_PYTHON_FAULTS.md"),
		Brief: filepath.Join(dir, "brief.md"),
	}}
	p.write("golden/groups.tsv", plantedGroups)
	p.write("KNOWN_PYTHON_FAULTS.md", plantedRegister)
	p.write("brief.md", plantedBrief)
	p.write("golden/inputs/plant/settings.conf", "[system]\nbox_id = example\n")
	return p
}

func (p *plant) write(rel, text string) {
	p.t.Helper()
	path := filepath.Join(p.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *plant) suite(gatePackage string) *goldenfile.Suite {
	p.t.Helper()
	cfg := p.cfg
	cfg.GatePackage = gatePackage
	s, err := goldenfile.NewSuite(cfg)
	if err != nil {
		p.t.Fatal(err)
	}
	return s
}

// hashes returns the review hashes of the planted register for ids.
func (p *plant) hashes(ids ...string) map[string]string {
	p.t.Helper()
	data, err := readTestFile(p.cfg.Register)
	if err != nil {
		p.t.Fatal(err)
	}
	reg, err := goldenfile.ParseRegister(string(data))
	if err != nil {
		p.t.Fatal(err)
	}
	out := map[string]string{}
	for _, id := range ids {
		out[id] = reg.Entries[id].Hash
	}
	return out
}

// baseCase is a reviewed, gating case of the planted group: python_wrong KF-0901, expected 2
// where Python gave 1, both planted entries checked.
func (p *plant) baseCase(name string) *goldenfile.Case {
	c := &goldenfile.Case{
		ID: "plant/" + name, Group: "plant", Owner: "X-91", Phase0: []string{},
		Input:    goldenfile.RawInput{Kind: goldenfile.KindCall, Call: "calc", Args: map[string]any{"x": 1}},
		Python:   &goldenfile.Python{Run: &goldenfile.PythonRun{Output: map[string]any{"n": 1}, Encoding: goldenfile.EncJSON, Exception: nil, Log: []goldenfile.LogRecord{}, Events: []goldenfile.Event{}}},
		Expected: &goldenfile.Expected{Output: map[string]any{"n": 2}, Encoding: goldenfile.EncJSON},
		Review: goldenfile.Review{Verdict: goldenfile.VerdictPythonWrong, KF: []string{"KF-0901"},
			CheckedKF: []string{"KF-0901", "KF-0902"}, RegisterHashes: p.hashes("KF-0901", "KF-0902"),
			Register: "planted", Note: ""},
		Provenance: &goldenfile.Provenance{Ref: "ad3758c", Python: "3.13.5", PythonPkg: "python3.13 3.13.5-2+deb13u5",
			SQLite: "3.46.1", Root: "debian 13", Snapshot: "20261110T000000Z", Host: "default", Driver: "0000000",
			Runs: []goldenfile.RunID{{Zone: "UTC", Seed: 0}, {Zone: "UTC", Seed: 1}, {Zone: "Pacific/Chatham", Seed: 0}, {Zone: "Pacific/Chatham", Seed: 1}}},
	}
	p.reviewPython(c)
	return c
}

// reviewPython writes the python hash as a reviewer would.
func (p *plant) reviewPython(c *goldenfile.Case) {
	p.t.Helper()
	h, err := goldenfile.PythonSHA256(c.Python)
	if err != nil {
		p.t.Fatal(err)
	}
	c.Review.PythonSHA256 = &h
}

// put writes a case to its file and returns the path.
func (p *plant) put(c *goldenfile.Case) string {
	p.t.Helper()
	data, err := goldenfile.EncodeCase(c)
	if err != nil {
		p.t.Fatal(err)
	}
	rel := "golden/cases/" + c.ID + ".json"
	p.write(rel, string(data))
	return filepath.Join(p.dir, filepath.FromSlash(rel))
}

// load writes the case and loads it with a suite; it returns the load error.
func (p *plant) load(c *goldenfile.Case, gatePackage string) (*goldenfile.Case, error) {
	p.t.Helper()
	path := p.put(c)
	return p.suite(gatePackage).Load(path)
}

// mustRefuse requires that the planted case is refused with an error naming want.
func (p *plant) mustRefuse(name string, c *goldenfile.Case, want string) {
	p.t.Helper()
	_, err := p.load(c, "")
	if err == nil || !strings.Contains(err.Error(), want) {
		p.t.Errorf("%s: got %v, want an error containing %q", name, err, want)
	}
}

// readTestFile reads a file of the repository or of a test's temporary folder.
func readTestFile(path string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(path))
}
