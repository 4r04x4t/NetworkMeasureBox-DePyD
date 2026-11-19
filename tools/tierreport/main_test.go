package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

const pkgA = "nmb/internal/sample/a"

// ev is one go test -json record for the test data.
type ev struct {
	Action  string
	Package string
	Test    string `json:",omitempty"`
	Output  string `json:",omitempty"`
}

func stream(t *testing.T, events ...ev) string {
	t.Helper()
	var b bytes.Buffer
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	return write(t, "run.json", b.String())
}

func write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func ran(test string, withTierLine bool) []ev {
	out := []ev{{Action: "run", Package: pkgA, Test: test}}
	if withTierLine {
		out = append(out, ev{Action: "output", Package: pkgA, Test: test,
			Output: "    a_test.go:9: NMB-TIER netns test=" + test + " kernel=k\n"})
	}
	return append(out, ev{Action: "pass", Package: pkgA, Test: test})
}

func notRunEvents(test string) []ev {
	return []ev{
		{Action: "run", Package: pkgA, Test: test},
		{Action: "output", Package: pkgA, Test: test,
			Output: "    a_test.go:9: NMB-NOT-RUN tier=netns feature=users test=" + test + " reason=newuidmap-missing detail=\"x\"\n"},
		{Action: "skip", Package: pkgA, Test: test},
	}
}

func runTool(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	rc := run(args, &out, &errOut)
	return rc, out.String(), errOut.String()
}

func TestCheckPassesWithTierLines(t *testing.T) {
	js := stream(t, append(ran("TestA", true), notRunEvents("TestB")...)...)
	list := write(t, "list", pkgA+"\t^(TestA|TestB)$\n")
	tsv := filepath.Join(t.TempDir(), "testbed.tsv")
	rc, out, errOut := runTool("check", "-mode", "netns", "-list", list, "-allow-notrun", "knob-unset,newuidmap-missing", "-tsv", tsv, js)
	if rc != exitOK {
		t.Fatalf("rc %d, want 0\n%s%s", rc, out, errOut)
	}
	if !strings.Contains(out, "NMB-TIER netns test=TestA") {
		t.Errorf("the stream is not printed as text:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Clean(tsv))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{tsvColumns, pkgA + "\tTestA\tnetns\tpass\t", "\tTestB\tnetns\tnot-run\tnewuidmap-missing\tx\t"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("testbed.tsv lacks %q:\n%s", want, data)
		}
	}
}

// A failed test is named at the end of the report, where the gate's tail of the log shows it.
func TestCheckNamesFailedTests(t *testing.T) {
	failed := []ev{{Action: "run", Package: pkgA, Test: "TestF"},
		{Action: "output", Package: pkgA, Test: "TestF", Output: "    a_test.go:9: NMB-TIER netns test=TestF kernel=k\n"},
		{Action: "fail", Package: pkgA, Test: "TestF"}}
	js := stream(t, append(ran("TestA", true), failed...)...)
	rc, out, _ := runTool("check", "-mode", "netns", "-tsv", filepath.Join(t.TempDir(), "t.tsv"), js)
	if rc != exitOK || !strings.Contains(out, "failed in run netns: "+pkgA+" TestF\n") {
		t.Fatalf("rc %d, want the failed test named:\n%s", rc, out)
	}
}

func TestCheckFailsTestWithoutTierLine(t *testing.T) {
	js := stream(t, ran("TestA", false)...)
	rc, out, _ := runTool("check", "-mode", "netns", "-tsv", filepath.Join(t.TempDir(), "t.tsv"), js)
	if rc != exitFindings || !strings.Contains(out, pkgA+" TestA: ran without its NMB-TIER netns line") {
		t.Fatalf("rc %d, want 1 with the finding:\n%s", rc, out)
	}
}

func TestCheckFailsDeclaredTestWithoutResult(t *testing.T) {
	js := stream(t, append(ran("TestA", true), ev{Action: "skip", Package: pkgA, Test: "TestB"})...)
	list := write(t, "list", pkgA+"\t^(TestA|TestB)$\n")
	rc, out, _ := runTool("check", "-mode", "netns", "-list", list, "-tsv", filepath.Join(t.TempDir(), "t.tsv"), js)
	if rc != exitFindings || !strings.Contains(out, pkgA+" TestB: skipped without an NMB-NOT-RUN line") {
		t.Fatalf("rc %d, want 1 with the finding:\n%s", rc, out)
	}
}

