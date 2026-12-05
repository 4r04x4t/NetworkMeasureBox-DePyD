//go:build !router

package nmbcli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// LLMB: llm asks the stored summary, llm fresh a fresh one; the text is printed as it came.
func TestLLMCommand(t *testing.T) {
	if p := planFor(call{name: "llm"}); p.paths[0] != "/api/dev/llm.md" {
		t.Fatal(p.paths)
	}
	if p := planFor(call{name: "llm", arg: "fresh"}); p.paths[0] != "/api/dev/llm.md?fresh=1" {
		t.Fatal(p.paths)
	}
	if checkArgs(call{name: "llm", cmd: command{name: "llm", maxArg: 1}, args: []string{"now"}, arg: "now"}) == nil {
		t.Fatal("an unknown argument was taken")
	}
	var out bytes.Buffer
	if showLLM(Deps{Stdout: &out}, call{name: "llm"}, [][]byte{[]byte(`{"name":"nmb-llm-summary.md","text":"# s\n"}`)}) != ExitOK || out.String() != "# s\n" {
		t.Fatalf("%q", out.String())
	}
}

// Live bug 2026-12-05: root's `nmb-cli llm` gave nothing. Root's llm asks nmbd (diag.llm) and
// prints the text; a failed or missing socket is a refusal with a reason, never silence.
func TestRootLLMUsesTheSocket(t *testing.T) {
	var out, errb bytes.Buffer
	asked := 0
	d := Deps{Root: true, StdinTerminal: true, Stdout: &out, Stderr: &errb,
		Socket: Socket{LLM: func() ([]byte, error) { asked++; return []byte("# summary\n"), nil }}}
	for _, args := range [][]string{{"llm"}, {"llm", "fresh"}} {
		out.Reset()
		if Main(d, args) != ExitOK || out.String() != "# summary\n" {
			t.Fatalf("%v: %q %q", args, out.String(), errb.String())
		}
	}
	if asked != 2 {
		t.Fatalf("asked %d", asked)
	}
	d.Socket.LLM = func() ([]byte, error) { return nil, errors.New("nmbd is not running") }
	if Main(d, []string{"llm"}) != ExitFailure || !strings.Contains(errb.String(), "nmbd is not running") {
		t.Fatalf("%q", errb.String())
	}
	errb.Reset()
	d.Socket.LLM = nil
	if Main(d, []string{"llm"}) != ExitFailure || errb.Len() == 0 {
		t.Fatal("no socket gave no reason")
	}
}

// Every web-only command as root on a terminal either asks the password without echo and runs,
// or refuses with a reason; none ends silently with success.
func TestRootWebCommandsNeverSilent(t *testing.T) {
	box := &fakeBox{}
	srv := runCLIWeb(t, box)
	for _, c := range commands() {
		if c.route != routeWeb || c.name == "llm" {
			continue
		}
		args := append(strings.Fields(c.name), webArgOf(c.name)...)
		var out, errb bytes.Buffer
		d := Deps{Root: true, StdinTerminal: true, Stdout: &out, Stderr: &errb, Web: srv}
		if code := Main(d, args); code == ExitOK || errb.Len() == 0 {
			t.Errorf("%v without a prompt: %d %q", args, code, errb.String())
		}
		out.Reset()
		errb.Reset()
		asked := false
		d.ReadSecret = func(string) (string, error) { asked = true; return testPW, nil }
		if code := Main(d, args); !asked || code == ExitOK && out.Len() == 0 || code != ExitOK && errb.Len() == 0 {
			t.Errorf("%v with a prompt: asked %v, %d %q %q", args, asked, code, out.String(), errb.String())
		}
	}
}

// webArgOf is a valid argument for the commands that need one.
func webArgOf(name string) []string {
	return map[string][]string{"show": {"home"}, "api": {"/api/status"}}[name]
}
