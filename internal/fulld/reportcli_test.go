//go:build !router

package fulld

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/mail"
	"nmb/internal/probe/result"
	"nmb/internal/speedstore"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/web/api/mailweb"
)

func seedOfflineDB(t *testing.T, p Places, clk *tclock.FakeClock, end time.Time) {
	t.Helper()
	runDB := filepath.Join(p.RunRoot, historyFolder)
	persistDB := filepath.Join(p.StateRoot, historyFolder)
	if err := os.MkdirAll(runDB, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(persistDB, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: runDB, PersistDir: persistDB,
		Profile: sqlite.Profiles["low"], Clock: clk, Synced: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	targets := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	h, err := NewHistory(t.Context(), st, clk, targets)
	if err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	ms := end.Add(-30 * time.Minute).UnixMilli()
	h.RTT(0, ms, 12*time.Millisecond)
	h.Sample(result.Result{Target: 0, Outcome: result.Answered, TxWallMs: ms})
	down, up, ping := int64(250_000_000), int64(50_000_000), int64(11_000)
	h.Speed(speedstore.Row{ID: 1, TS: ms, Trigger: "schedule", Engine: "cloudflare", Status: "ok", DownBps: &down, UpBps: &up, PingUs: &ping})
	_, _ = st.AddEvent(t.Context(), store.Event{TS: end.Add(-15 * time.Minute), Severity: "info", Source: "nmbd", Kind: "test_event"})
	h.Close(time.Minute)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func saveTestSMTP(t *testing.T, p Places) {
	t.Helper()
	if err := (mailConf{p}).save(mailweb.Config{
		Host: "smtp.example.test", Port: 587, From: "box@example.test", To: []string{"ops@example.test"}, User: "box",
	}, []byte("pw")); err != nil {
		t.Fatal(err)
	}
}

func verifyOfflineArtifacts(t *testing.T, htmlFile, csvDir string, rawSum []byte, sentTo []string, sentRaw []byte) {
	t.Helper()
	var decoded ReportSummary
	if json.Unmarshal(rawSum, &decoded) != nil || decoded.Source != "offline" || decoded.SpeedTests != 1 || !decoded.EmailSent {
		t.Fatalf("decoded summary %+v raw %s", decoded, string(rawSum))
	}
	htmlBytes, err := os.ReadFile(htmlFile) // #nosec G304 -- temp test file
	if err != nil || !strings.Contains(string(htmlBytes), "<html") {
		t.Fatalf("html read: %v %d bytes", err, len(htmlBytes))
	}
	for _, kind := range csvKinds() {
		b, err := os.ReadFile(filepath.Join(csvDir, kind+".csv")) // #nosec G304 -- temp test file
		if err != nil || len(b) == 0 {
			t.Errorf("csv %s missing or empty: %v", kind, err)
		}
	}
	if len(sentTo) != 1 || !bytes.Contains(sentRaw, []byte("text/html")) || !bytes.Contains(sentRaw, []byte("text/csv")) {
		t.Fatalf("email to=%v rawLen=%d", sentTo, len(sentRaw))
	}
}

func TestOfflineReportExportsAndEmail(t *testing.T) {
	p := boxPlaces(t)
	p.RunRoot = t.TempDir()
	end := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	clk := tclock.New(end.Add(-30*time.Minute), nil)
	seedOfflineDB(t, p, clk, end)
	clk.Advance(30 * time.Minute)
	saveTestSMTP(t, p)

	st, err := sqlite.Open(sqlite.Options{Dir: filepath.Join(p.RunRoot, historyFolder),
		PersistDir: filepath.Join(p.StateRoot, historyFolder), Mode: sqlite.ModeReadonly,
		Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	tmp := t.TempDir()
	htmlFile, csvDir := filepath.Join(tmp, "dossier.html"), filepath.Join(tmp, "csv")
	var sentRaw []byte
	var sentTo []string
	var stdout bytes.Buffer
	sum, err := runOfflineWithStore(t.Context(), st, p, ReportOptions{
		Window: "7d", Lang: "en", HTMLPath: htmlFile, CSVDir: csvDir, JSONSummary: true, SendEmail: true,
	}, clk.Wall(), func(_ context.Context, _ mail.Server, _ string, to []string, raw []byte) error {
		sentTo, sentRaw = to, raw
		return nil
	}, &stdout)
	if err != nil {
		t.Fatal(err)
	}
	if code := writeJSONLine(&stdout, sum); code != 0 {
		t.Fatalf("writeJSONLine failed: %d", code)
	}
	verifyOfflineArtifacts(t, htmlFile, csvDir, stdout.Bytes(), sentTo, sentRaw)
}

func TestReportSystemValidationAndFallback(t *testing.T) {
	p := boxPlaces(t)
	p.RunRoot = t.TempDir()
	var out, errb bytes.Buffer
	if code := ReportSystem(p, ReportOptions{Window: "bad"}, nil, &out, &errb); code != 2 {
		t.Fatalf("invalid window code %d %q", code, errb.String())
	}
	errb.Reset()
	if code := ReportSystem(p, ReportOptions{Window: "7d", Lang: "xx"}, nil, &out, &errb); code != 2 {
		t.Fatalf("invalid lang code %d %q", code, errb.String())
	}
	if code := ReportSystem(p, ReportOptions{Window: "365d", Lang: "en"}, nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "cannot open database") {
		t.Fatalf("missing db code=%d err=%q", code, errb.String())
	}

	// Dial failure falls back to offline for --csv-dir alone (never short-circuits on live error).
	errb.Reset()
	dialFail := func(context.Context, string, any, any) error { return errors.New("connection refused") }
	if code := ReportSystem(p, ReportOptions{Window: "7d", Lang: "en", CSVDir: t.TempDir()}, dialFail, &out, &errb); code != 1 || !strings.Contains(errb.String(), "cannot open database") {
		t.Fatalf("csv-dir dial fallback err=%q code=%d", errb.String(), code)
	}

	// Live IPC error is reported directly instead of attempting offline DB open.
	errb.Reset()
	ipcFail := func(context.Context, string, any, any) error {
		return ipc.NewError(ipc.CodeUnavailable, "smtp_not_configured")
	}
	if code := ReportSystem(p, ReportOptions{Window: "7d", Lang: "en", SendEmail: true}, ipcFail, &out, &errb); code != 1 || !strings.Contains(errb.String(), "smtp_not_configured") {
		t.Fatalf("live ipc error expected, got err=%q code=%d", errb.String(), code)
	}
}
