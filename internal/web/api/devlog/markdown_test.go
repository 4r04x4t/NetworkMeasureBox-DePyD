//go:build !router

package devlog_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"nmb/internal/redact"
	area "nmb/internal/web/api/devlog"
)

// fakeToken is a GitHub token shape made at run time (no key in the sources).
var fakeToken = "ghp_" + strings.Repeat("a1", 18)

func llmScrub(t *testing.T) func(string) string {
	sc, err := redact.BuildScrubber(redact.ProfileLLM, nil)
	if err != nil {
		t.Fatal(err)
	}
	return func(s string) string { return string(sc.Scrub(nil, []byte(s))) }
}

func mdOf(t *testing.T, b *bed) string {
	t.Helper()
	w := b.do("GET", "/api/dev/diagnostics.md", "", false)
	var v struct{ Name, Text string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Name != "nmb-diagnostics.md" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v.Text
}

// MISC-C1: the Markdown file has every section, owner only, and passes the scrubber whole: a
// MAC address, a token and a public address from any part never reach it.
func TestDiagnosticsMarkdown(t *testing.T) {
	b := newBedWith(t, area.MDParts{Scrub: llmScrub(t),
		Links: func(context.Context) []string {
			return []string{"eth9: up, MTU 1500, 192.168.1.20/24 02:11:22:33:44:55"}
		},
		Routes: func(context.Context) []string { return []string{"IPv4 default: link eth9, metric 0"} },
		Results: func(context.Context) []string {
			return []string{"2026-12-03T08:00:00Z iperf3 scheduled ok, error: token=" + fakeToken}
		},
		Crashes: func(context.Context) []string { return []string{"nmbd: panic: runtime error"} }})
	if w := b.do("GET", "/api/dev/diagnostics.md", "", false); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Fatalf("without a session: %d", w.Code)
	}
	b.signIn()
	text := mdOf(t, b)
	for _, want := range []string{"# NetworkMeasureBox diagnostics", "## Box", "- version: x", "## Services", "- bot: running",
		"## Links", "eth9: up", "## Default routes", "IPv4 default", "## Newest results", "iperf3 scheduled ok",
		"## Newest warnings and errors", "nmbd line warn", "## Crashes", "panic: runtime error", "Not answering: bot"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	for _, leak := range []string{"02:11:22:33:44:55", fakeToken} {
		if strings.Contains(text, leak) {
			t.Errorf("%q not masked", leak)
		}
	}
}

// MISC-C2: without a scrubber nothing is served (fail closed); missing parts say so.
func TestDiagnosticsMarkdownFailClosed(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("GET", "/api/dev/diagnostics.md", "", false); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no scrubber: %d %s", w.Code, w.Body)
	}
	b = newBedWith(t, area.MDParts{Scrub: func(s string) string { return s }})
	b.signIn()
	if text := mdOf(t, b); !strings.Contains(text, "## Links\n\n- (not available)") {
		t.Fatalf("%s", text)
	}
}

// MISC-C3: the file is bounded: many lines per section are cut, and Cut ends at a line end.
func TestDiagnosticsMarkdownBounded(t *testing.T) {
	many := make([]string, 5000)
	for i := range many {
		many[i] = strings.Repeat("x", 200)
	}
	b := newBedWith(t, area.MDParts{Scrub: func(s string) string { return s }, Links: func(context.Context) []string { return many }})
	b.signIn()
	if text := mdOf(t, b); len(text) > area.MaxMarkdown || !strings.Contains(text, "- … 4900 more") {
		t.Fatalf("%d bytes", len(text))
	}
	cut := area.Cut(strings.Repeat("line\n", 100), 64)
	if len(cut) > 64 || !strings.HasSuffix(cut, "(cut at the size limit)\n") || strings.Contains(cut, "lin\n") {
		t.Fatalf("%q", cut)
	}
}
