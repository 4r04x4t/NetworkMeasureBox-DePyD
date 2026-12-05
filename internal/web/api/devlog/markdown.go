//go:build !router

package devlog

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nmb/internal/web/server"
)

// The diagnostics as one Markdown file (package MISCGAPS c; Python's /api/diagnostics/llm and
// the diagnostic bundle): the box's facts and versions, the services, the log levels, the links
// (names, state and addresses; never a MAC address), the default routes, the newest results,
// the newest warnings and errors and the crash heads, for a person or an AI helper to read.
// The whole text passes Deps.Scrub (the redact package's LLM profile) after it is put together,
// and it is cut to MaxMarkdown bytes at a line end. Owner only.

// Bounds of the file.
const (
	MaxMarkdown  = 256 << 10
	sectionLines = 100
	cutMark      = "\n… (cut at the size limit)\n"
	RouteDiagMD  = "dev.diagnostics.md"
	mdName       = "nmb-diagnostics.md"
)

// MDParts are the Markdown's own parts; each may be nil (its section says "not available").
type MDParts struct {
	Links   func(ctx context.Context) []string
	Routes  func(ctx context.Context) []string
	Results func(ctx context.Context) []string
	Crashes func(ctx context.Context) []string
	// Scrub masks the whole text; without it the route answers unavailable (fail closed).
	Scrub func(string) string
}

// md is a Markdown document under construction.
type md struct{ b strings.Builder }

func (m *md) head(title string) { m.b.WriteString("\n## " + title + "\n\n") }

// list writes at most sectionLines items as a list; none says so.
func (m *md) list(items []string) {
	if len(items) == 0 {
		m.b.WriteString("- (none)\n")
		return
	}
	for i, it := range items {
		if i == sectionLines {
			fmt.Fprintf(&m.b, "- … %d more\n", len(items)-sectionLines)
			return
		}
		m.b.WriteString("- " + oneLine(it) + "\n")
	}
}

// oneLine keeps an item on its line (no Markdown structure from the data).
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// part is a section from an optional source.
func (m *md) part(ctx context.Context, title string, f func(context.Context) []string) {
	m.head(title)
	if f == nil {
		m.b.WriteString("- (not available)\n")
		return
	}
	m.list(f(ctx))
}

// kv is a map as sorted "key: value" items.
func kv[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, fmt.Sprintf("%s: %v", k, v))
	}
	slices.Sort(out)
	return out
}

// lineText is one log record as "time service level event message".
func lineText(l Line) string {
	var r struct {
		Time  string `json:"time"`
		Level string `json:"level"`
		Event string `json:"event"`
		Msg   string `json:"msg"`
	}
	if json.Unmarshal(l.Record, &r) != nil {
		return l.Service + " (unreadable line)"
	}
	return strings.Join([]string{r.Time, l.Service, r.Level, r.Event, r.Msg}, " ")
}

// markdown puts the document together.
func (a *Area) markdown(ctx context.Context) string {
	var m md
	m.b.WriteString("# NetworkMeasureBox diagnostics\n\nGenerated " + a.d.Now().UTC().Format(time.RFC3339) +
		". Secrets, MAC addresses and personal values are masked.\n")
	m.head("Box")
	if a.d.Facts != nil {
		m.list(kv(a.d.Facts(ctx)))
	}
	m.head("Services")
	if a.d.Services != nil {
		if s, ok := a.d.Services(ctx).(map[string]string); ok {
			m.list(kv(s))
		}
	}
	m.head("Log levels")
	var lv []string
	for _, l := range a.levels(ctx) {
		lv = append(lv, fmt.Sprintf("%s: %s (available %v)", l.Name, l.Level, l.Available))
	}
	m.list(lv)
	m.part(ctx, "Links", a.d.MD.Links)
	m.part(ctx, "Default routes", a.d.MD.Routes)
	m.part(ctx, "Newest results", a.d.MD.Results)
	lines, missing := a.gather(ctx, "", "warn", "", diagLines)
	var warn []string
	for _, l := range lines {
		warn = append(warn, lineText(l))
	}
	m.head("Newest warnings and errors")
	m.list(warn)
	if len(missing) > 0 {
		m.b.WriteString("\nNot answering: " + strings.Join(missing, ", ") + "\n")
	}
	m.part(ctx, "Crashes (first lines)", a.d.MD.Crashes)
	return m.b.String()
}

// Cut is text at most max bytes, cut at a line end with a mark.
func Cut(text string, max int) string {
	if len(text) <= max {
		return text
	}
	keep := text[:max-len(cutMark)]
	if i := strings.LastIndexByte(keep, '\n'); i >= 0 {
		keep = keep[:i]
	}
	return keep + cutMark
}

// MarkdownName is the diagnostics file's name.
const MarkdownName = mdName

// Markdown is the scrubbed, cut diagnostics text the route serves (also the bot's /diag); false
// without a scrubber (fail closed: nothing unmasked leaves).
func (a *Area) Markdown(ctx context.Context) (string, bool) {
	if a.d.MD.Scrub == nil {
		return "", false
	}
	return Cut(a.d.MD.Scrub(a.markdown(ctx)), MaxMarkdown), true
}

func (a *Area) serveDiagMD(r *server.Request) server.Answer {
	text, ok := a.Markdown(r.Ctx)
	if !ok {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "no scrubber"}}
	}
	return server.Answer{Body: map[string]string{"name": mdName, "text": text}}
}