// A test that did not run for a reason the run does not accept is a finding (F-06b review round
// 2: in run N on the PC a Users bed that ended "newuidmap write refused" left the run green): by
// default no reason is accepted; -allow-notrun names the ones that are.
func TestCheckRefusesNotRunReasons(t *testing.T) {
	tsv := filepath.Join(t.TempDir(), "t.tsv")
	js := stream(t, append(ran("TestA", true), unitSkip("TestUsers", "netns", "newuidmap-write-refused-eperm")...)...)
	for _, allow := range []string{"", "knob-unset,not-a-box-test"} {
		rc, out, errOut := runTool("check", "-mode", "netns", "-allow-notrun", allow, "-tsv", tsv, js)
		if rc != exitFindings || !strings.Contains(out, "FINDING: "+pkgA+" TestUsers did not run (newuidmap-write-refused-eperm") {
			t.Errorf("-allow-notrun %q: rc %d, want 1 with the finding\n%s%s", allow, rc, out, errOut)
		}
	}
	if rc, out, _ := runTool("check", "-mode", "netns", "-allow-notrun", "newuidmap-write-refused-eperm", "-tsv", tsv, js); rc != exitOK {
		t.Errorf("with the reason accepted: rc %d\n%s", rc, out)
	}
	if rc, _, _ := runTool("check", "-mode", "netns", "-allow-notrun", "made-up", "-tsv", tsv, js); rc != exitError {
		t.Errorf("an unknown reason: rc %d, want 2", rc)
	}
}

func TestCheckRefusesBadInput(t *testing.T) {
	tsv := filepath.Join(t.TempDir(), "t.tsv")
	cases := map[string][]string{
		"not json":  {"check", "-mode", "netns", "-tsv", tsv, write(t, "bad.json", "PASS\n")},
		"bad list":  {"check", "-mode", "netns", "-list", write(t, "l", "nmb/x TestA\n"), "-tsv", tsv, stream(t, ran("TestA", true)...)},
		"bad mode":  {"check", "-mode", "unit", "-tsv", tsv, stream(t)},
		"no output": {"check", "-mode", "netns", stream(t)},
		"no file":   {"check", "-mode", "netns", "-tsv", tsv, filepath.Join(t.TempDir(), "missing.json")},
		"no args":   {},
		"unknown":   {"report"},
	}
	for name, args := range cases {
		if rc, out, errOut := runTool(args...); rc != exitError {
			t.Errorf("%s: rc %d, want 2\n%s%s", name, rc, out, errOut)
		}
	}
}

func TestNotRunTableNamesIds(t *testing.T) {
	briefs := t.TempDir()
	brief := "| REQ-TS-0199, KF-0134 | `netns`: `TestB`, `TestBB` |\n| REQ-RM-1353 | `TestBB` only |\n"
	if err := os.WriteFile(filepath.Join(briefs, "X-01.md"), []byte(brief), 0o600); err != nil {
		t.Fatal(err)
	}
	js := stream(t, append(ran("TestA", true), notRunEvents("TestB")...)...)
	tsv := filepath.Join(t.TempDir(), "testbed.tsv")
	if rc, out, errOut := runTool("check", "-mode", "netns", "-allow-notrun", "newuidmap-missing", "-tsv", tsv, js); rc != exitOK {
		t.Fatalf("check rc %d\n%s%s", rc, out, errOut)
	}
	rc, out, errOut := runTool("notrun", "-briefs", briefs, tsv)
	if rc != exitOK {
		t.Fatalf("rc %d\n%s%s", rc, out, errOut)
	}
	want := "netns\t" + pkgA + "\tTestB\tnewuidmap-missing\tx\t\tKF-0134,REQ-TS-0199\n"
	if !strings.Contains(out, want) || strings.Contains(out, "\tTestA\t") || !strings.Contains(out, "1 tests not run") {
		t.Errorf("table wrong, want the line %q and no passed test:\n%s", want, out)
	}
}

func TestNotRunNoneAndBadTSV(t *testing.T) {
	tsv := write(t, "testbed.tsv", tsvColumns+"\n"+pkgA+"\tTestA\tnetns\tpass\t\t\t\tnetns\t\t\tk\tyes\n")
	if rc, out, _ := runTool("notrun", "-briefs", t.TempDir(), tsv); rc != exitOK || !strings.Contains(out, "Not run: none") {
		t.Errorf("rc %d, want 0 and none:\n%s", rc, out)
	}
	for name, content := range map[string]string{"no header": "a\tb\n", "short row": tsvColumns + "\nx\ty\n"} {
		if rc, _, _ := runTool("notrun", "-briefs", t.TempDir(), write(t, "t.tsv", content)); rc != exitError {
			t.Errorf("%s: rc %d, want 2", name, rc)
		}
	}
	if rc, _, _ := runTool("notrun", tsv); rc != exitError {
		t.Errorf("without -briefs: rc %d, want 2", rc)
	}
}

