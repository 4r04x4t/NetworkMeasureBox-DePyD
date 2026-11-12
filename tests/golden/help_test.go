package golden

import (
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// --help cases (brief 3.8, 5.5 "--help: properties only", section 4 table row 3.8, KF-0063): the
// expected field states properties (exit code, which stream holds text, the case folder, the
// events), never Python's argparse bytes (verifier F-05a round 2, blocking 2).

const plantedCommandGroup = "plantcmd\tX-91\t-\tcommand\tnmb-cli,nmb-helper\t-\t-\t-\t-\t-\t-\n"

// helpCase is a reviewed "same" case of `nmb-cli --help`: Python printed its usage on stdout,
// exited 0 and changed nothing; expected is that as properties.
func (p *plant) helpCase(name string) *goldenfile.Case {
	p.t.Helper()
	p.write("golden/groups.tsv", plantedGroups+plantedCommandGroup)
	c := p.baseCase(name)
	c.ID, c.Group = "plantcmd/"+name, "plantcmd"
	c.Input = goldenfile.RawInput{Kind: goldenfile.KindCommand, Command: "nmb-cli", Argv: []string{"--help"}}
	c.Python.Run.Output = map[string]any{"rc": 0, "stdout": "usage: nmb-cli [-h] {menu,status}\n", "stderr": "", "case_folder_changed": []any{}}
	p.reviewPython(c)
	c.Review.Verdict, c.Review.KF = goldenfile.VerdictSame, []string{}
	c.Expected = &goldenfile.Expected{Encoding: goldenfile.EncProperties,
		Output: map[string]any{"rc": 0, "stdout": "text", "stderr": "empty", "case_folder_changed": false, "events": 0}}
	return c
}

func TestHelpCaseIsPropertyCase(t *testing.T) {
	p := newPlant(t)
	if c, err := p.load(p.helpCase("same"), ""); err != nil || !c.Gating() {
		t.Fatalf("the brief's same --help property case: %v", err)
	}
	// nmb-helper --help exits 1 with its usage on stderr (KF-0063): python_wrong, not frozen.
	helper := p.helpCase("helper")
	helper.Input.Command = "nmb-helper"
	helper.Python.Run.Output = map[string]any{"rc": 1, "stdout": "", "stderr": "usage: nmb-helper ...\n", "case_folder_changed": []any{}}
	p.reviewPython(helper)
	helper.Review.Verdict, helper.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
	if _, err := p.load(helper, ""); err != nil {
		t.Errorf("python_wrong --help case with other properties refused: %v", err)
	}
	// A run that only tried actions (refused events, as nmb-invasive-log --help) differs by events.
	tried := p.helpCase("tried")
	tried.Python.Run.Events = []goldenfile.Event{{Event: "os.mkdir", Arg: "/var/log/nmb", Outcome: "refused"}}
	tried.Input.Declare = []goldenfile.Event{{Event: "os.mkdir", Arg: "/var/log/nmb"}}
	p.reviewPython(tried)
	tried.Review.Verdict, tried.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
	if _, err := p.load(tried, ""); err != nil {
		t.Errorf("python_wrong --help case that differs only by events refused: %v", err)
	}
	refusals := []struct {
		name, want string
		edit       func(*goldenfile.Case)
	}{
		{"python_wrong with Python's own properties", "frozen", func(c *goldenfile.Case) {
			c.Review.Verdict, c.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
		}},
		{"same with other properties", "differs from python", func(c *goldenfile.Case) { c.Expected.Output.(map[string]any)["rc"] = 1 }},
		{"--help with a byte expected", "properties only", func(c *goldenfile.Case) {
			c.Expected = &goldenfile.Expected{Encoding: goldenfile.EncJSON, Output: c.Python.Run.Output}
		}},
		{"properties for a command that is not --help", "--help case only", func(c *goldenfile.Case) { c.Input.Argv = []string{"menu"} }},
		{"an unknown property", "is not rc", func(c *goldenfile.Case) { c.Expected.Output.(map[string]any)["text"] = "usage" }},
		{"rc above 255", "exit code", func(c *goldenfile.Case) { c.Expected.Output.(map[string]any)["rc"] = 256 }},
		{"a stream value", "stdout must be", func(c *goldenfile.Case) { c.Expected.Output.(map[string]any)["stdout"] = "usage" }},
		{"a missing property", "case_folder_changed must be", func(c *goldenfile.Case) { delete(c.Expected.Output.(map[string]any), "case_folder_changed") }},
		{"properties with a log", "properties only", func(c *goldenfile.Case) { c.Expected.Log = []goldenfile.LogRecord{{Level: "INFO", Message: "m"}} }},
		{"properties in a python field", "not utf-8, hex, json or none", func(c *goldenfile.Case) {
			c.Python.Run.Encoding = goldenfile.EncProperties
			p.reviewPython(c)
		}},
	}
	for _, r := range refusals {
		c := p.helpCase("refused")
		r.edit(c)
		p.mustRefuse(r.name, c, r.want)
	}
}

// The gate use of a --help case: a native result with its own usage text passes; another exit
// code, or the usage on stderr, fails the gating case.
func TestHelpCaseGateCompare(t *testing.T) {
	p := newPlant(t)
	c, err := p.load(p.helpCase("same"), "")
	if err != nil {
		t.Fatal(err)
	}
	native := func(rc int, stdout, stderr string) goldenfile.Output {
		return goldenfile.Output{Kind: goldenfile.EncJSON, Value: map[string]any{"rc": rc, "stdout": stdout, "stderr": stderr, "case_folder_changed": []string{}}}
	}
	for name, tc := range map[string]struct {
		out  goldenfile.Output
		fail string
	}{
		"own usage text":  {native(0, "Usage: nmb-cli COMMAND\n", ""), ""},
		"exit 2":          {native(2, "Usage: nmb-cli COMMAND\n", ""), "output.rc"},
		"usage on stderr": {native(0, "", "Usage: nmb-cli COMMAND\n"), "output.stderr"},
	} {
		rec := &recordingTB{TB: t}
		goldenfile.Compare(rec, c, tc.out)
		joined := strings.Join(rec.errors, "\n")
		if (tc.fail == "") != (len(rec.errors) == 0) || !strings.Contains(joined, tc.fail) {
			t.Errorf("%s: errors %q, want one naming %q", name, joined, tc.fail)
		}
	}
}
