//go:build !router

package routerd

import (
	"slices"
	"testing"

	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
)

// botMay: the general build's bot may call the verbs of botVerbs beside status.get.
func botMay(verb string) bool { return slices.Contains(botVerbs(), verb) }

// S-11g: openToBot adds bot to exactly the verbs of botVerbs and keeps root; speed.stop stays
// root's only.
func TestOpenToBot(t *testing.T) {
	root := ipc.Callers{Components: []string{RootComponent}}
	verbs := openToBot(append(runnerVerbsFor(root), ipc.Verb{Spec: ipc.Spec{Name: VerbOutages, Callers: root}}))
	for _, v := range verbs {
		bot := slices.Contains(v.Callers.Components, BotComponent)
		if bot != botMay(v.Name) || !slices.Contains(v.Callers.Components, RootComponent) {
			t.Errorf("%s: callers %v", v.Name, v.Callers.Components)
		}
	}
	if slices.Contains(root.Components, BotComponent) {
		t.Error("the shared callers were changed")
	}
	for _, closed := range []string{runner.VerbStop, runner.VerbRun} {
		if botMay(closed) {
			t.Errorf("%s open to the bot", closed)
		}
	}
}

func runnerVerbsFor(c ipc.Callers) []ipc.Verb {
	var out []ipc.Verb
	for _, s := range runner.Specs(c) {
		out = append(out, ipc.Verb{Spec: s})
	}
	out = append(out, ipc.Verb{Spec: ipc.Spec{Name: runner.VerbRunEngine, Callers: c}})
	return out
}
