//go:build !router

package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/collector/logstore"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/redact"
)

// T-COL-70..75 at the route (brief S-13 7.1 to 7.3): every refusal of 7.1, the answers with
// acked, the log lines stored scrubbed by day, and nothing of a line in the server's log.

const chainA = "00112233445566778899aabbccddeeff"

// withLogs gives the fixture's server a logs folder and the shape scrub, as serve does.
func withLogs(t *testing.T, f *fixture) {
	t.Helper()
	logs, err := logstore.Open(f.dir, logstore.DefaultCaps())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	sc, err := redact.BuildScrubber(redact.ProfileLog, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.srv = New(Options{Clock: f.clk, Settings: f.hold, Store: f.store, Log: testLog(t), Logs: logs,
		LogCaps: logstore.DefaultCaps(), Scrub: sc.Scrub})
}

func logsJSON(t *testing.T, m map[string]any) string {
	t.Helper()
	base := map[string]any{"protocol": 1, "box_uid": uid, "share_diagnostics": true, "kind": "log", "first_seq": 1,
		"lines": []string{`{"level":"info","comp":"probe","event":"x"}`}}
	for k, v := range m {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	b, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) logsPost(token, payload string) (int, string) {
	w := f.do(http.MethodPost, wire.PathLogs, token, payload, nil, "198.51.100.7:40000")
	return w.Code, w.Body.String()
}

// sealed are the records 1..n of one chain.
func sealed(t *testing.T, n int, note string) []string {
	t.Helper()
	prev, out := wire.ZeroHash, []string{}
	for seq := 1; seq <= n; seq++ {
		line := `{"seq":` + strconv.Itoa(seq) + `,"ts":1800000000000,"action":"check","values":{"result":"` + note +
			`"},"prev":"` + prev + `","hash":""}`
		s, _ := wire.SealAudit([]byte(line))
		var m struct{ Hash string }
		_ = json.Unmarshal(s, &m)
		prev = m.Hash
		out = append(out, string(s))
	}
	return out
}

func TestLogsRouteRefusals(t *testing.T) {
	f := newFixture(t)
	withLogs(t, f)
	ok := logsJSON(t, nil)
	cases := []struct {
		name, token, body string
		status            int
		text              string
	}{
		{"no token", "", ok, 401, "invalid token"},
		{"not shared", key1, logsJSON(t, map[string]any{"share_diagnostics": false}), 400, "not shared"},
		{"invalid line", key1, logsJSON(t, map[string]any{"lines": []string{"[]"}}), 400, "invalid line"},
		{"hostile uid", key1, logsJSON(t, map[string]any{"box_uid": "nmb-/../../etc"}), 400, "invalid box_uid"},
		{"too large", key1, `{"lines":"` + strings.Repeat("a", wire.MaxLogsBody) + `"}`, 413, "body too large"},
		{"taken", key1, ok, 200, ""},
		{"other token", key2, ok, 403, "this box uploads with another token"},
	}
	for _, c := range cases {
		code, body := f.logsPost(c.token, c.body)
		if code != c.status || c.text != "" && body != string(wire.AppendRefusal(nil, refusalByText(c.text))) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	if w := f.do(http.MethodGet, wire.PathLogs, key1, "", nil, "198.51.100.7:40000"); w.Code != 405 && w.Code != 400 {
		t.Errorf("GET: %d", w.Code)
	}
	if w := f.do(http.MethodPost, wire.PathLogs+"/", key1, ok, nil, "198.51.100.7:40000"); w.Code != 404 {
		t.Errorf("a trailing slash: %d", w.Code)
	}
}

func refusalByText(text string) wire.Refusal {
	for r := wire.RefNone + 1; r < wire.RefInternal; r++ {
		if r.Text() == text {
			return r
		}
	}
	return wire.RefInternal
}

// T-COL-74: log lines land in logs/<uid>/<day>.jsonl, scrubbed; the answer acks the sender's
// counter; nothing of a line reaches the server's log.
func TestLogsStoredScrubbed(t *testing.T) {
	f := newFixture(t)
	var out bytes.Buffer
	withLogs(t, f)
	f.srv.o.Log = logTo(t, &out)
	secret := "owner@example.com"
	code, body := f.logsPost(key1, logsJSON(t, map[string]any{"first_seq": 41, "dropped": 2,
		"lines": []string{`{"level":"warn","comp":"web","msg":"mail ` + secret + `"}`, `{"level":"info"}`}}))
	if code != 200 || body != `{"ok": true, "acked": 42, "stored": 2}` {
		t.Fatalf("%d %s", code, body)
	}
	day := f.clk.Wall().UTC().Format("20060102")
	got, err := os.ReadFile(filepath.Join(f.dir, logstore.Folder, uid, day+".jsonl")) // #nosec G304 -- a file the test made in its own temporary folder
	if err != nil || bytes.Contains(got, []byte(secret)) || !bytes.Contains(got, []byte("REDACTED")) || bytes.Count(got, []byte("\n")) != 2 {
		t.Fatalf("%q %v", got, err)
	}
	if bytes.Contains(out.Bytes(), []byte("example.com")) || bytes.Contains(out.Bytes(), []byte("msg\":\"mail")) {
		t.Fatalf("a line reached the server's log: %s", out.Bytes())
	}
}

// T-COL-71, -72, -73: audit answers with acked; a gap, a conflict and the chain limit.
func TestAuditRoute(t *testing.T) {
	f := newFixture(t)
	withLogs(t, f)
	recs := sealed(t, 4, "ok")
	audit := func(chain string, first int, lines []string) (int, string) {
		return f.logsPost(key1, logsJSON(t, map[string]any{"kind": "audit", "chain": chain, "first_seq": first, "lines": lines}))
	}
	if code, body := audit(chainA, 1, recs[:2]); code != 200 || body != `{"ok": true, "acked": 2, "stored": 2}` {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := audit(chainA, 4, recs[3:]); code != 400 || body != `{"ok": false, "error": "sequence gap", "acked": 2}` {
		t.Fatalf("gap: %d %s", code, body)
	}
	if code, body := audit(chainA, 1, sealed(t, 1, "forged")); code != 409 || body != `{"ok": false, "error": "audit conflict", "acked": 2}` {
		t.Fatalf("conflict: %d %s", code, body)
	}
	for i := 1; i < 8; i++ {
		audit(strings.Repeat(strconv.Itoa(i), 32), 1, recs[:1])
	}
	if code, body := audit(strings.Repeat("9", 32), 1, recs[:1]); code != 507 || body != `{"ok": false, "error": "audit chain limit"}` {
		t.Fatalf("chain limit: %d %s", code, body)
	}
}

func logTo(t *testing.T, w *bytes.Buffer) *obslog.Logger {
	t.Helper()
	lg, err := svclog.Open(obslog.CompCollectorSrv(), svclog.Options{Out: w})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lg.Close)
	return lg.Logger()
}
