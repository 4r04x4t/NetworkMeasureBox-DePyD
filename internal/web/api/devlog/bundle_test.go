//go:build !router

package devlog_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/devlog"
	"nmb/internal/web/server"
)

func TestDevLogPurgeAndExports(t *testing.T) {
	b := newBedWith(t, area.MDParts{
		Scrub: func(s string) string { return strings.ReplaceAll(s, "SECRET_TOKEN", "[REDACTED]") },
	})
	bNoScrub := newBed(t)
	bNoScrub.signIn()
	if w := bNoScrub.do("GET", "/api/dev/diagnostics.tar.gz", "", false); errCode(w) != server.CodeUnavailable {
		t.Fatalf("expected unavailable without scrubber, got %d %s", w.Code, w.Body)
	}

	b.signIn()
	if w := b.do("GET", "/api/dev/logs/download?format=jsonl", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"event":"message"`) {
		t.Fatalf("logs download jsonl: %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", "/api/dev/logs/raw?component=nmbd", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "nmbd line") {
		t.Fatalf("logs raw: %d %s", w.Code, w.Body)
	}

	if w := b.do("POST", "/api/dev/logs/purge", `{"confirm":"YES"}`, true); w.Code < 400 {
		t.Fatalf("accepted wrong confirm: %d", w.Code)
	}
	if w := b.do("POST", "/api/dev/logs/purge", `{"confirm":"PURGE","component":"nmbd"}`, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("expected unavailable for source without purge: %d %s", w.Code, w.Body)
	}
}

func TestDevLogPurgeWithSource(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)
	b := &bed{t: t, clk: clk, srv: websrv.General(t, clk, password, hashRounds)}
	purged := false
	a, err := area.New(area.Deps{
		Sources: []area.Source{{
			Name: "nmbd",
			Tail: func(context.Context, string, string, int) (obslog.Page, error) {
				return obslog.Page{}, nil
			},
			Purge: func(context.Context) ([]obslog.Cleared, error) {
				purged = true
				return []obslog.Cleared{{Item: obslog.ItemRing, Count: 5, Bytes: 512}}, nil
			},
		}, {Name: "bot"}},
		MaxMinutes: func() int { return 30 },
		Now:        clk.Wall,
		Audit:      func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	b.signIn()
	w := b.do("POST", "/api/dev/logs/purge", `{"confirm":"PURGE"}`, true)
	if w.Code != 200 || !purged || !strings.Contains(w.Body.String(), `"nmbd"`) || !strings.Contains(w.Body.String(), `"bot"`) {
		t.Fatalf("purge all: %d purged=%v body=%s", w.Code, purged, w.Body)
	}
	if len(b.audits) != 1 || b.audits[0] != "web_logs_purged:nmbd" {
		t.Fatalf("audits: %v", b.audits)
	}
}

func TestDiagnosticsTarGzBundle(t *testing.T) {
	b := newBedWith(t, area.MDParts{
		Links:   func(context.Context) []string { return []string{"eth0 up SECRET_TOKEN"} },
		Scrub:   func(s string) string { return strings.ReplaceAll(s, "SECRET_TOKEN", "[MASKED]") },
		Crashes: func(context.Context) []string { return nil },
	})
	b.signIn()
	w := b.do("GET", "/api/dev/diagnostics.tar.gz", "", false)
	if w.Code != 200 || w.Header().Get("Content-Type") != server.DocGzip {
		t.Fatalf("bundle response: code=%d %v", w.Code, w.Header())
	}
	gr, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gr.Close() }()
	tr := tar.NewReader(gr)
	got := map[string]string{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		got[hdr.Name] = string(data)
		if strings.Contains(string(data), "SECRET_TOKEN") {
			t.Fatalf("secret leaked in %s", hdr.Name)
		}
	}
	for _, want := range []string{"nmb-diagnostics/diagnostics.md", "nmb-diagnostics/diagnostics.json",
		"nmb-diagnostics/logs.jsonl", "nmb-diagnostics/services.json", "nmb-diagnostics/settings.json"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing archive entry %s; have %v", want, got)
		}
	}
	if !strings.Contains(got["nmb-diagnostics/diagnostics.md"], "[MASKED]") {
		t.Fatalf("scrubber did not mask MD: %s", got["nmb-diagnostics/diagnostics.md"])
	}
}