func unitSkip(test, tierName, reason string) []ev {
	return []ev{
		{Action: "run", Package: pkgA, Test: test},
		{Action: "output", Package: pkgA, Test: test,
			Output: "    a_test.go:9: NMB-NOT-RUN tier=" + tierName + " feature=- test=" + test + " reason=" + reason + " detail=\"this run: unit\"\n"},
		{Action: "skip", Package: pkgA, Test: test},
	}
}

// A test that declares the netns tier at run time (its tier.Need skip line in a unit run) but
// that run N's list does not name is a finding: run N would never run it (gate finding of
// F-06b review round 1: a declaration through a helper, a block or a variable).
func TestDeclaredFindsNetnsTestMissingFromList(t *testing.T) {
	events := append(unitSkip("TestListed", "netns", "tier-not-in-run"), unitSkip("TestHidden", "netns", "tier-not-in-run")...)
	events = append(events, unitSkip("TestGuest", "guest", "tier-not-in-run")...)
	events = append(events, ev{Action: "run", Package: pkgA, Test: "TestUnit"}, ev{Action: "pass", Package: pkgA, Test: "TestUnit"})
	js := stream(t, events...)
	list := write(t, "list", pkgA+"\t^(TestListed)$\n")
	rc, out, errOut := runTool("declared", "-list", list, js)
	if rc != exitFindings || !strings.Contains(out, "FINDING: "+pkgA+" TestHidden declared the netns tier at run time") {
		t.Fatalf("rc %d, want 1 with the finding for TestHidden:\n%s%s", rc, out, errOut)
	}
	if strings.Contains(out, "TestListed declared") || strings.Contains(out, "TestGuest declared") || !strings.Contains(out, "2 tests declared the netns tier") {
		t.Errorf("wrong findings or count:\n%s", out)
	}
	if rc, out, _ := runTool("declared", "-list", write(t, "l2", pkgA+"\t^(TestHidden|TestListed)$\n"), js); rc != exitOK {
		t.Errorf("with both listed: rc %d\n%s", rc, out)
	}
	if rc, _, _ := runTool("declared", js); rc != exitError {
		t.Errorf("without -list: rc %d, want 2", rc)
	}
}

// Box mode that makes no bed proves nothing (brief F-06 5.4.7): with -box, a run in which no test
// passed is a finding; one passed test is enough.
func TestCheckBoxModeNeedsABed(t *testing.T) {
	tsv := filepath.Join(t.TempDir(), "t.tsv")
	noBed := stream(t, unitSkip("TestA", "netns", "not-a-box-test")...)
	rc, out, _ := runTool("check", "-mode", "netns", "-box", "-allow-notrun", "not-a-box-test", "-tsv", tsv, noBed)
	if rc != exitFindings || !strings.Contains(out, "FINDING: box mode made no bed") {
		t.Fatalf("rc %d, want 1 with the finding:\n%s", rc, out)
	}
	if rc, out, _ := runTool("check", "-mode", "netns", "-allow-notrun", "not-a-box-test", "-tsv", tsv, noBed); rc != exitOK {
		t.Errorf("the same run outside box mode: rc %d\n%s", rc, out)
	}
	bed := stream(t, append(unitSkip("TestA", "netns", "not-a-box-test"), ran("TestB", true)...)...)
	if rc, out, _ := runTool("check", "-mode", "netns", "-box", "-allow-notrun", "not-a-box-test", "-tsv", tsv, bed); rc != exitOK || !strings.Contains(out, "box mode: 1 tests passed") {
		t.Errorf("with one bed: rc %d\n%s", rc, out)
	}
}

// The not-run table over several files (run N and run N-arm): a test not run in one file but
// passed in another is not listed; a test not run in both is listed once.
func TestNotRunAcrossFiles(t *testing.T) {
	row := func(test, result string) string {
		return pkgA + "\t" + test + "\tnetns\t" + result + "\tknob-unset\td\t-\tnetns\t\t\tk\tyes\n"
	}
	n := write(t, "n.tsv", tsvColumns+"\n"+row("TestArm", "not-run")+row("TestBoth", "not-run"))
	arm := write(t, "arm.tsv", tsvColumns+"\n"+row("TestArm", "pass")+row("TestBoth", "not-run"))
	rc, out, errOut := runTool("notrun", "-briefs", t.TempDir(), n, arm)
	if rc != exitOK || strings.Contains(out, "\tTestArm\t") || strings.Count(out, "\tTestBoth\t") != 1 || !strings.Contains(out, "1 tests not run") {
		t.Fatalf("rc %d, want TestBoth once and no TestArm:\n%s%s", rc, out, errOut)
	}
}
