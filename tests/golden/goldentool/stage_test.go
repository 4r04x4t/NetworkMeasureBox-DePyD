package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// stageGolden is a planted golden folder with the repository's groups.tsv; goldentool reads it
// through NMB_GOLDEN_DIR, as tools/pyref.sh sets it.
func stageGolden(t *testing.T) string {
	t.Helper()
	root, err := goldenfile.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	groups, err := readFile(filepath.Join(root, "tests/golden/groups.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join(t.TempDir(), "golden")
	put(t, filepath.Join(golden, "groups.tsv"), string(groups))
	put(t, filepath.Join(golden, "inputs/selftest/own.txt"), "a value of the repository\n")
	t.Setenv("NMB_GOLDEN_DIR", golden)
	return golden
}

// put writes a file of a test's temporary folder through the tool's own file functions.
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := mkdirAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

// stage runs goldentool stage on one input text and returns its exit code, its message and the
// run folder.
func stage(t *testing.T, golden, group, input string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.json")
	put(t, in, input)
	var out, errOut bytes.Buffer
	run1 := filepath.Join(dir, "run1")
	rc := run([]string{"stage", in, golden, run1, group}, &out, &errOut)
	return rc, errOut.String(), run1
}

// Brief section 9: a differential input is checked as a case's input before anything is staged
// (verifier F-05a round 3, blocking 2): a folder of its path that is a symbolic link to a folder
// outside inputs/ is refused, and no file of that folder is copied into the run folder.
func TestStageRefusesLinkedInputFolder(t *testing.T) {
	golden := stageGolden(t)
	host := filepath.Join(t.TempDir(), "hostdir")
	put(t, filepath.Join(host, "secret.txt"), "a value of the host\n")
	put(t, filepath.Join(host, "sub/secret.txt"), "a value of the host\n")
	if err := os.Symlink(host, filepath.Join(golden, "inputs/selftest/link")); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"file", "meminfo", "tree", "db"} {
		rel := "selftest/link/secret.txt"
		if field == "tree" {
			rel = "selftest/link/sub"
		}
		rc, msg, run1 := stage(t, golden, "selftest", `{"kind":"call","call":"echo","args":{"value":"x"},"`+field+`":"`+rel+`"}`)
		if rc == exitOK || !strings.Contains(msg, "symbolic link") {
			t.Errorf("%s through a linked folder: rc %d (%s), want a refusal naming the link", field, rc, msg)
		}
		if _, err := os.Stat(filepath.Join(run1, "inputs")); !os.IsNotExist(err) {
			t.Errorf("%s through a linked folder: inputs/ was staged (%v)", field, err)
		}
	}
	rc, msg, run1 := stage(t, golden, "selftest", `{"kind":"call","call":"echo","args":{"value":"x"},"file":"selftest/own.txt"}`)
	if rc != exitOK {
		t.Fatalf("an input file inside inputs/: rc %d (%s)", rc, msg)
	}
	if data, err := readFile(filepath.Join(run1, "inputs/selftest/own.txt")); err != nil || string(data) != "a value of the repository\n" {
		t.Errorf("the input file was not staged: %q %v", data, err)
	}
}

// The group's columns hold for a differential input as for a case (verifier F-05a round 3, minor
// 2): a sink, a patch, a kind or a call the group does not list is refused before it is staged.
func TestStageChecksTheGroup(t *testing.T) {
	golden := stageGolden(t)
	for name, c := range map[string]struct{ group, input, want string }{
		"write sink, group without sinks": {"tether", `{"kind":"call","call":"usb_tether_kind","sinks":{"writes":["/proc/sys/"]}}`, "sink write is not listed"},
		"write sink of group config":      {"config", `{"kind":"call","call":"load_config","sinks":{"writes":["/proc/sys/"]}}`, "sink write is not listed"},
		"patch of another group":          {"tether", `{"kind":"call","call":"usb_tether_kind","patch":[{"module":"nmb.netd.kernel","name":"SYSFS_NET","path":"/tmp/case/inputs/x"}]}`, "not listed for group tether"},
		"kind the group has not":          {"selftest", `{"kind":"bytes","call":"parse_int","hex":"00"}`, "not a kind of group"},
		"call the group has not":          {"selftest", `{"kind":"call","call":"load_config"}`, "not in the call list"},
	} {
		rc, msg, _ := stage(t, golden, c.group, c.input)
		if rc == exitOK || !strings.Contains(msg, c.want) {
			t.Errorf("%s: rc %d (%s), want a refusal containing %q", name, rc, msg, c.want)
		}
	}
	rc, msg, _ := stage(t, golden, "selftest", `{"kind":"call","call":"kernel_tuning","sinks":{"writes":["/proc/sys/"]}}`)
	if rc != exitOK {
		t.Errorf("a write sink of a group that lists it: rc %d (%s)", rc, msg)
	}
}

// differential.sh --cases: the Python line of a case's own input maps the exception through the
// case's error_kinds, as the gate reads the case's python side; another input (another name, or
// the case's name with another input) goes through the group's errors column (verifier F-05a
// round 3, minor 3).
func TestPythonLineUsesTheCaseTable(t *testing.T) {
	golden := stageGolden(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "cases", "p.json")
	put(t, in, `{"kind":"text","call":"parse_int","text":"x"}`+"\n")
	casePath := filepath.Join(golden, "cases/selftest/p.json")
	var out, errOut bytes.Buffer
	if rc := run([]string{"new-case", "selftest", "p", in, casePath}, &out, &errOut); rc != exitOK {
		t.Fatalf("new-case: rc %d (%s)", rc, errOut.String())
	}
	data, err := readFile(casePath)
	if err != nil {
		t.Fatal(err)
	}
	c, err := goldenfile.ParseCase(data)
	if err != nil {
		t.Fatal(err)
	}
	c.ErrorKinds = map[string]string{"ValueError": "not_a_number"}
	enc, err := goldenfile.EncodeCase(c)
	if err != nil {
		t.Fatal(err)
	}
	put(t, casePath, string(enc))
	var runs []string
	for i, r := range []string{`["UTC",0]`, `["UTC",1]`, `["Pacific/Chatham",0]`, `["Pacific/Chatham",1]`} {
		p := filepath.Join(dir, fmt.Sprintf("r%d.json", i+1))
		put(t, p, `{"child_hook":null,"modules":[],"python":{"encoding":"none","events":[],"exception":"ValueError","log":[],"output":null},"run":`+r+`,"versions":{},"violations":[]}`)
		runs = append(runs, p)
	}
	other := filepath.Join(dir, "other", "p.json")
	put(t, other, `{"kind":"text","call":"parse_int","text":"y"}`+"\n")
	named := filepath.Join(dir, "cases", "q.json")
	put(t, named, `{"kind":"text","call":"parse_int","text":"x"}`+"\n")
	for file, want := range map[string]string{in: `"error_kind":"not_a_number"`, other: `"error_kind":"refused"`, named: `"error_kind":"refused"`} {
		out.Reset()
		errOut.Reset()
		if rc := run(append([]string{"python-line", "selftest", file}, runs...), &out, &errOut); rc != exitOK || !strings.Contains(out.String(), want) {
			t.Errorf("%s: rc %d, line %s (%s), want %s", file, rc, out.String(), errOut.String(), want)
		}
	}
}
