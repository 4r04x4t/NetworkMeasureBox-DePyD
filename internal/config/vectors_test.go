package config

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// The vectors of spec/vectors/config with op "load" run against the loader (brief 6.1,
// REQ-WP-0061). A value the vector names must be the loader's; each issue the vector lists must
// be the loader's (code, key, line, severity).

type vecIssue struct {
	Key, Code, Severity string
	Line                int
}

type loadVector struct {
	ID    string `json:"id"`
	Input struct {
		File   string `json:"file"`
		Origin string `json:"origin"`
	} `json:"input"`
	Expect struct {
		Output struct {
			Values   map[string]*string `json:"values"`
			Issues   []vecIssue         `json:"issues"`
			NoErrors bool               `json:"no_errors"`
			Rules    []struct {
				ID       string `json:"id"`
				Severity string `json:"severity"`
			} `json:"rules"`
		} `json:"output"`
	} `json:"expect"`
}

type vecFile struct {
	Op      string       `json:"op"`
	Vectors []loadVector `json:"vectors"`
}

// loadVectors returns every vector of op, read through a file system rooted at the vectors'
// folder (no path leaves it).
func loadVectors(t *testing.T, op string) []loadVector {
	t.Helper()
	fsys := os.DirFS("../../spec/vectors/config")
	var out []loadVector
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".json" {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var f vecFile
		if err := json.Unmarshal(b, &f); err != nil {
			return err
		}
		if f.Op == op {
			out = append(out, f.Vectors...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// vectorProblems runs one load vector and lists how the loader differs from it.
func vectorProblems(tab *schema.Table, v loadVector) []string {
	origin := OriginNative
	if v.Input.Origin == "python" {
		origin = OriginPython
	}
	l := load(tab, []byte(v.Input.File), origin)
	l.loadRules(tab)
	var out []string
	for k, want := range v.Expect.Output.Values {
		got, ok := l.values[k]
		switch {
		case want == nil && ok:
			out = append(out, k+" = "+got+", want no value")
		case want != nil && (!ok || got != *want):
			out = append(out, k+" = "+got+", want "+*want)
		}
	}
	for _, wi := range v.Expect.Output.Issues {
		if !hasIssue(l.issues, wi.Key, wi.Code, wi.Line, wi.Severity) {
			out = append(out, "missing issue "+wi.Key+" "+wi.Code)
		}
	}
	if v.Expect.Output.NoErrors {
		out = append(out, errorIssues(l.issues)...)
	}
	for _, r := range v.Expect.Output.Rules {
		if !slices.ContainsFunc(l.issues, func(is Issue) bool { return is.Code == "rule:"+r.ID && is.Severity == r.Severity }) {
			out = append(out, "missing rule "+r.ID)
		}
	}
	return out
}

func TestLoadVectors(t *testing.T) {
	tab := schema.Load()
	vs := loadVectors(t, "load")
	if len(vs) == 0 {
		t.Fatal("no load vectors found")
	}
	for _, v := range vs {
		if p := vectorProblems(tab, v); len(p) > 0 {
			t.Errorf("%s: %s (a generated vector after a keys.json change: tools/configvectors/regen.sh)", v.ID, strings.Join(p, "; "))
		}
	}
}

func hasIssue(list []Issue, key, code string, line int, sev string) bool {
	for _, is := range list {
		if is.Key == key && is.Code == code && (line == 0 || is.Line == line) && (sev == "" || is.Severity == sev) {
			return true
		}
	}
	return false
}

// FuzzLoad: the loader never fails or panics, and every value it gives passes its key's check
// again (REQ-RM-1078, KF-0219).
func FuzzLoad(f *testing.F) {
	tab := schema.Load()
	for _, s := range []string{"[web]\nport = 1\n", "[speedtest]\nuser_agent_mode = custom\nuser_agent = A/1\n",
		"[traffic_gate]\nidle_threshold_kbps = 5\n", "[network]\ndns_fallback_servers = ;\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		l := load(tab, []byte(text), OriginPython)
		for name, v := range l.values {
			k, ok := tab.Lookup(name)
			if !ok {
				t.Fatalf("value for unknown key %s", name)
			}
			if v != "" && !value.Check(k, v).OK {
				t.Fatalf("%s = %q does not pass its check", name, v)
			}
		}
	})
}

// errorIssues lists the issues of severity error.
func errorIssues(issues []Issue) []string {
	var out []string
	for _, is := range issues {
		if is.Severity == "error" {
			out = append(out, "error issue "+is.Key+" "+is.Code)
		}
	}
	return out
}
