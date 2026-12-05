//go:build !router

package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/client"
	"nmb/internal/speedstore"
)

// liveTLS serves the fixture on a loopback TLS listener with the folder's self-signed
// certificate, as serve does, and gives the address and a pool that trusts that certificate.
func liveTLS(t *testing.T, f *fixture) (string, *x509.CertPool) {
	t.Helper()
	cert, err := SelfSigned(f.dir, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := f.srv.HTTPServer()
	go func() { _ = srv.Serve(tls.NewListener(LimitListener(ln), TLSConfig(cert))) }()
	t.Cleanup(func() { _ = srv.Close() })
	pool := x509.NewCertPool()
	pool.AddCert(cert.Leaf)
	return ln.Addr().String(), pool
}

// TestInteropNativeClient: the S-12a client's own body and transport store at the server.
func TestInteropNativeClient(t *testing.T) {
	f := newFixture(t)
	addr, pool := liveTLS(t, f)
	down, ping := int64(93_000_000), int64(12_000)
	rows := []speedstore.Row{
		{ID: 1, TS: 1_799_999_000_000, Trigger: "schedule", Status: "ok", Engine: "rtr", DownBps: &down, PingUs: &ping},
		{ID: 2, TS: 1_799_999_060_000, Trigger: "manual", Status: "ok", Engine: "cloudflare", DownBps: &down},
	}
	b, err := client.Body(client.Head{BoxUID: uid, BoxName: "Laden Süd", CaseID: "C-7", Version: "test", SentAtMs: 1_800_000_000_000}, rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	post := client.NewHTTPS(pool, "test")
	ans, err := post(context.Background(), "https://"+addr+"/api/ingest", key1, "", b)
	if err != nil || ans.Status != 200 {
		t.Fatalf("native upload: %v %d %s", err, ans.Status, ans.Body)
	}
	if !strings.Contains(string(ans.Body), `"speedtests": 2`) {
		t.Fatalf("answer %s", ans.Body)
	}
	ans, _ = post(context.Background(), "https://"+addr+"/api/ingest", key2, "", b)
	if ans.Status != 403 {
		t.Errorf("the same box with another token: %d, want 403", ans.Status)
	}
}

// TestInteropPinnedSelfSigned: a native box with collector.fingerprint set to what
// "nmb-collector fingerprint" prints takes the server's self-signed certificate without any
// root; a wrong pin sends nothing.
func TestInteropPinnedSelfSigned(t *testing.T) {
	f := newFixture(t)
	addr, _ := liveTLS(t, f)
	cert, err := SelfSigned(f.dir, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pin := client.NormalFingerprint(Fingerprint(cert))
	post := client.NewHTTPS(nil, "test")
	ans, err := post(context.Background(), "https://"+addr+"/api/ingest", key1, pin, []byte(body))
	if err != nil || ans.Status != 200 {
		t.Fatalf("pinned upload: %v %d", err, ans.Status)
	}
	wrong := strings.Repeat("0", 64)
	if _, err := post(context.Background(), "https://"+addr+"/api/ingest", key1, wrong, []byte(body)); !errors.Is(err, client.ErrPin) {
		t.Fatalf("wrong pin: %v", err)
	}
	if _, err := post(context.Background(), "https://"+addr+"/api/ingest", key1, "", []byte(body)); err == nil {
		t.Fatal("no pin and no root: the self-signed certificate was taken")
	}
}

// pythonBody is an /api/ingest body as the Python client writes it (json.dumps defaults:
// ", " and ": ", non-ASCII as \u escapes, NaN for a float that is not finite), made-up data.
const pythonBody = `{"protocol": 1, "box_uid": "` + uid + `", "box_name": "Café 😀", ` +
	`"case_id": "", "app_version": "2.9.0", "sent_at": 1800000000000, "isp": {"name": "Example ISP", ` +
	`"account_id": "", "contract_down_mbps": 100.0, "contract_up_mbps": NaN, "connection_type": "dsl"}, ` +
	`"speedtests": [{"id": 41, "ts": 1799999000000, "trigger": "schedule", "status": "ok", "engine": "ookla", ` +
	`"server_id": 1234, "server_name": "Example", "down_bps": 87000000, "up_bps": 9000000, "ping_us": 11000, ` +
	`"jitter_us": 800, "loss_pct": 0.0, "error": null, "setup_source": "recorded"}], ` +
	`"ping_hours": [{"hour": 1799996400000, "target": "192.0.2.53", "label": "Cloudflare", "sent": 3600, ` +
	`"lost": 2, "rtt_min_us": 9000, "rtt_avg_us": 11000, "rtt_max_us": 40000, "jitter_us": 900}], ` +
	`"corrections": [], "share_diagnostics": false, "allow_remote_control": false}`

// TestInteropPythonClientFormat sends the Python client's exact request (its header set,
// HTTP/1.1, Connection: close) over TLS and compares the answer body byte for byte.
func TestInteropPythonClientFormat(t *testing.T) {
	f := newFixture(t)
	addr, pool := liveTLS(t, f)
	status, got := pythonPost(t, addr, pool, key1, pythonBody)
	want := `{"ok": true, "added": {"speedtests": 1, "ping_hours": 1, "events": 0, "diagnostics": 0, "corrected": 0}}`
	if status != 200 || got != want {
		t.Fatalf("Python-format upload: %d %s, want 200 %s", status, got, want)
	}
	status, got = pythonPost(t, addr, pool, "nmbc_wrong", pythonBody+strings.Repeat(" ", 2<<20))
	if status != 401 || got != `{"ok": false, "error": "invalid token"}` {
		t.Fatalf("wrong token with a 2 MiB body: %d %s (the box must read the status, KF-0184)", status, got)
	}
}

func pythonPost(t *testing.T, addr string, pool *x509.CertPool, token, payload string) (int, string) {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	req := "POST /api/ingest HTTP/1.1\r\nAccept-Encoding: identity\r\nContent-Length: " + strconv.Itoa(len(payload)) +
		"\r\nHost: " + addr + "\r\nContent-Type: application/json\r\nAuthorization: Bearer " + token +
		"\r\nUser-Agent: NetworkMeasureBox-collector-client\r\nConnection: close\r\n\r\n" + payload
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestHarnessCollectorUnit is the part of tools/unit-harness.sh for nmb-collector.service: the
// store, the settings and a TLS upload under the unit's sandbox and user.
func TestHarnessCollectorUnit(t *testing.T) {
	TestInteropPythonClientFormat(t)
	TestInteropNativeClient(t)
	TestInteropPinnedSelfSigned(t)
}
