package nmbcli

import (
	"bytes"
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
