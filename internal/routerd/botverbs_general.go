//go:build !router

package routerd

import (
	"context"
	"math"
	"slices"

	"nmb/internal/probe/outage"

	"nmb/internal/botstat"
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
	// VerbDiag is the diagnostics Markdown (the web's /api/dev/diagnostics.md) for the bot's
	// /diag, /ai and /llm, read in parts with VerbReportPart (package GAPS-4).
	VerbDiag = "diag.markdown"
	// VerbLLM is the fresh AI summary (the web's /api/dev/llm.md?fresh=1) for the bot's /ai and
	// /llm, read in parts with VerbReportPart (package LLMB).
	VerbLLM = "diag.llm"
	// VerbBotSettings is the bot's settings set from the web page or the CLI (package BOTCONF).
	VerbBotSettings = "bot.settings"
)

func botVerbs() []string {
	v := []string{speedstore.VerbResults, VerbOutages, runner.VerbRunEngine, runner.VerbJob, runner.VerbPaused, VerbReport, VerbReportPart, VerbDiag, VerbLLM, VerbBotSettings}
	v = append(v, botstat.VerbHeal, botstat.VerbHealRequest) // self-heal (package HEAL)
	v = append(v, botstat.Verbs()...)                        // the read-only status summaries (package BOTP)
	return append(v, botstat.ActionVerbs()...)               // the owner's service commands (package BOTP slice 3)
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

// outageSource is a history that lists the closed outages (package C-02c follow-up).
type outageSource interface {
	OutageRows(after int64, limit int) ([]outage.Row, bool, bool)
}

// historyOutages serves probe.outages' closed rows from the history when there is one; the
// open outage, the store name and the checks stay the probe's (h). A history that cannot be read
// leaves h's answer.
func (dm *daemon) historyOutages(ow *outageWatch) ipc.Handler {
	h := ow.serve
	src, ok := dm.historyAny().(outageSource)
	if !ok {
		return h
	}
	return func(ctx context.Context, req *ipc.Request) (any, error) {
		out, err := h(ctx, req)
		page, ok := out.(OutagePage)
		if err != nil || !ok {
			return out, err
		}
		a := OutageArgs{Limit: MaxOutageRows}
		if len(req.Args) > 0 && req.Decode(&a) != nil {
			return out, err
		}
		if rows, more, got := src.OutageRows(a.AfterID, a.Limit); got {
			page.Rows, page.More, page.Open = rows, more, nil
			if !more {
				page.Open = ow.page(math.MaxInt64, 1).Open // the probe's open outage, on the last page
			}
		}
		return page, nil
	}
}
