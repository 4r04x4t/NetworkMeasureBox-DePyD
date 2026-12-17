//go:build !router

package nmbcli

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportExtendedFlagsParseAndDispatch(t *testing.T) {
	var got ReportOptions
	var out, errb bytes.Buffer
	tmp := t.TempDir()
	htmlPath := filepath.Join(tmp, "r.html")
	csvDir := filepath.Join(tmp, "csvs")
	rootDeps := Deps{
		Root: true, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, Version: "v1",
		Socket: Socket{
			Report: func(opts ReportOptions, _, _ io.Writer) int {
				got = opts
				return ExitOK
			},
		},
	}
	args := []string{"report", "--window", "30d", "--lang=hu", "--html", htmlPath, "--csv-dir", csvDir, "--json-summary", "--send-email"}
	if code := Main(rootDeps, args); code != ExitOK {
		t.Fatalf("code=%d err=%q", code, errb.String())
	}
	if got.Window != "30d" || got.Lang != "hu" || got.HTMLPath != htmlPath || got.CSVDir != csvDir || !got.JSONSummary || !got.SendEmail {
		t.Fatalf("unexpected opts: %+v", got)
	}

	// Non-root cannot invoke offline/export report flags.
	nonRoot := rootDeps
	nonRoot.Root = false
	errb.Reset()
	if code := Main(nonRoot, []string{"report", "--window", "7d"}); code != ExitFailure || !strings.Contains(errb.String(), "root only") {
		t.Fatalf("non-root expected failure, code=%d err=%q", code, errb.String())
	}

	// --web with extended export flags is refused.
	errb.Reset()
	if code := Main(rootDeps, []string{"report", "--web", "--html", htmlPath}); code != ExitUsage {
		t.Fatalf("--web with export flags expected usage error, got %d", code)
	}

	// Unknown command cannot accept report flags.
	errb.Reset()
	if code := Main(rootDeps, []string{"status", "--window", "7d"}); code != ExitUsage {
		t.Fatalf("status --window expected usage error, got %d", code)
	}

	// apiAllowed includes new operational read endpoints.
	for _, p := range []string{"/api/data-cap", "/api/network/live-qos"} {
		if !apiAllowed(p) {
			t.Errorf("%q missing from apiAllowed", p)
		}
	}
}
