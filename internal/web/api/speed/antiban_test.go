//go:build !router

package speed_test

import (
	"net/http"
	"strings"
	"testing"

	"nmb/internal/speed/runner"
)

// HEAL slice 2: the card lists each paused engine with its end and time left; a clear of one
// ends only that pause, "all" ends every one; each clear is audited with the engines cleared.
func TestAntiBanListAndClear(t *testing.T) {
	b := newBed(t)
	b.run.setPaused(runner.EnginePause{Engine: "librespeed", UntilMs: 1, Reason: "server_refused", LeftMs: 600_000},
		runner.EnginePause{Engine: "iperf3", UntilMs: 2, Reason: "server_refused", LeftMs: 60_000})
	a := b.do("GET", "/api/speed/anti-ban", "")
	if a.status != 200 || !strings.Contains(string(a.body), `"left_ms":600000`) || !strings.Contains(string(a.body), `"now_ms"`) {
		t.Fatalf("get: %d %s", a.status, a.body)
	}
	a = b.do("POST", "/api/speed/anti-ban/clear", `{"engine":"iperf3"}`)
	if a.status != 200 || !strings.Contains(string(a.body), `"cleared":["iperf3"]`) || len(b.run.Paused()) != 1 {
		t.Fatalf("clear one: %d %s", a.status, a.body)
	}
	a = b.do("POST", "/api/speed/anti-ban/clear", `{"engine":"all"}`)
	if a.status != 200 || len(b.run.Paused()) != 0 {
		t.Fatalf("clear all: %d %s", a.status, a.body)
	}
	if strings.Join(b.audits, " ") != "web_speed_pause_clear:iperf3 web_speed_pause_clear:librespeed" {
		t.Fatalf("audits %q", b.audits)
	}
}

// Refusals: an engine not of the set, a bad or missing name, an unknown member, no CSRF token
// and no session clear nothing and audit nothing.
func TestAntiBanClearRefusals(t *testing.T) {
	for _, c := range []struct{ name, body, code string }{
		{"not in set", `{"engine":"ookla"}`, "not_allowed"},
		{"bad chars", `{"engine":"Lib/x"}`, "pattern"},
		{"missing", `{}`, "missing_field"},
		{"too long", `{"engine":"` + strings.Repeat("a", 33) + `"}`, "length"},
		{"unknown member", `{"engine":"all","server":1}`, "unknown_field"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBed(t)
			b.run.setPaused(runner.EnginePause{Engine: "librespeed", UntilMs: 1})
			if a := b.do("POST", "/api/speed/anti-ban/clear", c.body); a.status != 400 || a.code(t) != c.code {
				t.Fatalf("%d %s, want 400 %s", a.status, a.body, c.code)
			}
			if len(b.run.Paused()) != 1 || len(b.audits) != 0 {
				t.Fatalf("cleared or audited on a refusal: %v", b.audits)
			}
		})
	}
	b := newBed(t)
	b.run.setPaused(runner.EnginePause{Engine: "librespeed", UntilMs: 1})
	b.csrf = "wrong"
	if a := b.do("POST", "/api/speed/anti-ban/clear", `{"engine":"all"}`); a.status != http.StatusForbidden {
		t.Fatalf("no csrf: %d %s", a.status, a.body)
	}
	b.cookie = "nope"
	if a := b.do("GET", "/api/speed/anti-ban", ""); a.status != http.StatusUnauthorized {
		t.Fatalf("no session: %d %s", a.status, a.body)
	}
	if len(b.run.Paused()) != 1 || len(b.audits) != 0 {
		t.Fatal("cleared without csrf")
	}
}
