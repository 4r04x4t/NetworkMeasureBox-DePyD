package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

func TestUnknownCommandIsUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if rc := run([]string{"nope"}, &out, &errOut); rc != exitUsage || !strings.Contains(errOut.String(), "usage") {
		t.Errorf("rc %d, stderr %q", rc, errOut.String())
	}
	if rc := run(nil, &out, &errOut); rc != exitUsage {
		t.Errorf("no command: rc %d", rc)
	}
}

// The source search finds each name of 5.3 point 6 and the SQL clock reads, and not their
// look-alikes.
func TestSearchPatterns(t *testing.T) {
	hits := map[string]bool{
		"x = os.statvfs(p)": true, "shutil.disk_usage('/')": true, "import resource": true,
		"posix.uname()": true, "_socket.gethostname()": true, "SELECT CURRENT_TIMESTAMP": true,
		"WHERE ts > strftime('%s', 'now')": true, "uuid.getnode()": true,
		"import posixpath": false, "os.path.exists(p)": false, "socket.gethostname()": false,
		"datetime.now()": false, "a resource of the box": false,
		// Aliased and from-imported forms (verifier, round 1: an aliased form in nmb/web/server.py).
		"_sh.disk_usage(p)": true, "from os import statvfs": true, "os.fstatvfs(fd)": true,
		"getattr(os, 'statvfs')": true, "from os import times": true, "from os import *": true,
		"import os as _os": true, "from resource import getrusage": true, "from posix import uname": true,
		"from _socket import gethostname": true, "from multiprocessing import cpu_count": true,
		"three times a day": false, "import os": false, "from os import path": false,
		// File times (verifier, round 2: file-time reads in nmb/config.py and nmb/netd/daemon.py).
		"m = p.stat().st_mtime": true, "conf = (st.st_mtime_ns, st.st_size)": true, "os.path.getmtime(p)": true,
		"os.path.getctime(p)": true, "st.st_atime": true, "st.st_birthtime": true,
		"st.st_size": false, "mtime = 0": false, "info.mtime = 1": false,
	}
	dir := t.TempDir()
	for line, want := range hits {
		if err := os.WriteFile(filepath.Join(dir, "m.py"), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := searchFile(dir, "m.py")
		if err != nil {
			t.Fatal(err)
		}
		if (len(got) > 0) != want {
			t.Errorf("%q: hits %v, want hit=%v", line, got, want)
		}
	}
}

func TestCorpusValue(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{"go test fuzz v1\nstring(\"\\u0661\\u0662\")\n": "١٢", "go test fuzz v1\n[]byte(\"a\\x00\")\n": "a\x00"}
	for text, want := range cases {
		p := filepath.Join(dir, "c")
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := corpusValue(p); err != nil || got != want {
			t.Errorf("%q: %q, %v", text, got, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "bad"), []byte("go test fuzz v1\nint(5)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := corpusValue(filepath.Join(dir, "bad")); err == nil {
		t.Error("an int corpus value was accepted for a text parser")
	}
}

// pythonOf: four equal runs give one output; differing runs give runs_differ grouped by output,
// in the order of their first run.
func TestPythonOfGroupsRuns(t *testing.T) {
	mk := func(zone string, seed int, out string) *runResult {
		return &runResult{Run: goldenfile.RunID{Zone: zone, Seed: seed}, Python: goldenfile.PythonRun{Output: out, Encoding: goldenfile.EncText, Log: []goldenfile.LogRecord{}, Events: []goldenfile.Event{}}}
	}
	same := []*runResult{mk("UTC", 0, "a"), mk("UTC", 1, "a"), mk("Pacific/Chatham", 0, "a"), mk("Pacific/Chatham", 1, "a")}
	if py, differ, err := pythonOf(same); err != nil || differ || py.Run == nil {
		t.Fatalf("equal runs: %v %v", differ, err)
	}
	seeds := []*runResult{mk("UTC", 0, "a"), mk("UTC", 1, "b"), mk("Pacific/Chatham", 0, "a"), mk("Pacific/Chatham", 1, "b")}
	py, differ, err := pythonOf(seeds)
	if err != nil || !differ || len(py.Differ) != 2 {
		t.Fatalf("seed difference: %v %v", differ, err)
	}
	if r := py.Differ[0].Runs; len(r) != 2 || r[0].Seed != 0 || r[1].Seed != 0 {
		t.Errorf("first group %v, want the two seed-0 runs", r)
	}
}

func TestWalk(t *testing.T) {
	tree, _ := goldenfile.ParseTree([]byte(`{"a": [{"b": 1}, {"b": 2}]}`))
	if v, err := walk(tree, "a.1.b"); err != nil || string(v.(interface{ String() string }).String()) != "2" {
		t.Errorf("a.1.b: %v %v", v, err)
	}
	for _, bad := range []string{"a.2.b", "x", "a.b"} {
		if _, err := walk(tree, bad); err == nil {
			t.Errorf("%s: found", bad)
		}
	}
}

// A mixed state declares only bridge surfaces (5.5 table): the selftest group's bridge call echo
// and its commands; a text parser or a function-level call stops the run.
func TestKindsWithinBridge(t *testing.T) {
	dir := t.TempDir()
	for line, ok := range map[string]bool{
		`{"calls":["echo","nmb-cli"],"kinds":["call","command","exchange"]}`: true,
		`{"calls":["echo","parse_int"],"kinds":["call","text"]}`:             false,
		`{"calls":["open_path"],"kinds":["call"]}`:                           false,
	} {
		p := filepath.Join(dir, "kinds.json")
		if err := os.WriteFile(p, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		rc := run([]string{"kinds-within", "selftest", "mixed:selftest-1", p}, &out, &errOut)
		if (rc == exitOK) != ok || (!ok && rc != exitUsage) {
			t.Errorf("%s: rc %d (%s), want ok=%v", line, rc, errOut.String(), ok)
		}
	}
}

// goldentool compare stops with exit 2 on a line whose frame fields are not of the exchange form
// (a span outside the frame, the side's own length-only field, a bad direction): the outputs of
// another side are data, and the comparison never panics on them (verifier F-05a round 2).
func TestCompareStopsOnBadLine(t *testing.T) {
	dir := t.TempDir()
	in, report := filepath.Join(dir, "in"), filepath.Join(dir, "report")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	input := `{"kind":"exchange","role":"server","frames":[{"dir":"to_box","data":"6869","note":""}]}` + "\n"
	if err := os.WriteFile(filepath.Join(in, "a.json"), []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	line := `{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"none","frames":[{"data":"6869","dir":"to_box","note":""}],"output":null},"side":"SIDE"}`
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	goFile := write("go.jsonl", strings.Replace(line, "SIDE", "go", 1))
	for name, bad := range map[string]string{
		"span outside the frame": strings.Replace(line, `"note":""}`, `"length_only":[{"length":2,"offset":-5,"reason":"x"}],"note":""}`, 1),
		"own length-only field":  strings.Replace(line, `"note":""}`, `"length_only":[{"length":2,"offset":0,"reason":"x"}],"note":""}`, 1),
		"direction sideways":     strings.Replace(line, `"to_box"`, `"sideways"`, 1),
	} {
		cFile := write("c.jsonl", strings.Replace(bad, "SIDE", "c", 1))
		var out, errOut bytes.Buffer
		rc := run([]string{"compare", "selftest", in, report, "go=" + in + ":" + goFile, "c=" + in + ":" + cFile}, &out, &errOut)
		if rc != exitUsage {
			t.Errorf("%s: rc %d (%s), want %d", name, rc, errOut.String(), exitUsage)
		}
	}
	cFile := write("c.jsonl", strings.Replace(line, "SIDE", "c", 1))
	var out, errOut bytes.Buffer
	if rc := run([]string{"compare", "selftest", in, report, "go=" + in + ":" + goFile, "c=" + in + ":" + cFile}, &out, &errOut); rc != exitOK {
		t.Errorf("good lines: rc %d (%s)", rc, errOut.String())
	}
}

// harness-files prints the harness list that the capture's provenance.driver is read from.
func TestHarnessFilesCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if rc := run([]string{"harness-files"}, &out, &errOut); rc != exitOK || out.String() != strings.Join(goldenfile.HarnessFiles(), "\n")+"\n" {
		t.Errorf("rc %d, output %q (%s)", rc, out.String(), errOut.String())
	}
}
