//go:build !router

package devlog

import (
	"context"
	"errors"
	"strings"

	"nmb/internal/web/server"
)

// The AI summary route (package LLMB; Python's /api/diagnostics/llm): GET /api/dev/llm.md gives
// {name, text}; ?fresh=1 also runs the active probes (MTR, path MTU, STUN, DNS), which only the
// owner's request starts. The text is made and scrubbed by the summary's builder (fail closed).

// Route id and file name of the AI summary.
const (
	RouteLLM = "dev.llm.md"
	LLMName  = "nmb-llm-summary.md"
)

// ErrLLMBusy is the builder's answer while another summary is being made.
var ErrLLMBusy = errors.New("a summary is being made")

func (a *Area) serveLLM(r *server.Request) server.Answer {
	if a.d.LLM == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "no summary on this box"}}
	}
	text, err := a.d.LLM(r.Ctx, r.Query.Str("fresh") == "1")
	switch {
	case errors.Is(err, ErrLLMBusy):
		return server.Answer{Err: &server.Error{Code: server.CodeOverloaded, Detail: "a summary is being made"}}
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the summary could not be made"}}
	}
	return server.Answer{Body: map[string]string{"name": LLMName, "text": text}}
}

// Warnings are the services' newest warning and error lines as text (the AI summary's 14.1).
func (a *Area) Warnings(ctx context.Context) []string {
	lines, _ := a.gather(ctx, "", "warn", "", diagLines)
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		// the time is left out: the summary counts the same warning across times
		_, rest, _ := strings.Cut(lineText(l), " ")
		out = append(out, rest)
	}
	return out
}
