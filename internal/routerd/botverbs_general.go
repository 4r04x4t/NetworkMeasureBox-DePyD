//go:build !router

package routerd

import (
	"slices"

	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
)

// botVerbs are the verbs the general build's bot may call beside status.get (package S-11g):
// the speed rows, the outages, a run of one engine (speed.run_engine, admitted like the web
// page's) and its job (package S-11h). speed.run (a root's run), speed.stop and every other
// verb stay closed to it.
func botVerbs() []string {
	return []string{speedstore.VerbResults, VerbOutages, runner.VerbRunEngine, runner.VerbJob}
}

// openToBot adds the component bot to the callers of the verbs of botVerbs.
func openToBot(verbs []ipc.Verb) []ipc.Verb {
	open := botVerbs()
	for i := range verbs {
		c := &verbs[i].Callers
		if slices.Contains(open, verbs[i].Name) && !c.AnyComponent && !slices.Contains(c.Components, BotComponent) {
			c.Components = append(slices.Clone(c.Components), BotComponent)
		}
	}
	return verbs
}
