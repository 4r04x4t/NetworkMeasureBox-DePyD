//go:build !router

package server

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/client"
	"nmb/internal/collector/logstore"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/remote"
)

// T-CLI-30 with T-COL-70..72 (brief S-13 7.1; S-12d): the box's remote sink with the collector
// target against this server over verified TLS, in one test each: records confirmed by acked,
// log lines stored, a forged-first stream ending in remote_lost, and a Python collector's 404
// giving collector_no_logs with nothing confirmed.

func interopSink(t *testing.T, f *fixture, endpoint string, roots *tls.Config, chain string) *remote.Sink {
	t.Helper()
	post := client.NewHTTPS(roots.RootCAs, "test")
	s := client.Settings{Enabled: true, URL: endpoint, Token: key1, ShareDiagnostics: true}
	sink := remote.New(remote.Options{Clock: f.clk, Target: remote.Target{Kind: remote.KindCollector}, Level: obslog.LevelInfo,
		Collector: &remote.CollectorLink{Post: client.LogsPoster(post, s), BoxUID: uid, Chain: func() string { return chain }}})
	t.Cleanup(sink.Close)
	return sink
}

func wait(t *testing.T, sink *remote.Sink, seq int64, d time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	_, err := sink.WaitDelivered(ctx, seq)
	return err
}

func TestInteropLogSinkAudit(t *testing.T) {
	f := newFixture(t)
	withLogs(t, f)
	addr, pool := liveTLS(t, f)
	sink := interopSink(t, f, "https://"+addr, &tls.Config{RootCAs: pool}, chainA)
	for i, rec := range sealed(t, 3, "ok") {
		if err := sink.AuditEnqueue(int64(i+1), []byte(rec), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := wait(t, sink, 3, 20*time.Second); err != nil {
		t.Fatalf("not confirmed: %v", err)
	}
	if n, _ := f.store.AuditChains(uid); len(n) != 1 || n[0].LastSeq != 3 {
		t.Fatalf("stored %+v", n)
	}
	sink.Offer(obslog.RemoteLine{Line: []byte(`{"level":"warn","comp":"probe","event":"interop"}` + "\n"), Level: obslog.LevelWarn})
	file := filepath.Join(f.dir, logstore.Folder, uid, f.clk.Wall().UTC().Format("20060102")+".jsonl")
	deadline := time.Now().Add(20 * time.Second)
	for {
		if b, _ := os.ReadFile(file); strings.Contains(string(b), `"event":"interop"`) { // #nosec G304 -- a file the test made in its own temporary folder
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the log line was not stored")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// T-COL-72 with T-CLI-30: forged records posted first with the box's token; the real box's
// upload gets 409, its records stay unconfirmed and the sink says remote_lost.
func TestInteropForgedFirstRemoteLost(t *testing.T) {
	f := newFixture(t)
	withLogs(t, f)
	if code, _ := f.logsPost(key1, logsJSON(t, map[string]any{"kind": "audit", "chain": chainA, "first_seq": 1,
		"lines": sealed(t, 2, "forged")})); code != 200 {
		t.Fatal(code)
	}
	addr, pool := liveTLS(t, f)
	sink := interopSink(t, f, "https://"+addr, &tls.Config{RootCAs: pool}, chainA)
	if err := sink.AuditEnqueue(1, []byte(sealed(t, 1, "ok")[0]), false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for !sink.AuditFacts().Lost {
		if time.Now().After(deadline) {
			t.Fatal("remote_lost not reached")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := wait(t, sink, 1, 300*time.Millisecond); err == nil {
		t.Fatal("a conflicting record was confirmed")
	}
}

// A Python collector answers 404 as text: collector_no_logs, no record confirmed, so P-05
// refuses maintenance mode with maint_remote_unreachable.
func TestInteropPythonCollector404(t *testing.T) {
	f := newFixture(t)
	py := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	t.Cleanup(py.Close)
	pool := py.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	sink := interopSink(t, f, py.URL, &tls.Config{RootCAs: pool}, chainA)
	if err := sink.AuditEnqueue(1, []byte(sealed(t, 1, "ok")[0]), false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for sink.Details().(map[string]any)["state"] != remote.StateCollectorNoLogs {
		if time.Now().After(deadline) {
			t.Fatal("collector_no_logs not reached")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := wait(t, sink, 1, 300*time.Millisecond); err == nil {
		t.Fatal("confirmed without an acknowledgement")
	}
	sink.Offer(obslog.RemoteLine{Line: []byte(`{"level":"info"}` + "\n"), Level: obslog.LevelInfo})
	if d := sink.Details().(map[string]any)["log"].(map[string]any); d["queued"] != 0 {
		t.Fatalf("a log line was queued for a collector without the route: %v", d)
	}
}
