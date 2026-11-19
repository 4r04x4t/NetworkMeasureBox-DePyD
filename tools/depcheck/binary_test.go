package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// versionM is go version -m of an nmbd that links one module besides the standard library.
const versionM = "dist/linux-amd64/nmbd: go1.27.4\n\tpath\tnmb/cmd/nmbd\n\tmod\tnmb\t(devel)\t\n" +
	"\tdep\texample.com/lib\tv1.2.3\th1:x=\n\tbuild\tCGO_ENABLED=0\n"

func binaryList(t *testing.T, use string) string {
	t.Helper()
	row := "| lib | module | `example.com/lib` | `v1.2.3` | MIT | https://example.com | " + use + " | `" +
		strings.Repeat("cd", 32) + "` | F-06 | 2026-11-12 |\n"
	doc := strings.Replace(goodTable, "\n\nNotes", "\n"+strings.TrimSuffix(row, "\n")+"\n\nNotes", 1)
	list := filepath.Join(t.TempDir(), "deps.md")
	if err := os.WriteFile(list, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return list
}

func versionGo(out string) goRunner {
	return func(_ string, args ...string) ([]byte, error) {
		if len(args) == 3 && args[0] == "version" && args[1] == "-m" {
			return []byte(out), nil
		}
		return nil, errors.New("unexpected go " + strings.Join(args, " "))
	}
}

func TestTestOnlyModuleInNmbdFails(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"-list", binaryList(t, "test only"), "nmbd", "dist/linux-amd64/nmbd"}, versionGo(versionM), &out, &errOut)
	if code != exitProblems || !strings.Contains(out.String(), `example.com/lib v1.2.3 is listed "test only", but dist/linux-amd64/nmbd links it`) {
		t.Errorf("exit %d, want 1 with the problem:\n%s%s", code, out.String(), errOut.String())
	}
}

func TestBuiltInModuleInNmbdPasses(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"-list", binaryList(t, "built in"), "nmbd", "a", "b"}, versionGo(versionM), &out, &errOut)
	if code != exitOK || strings.Count(out.String(), `links 1 modules, 0 of them listed "test only"`) != 2 {
		t.Errorf("exit %d, want 0 for both binaries:\n%s%s", code, out.String(), errOut.String())
	}
}

func TestNmbdCheckRefusesMissingInput(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-list", binaryList(t, "test only"), "nmbd"}, versionGo(versionM), &out, &errOut); code != exitError {
		t.Errorf("no binary: exit %d, want 2", code)
	}
	failing := func(string, ...string) ([]byte, error) { return nil, errors.New("no such file") }
	if code := run([]string{"-list", binaryList(t, "test only"), "nmbd", "x"}, failing, &out, &errOut); code != exitError {
		t.Errorf("go version -m failed: exit %d, want 2", code)
	}
}

func TestLinkedModulesReadsDepLinesOnly(t *testing.T) {
	out := versionM + "\tdep\texample.com/old\tv1.0.0\n\t=>\texample.com/new\tv1.1.0\th1:y=\n"
	got := linkedModules(out)
	want := []Require{{"example.com/lib", "v1.2.3"}, {"example.com/old", "v1.0.0"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
}
