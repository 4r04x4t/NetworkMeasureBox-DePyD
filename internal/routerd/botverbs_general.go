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
// The report verbs (package R-03b): the dossier of a window is made by report.dossier and read
// in parts by report.part (an answer frame holds 64 KiB; a dossier is larger).
const (
	VerbReport     = "report.dossier"
	VerbReportPart = "report.part"
)

func botVerbs() []string {
	return []string{speedstore.VerbResults, VerbOutages, runner.VerbRunEngine, runner.VerbJob, VerbReport, VerbReportPart}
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

// verbSource is a history that serves verbs of its own (the general build's report verbs,
// package R-03b); they are opened to the bot by openToBot.
type verbSource interface{ Verbs() []ipc.Verb }

// historyVerbs are the history's verbs; none without a history.
func (dm *daemon) historyVerbs() []ipc.Verb {
	vs, ok := dm.historyAny().(verbSource)
	if !ok {
		return nil
	}
	return openToBot(vs.Verbs())
}
