//go:build !router

package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/settings"
	"nmb/internal/collector/wire"
)

func TestIngestStoredAnswerIsPythonBytes(t *testing.T) {
	f := newFixture(t)
	w := f.post(key1, body)
	want := `{"ok": true, "added": {"speedtests": 1, "ping_hours": 0, "events": 0, "diagnostics": 0, "corrected": 0}}`
	if w.Code != 200 || w.Body.String() != want {
		t.Fatalf("answer %d %s, want 200 %s", w.Code, w.Body, want)
	}
	if w.Header().Get("Connection") != "close" || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("headers %v", w.Header())
	}
}

// TestRefusals: every refusal of the box routes has its fixed status and text, and nothing of
// the request is in the answer.
func TestRefusals(t *testing.T) {
	big := strings.Repeat(" ", wire.MaxIngestBody+1)
	cases := []struct {
		name, method, target, token, payload string
		hdr                                  map[string]string
		status                               int
		text                                 string
	}{
		{"no token", "POST", "/api/ingest", "", body, nil, 401, "invalid token"},
		{"wrong token", "POST", "/api/ingest", "nmbc_wrong", body, nil, 401, "invalid token"},
		{"basic auth", "POST", "/api/ingest", "", body, map[string]string{"Authorization": "Basic " + key1}, 401, "invalid token"},
		{"method", "GET", "/api/ingest", key1, "", nil, 405, "method not allowed"},
		{"gzip", "POST", "/api/ingest", key1, body, map[string]string{"Content-Encoding": "gzip"}, 415, "unsupported encoding"},
		{"empty", "POST", "/api/ingest", key1, "", nil, 400, "empty body"},
		{"too large", "POST", "/api/ingest", key1, big, nil, 413, "body too large"},
		{"poll too large", "POST", "/api/poll", key1, strings.Repeat(" ", wire.MaxPollBody+1), nil, 413, "body too large"},
		{"not json", "POST", "/api/ingest", key1, "{nope", nil, 400, "invalid json"},
		{"bad uid", "POST", "/api/ingest", key1, `{"box_uid": "../../etc"}`, nil, 400, "invalid box_uid"},
		{"protocol 2", "POST", "/api/ingest", key1, `{"protocol": 2, "box_uid": "` + uid + `"}`, nil, 400, "unsupported protocol"},
	}
	for _, c := range cases {
		f := newFixture(t)
		w := f.do(c.method, c.target, c.token, c.payload, c.hdr, "198.51.100.7:1")
		want := `{"ok": false, "error": "` + c.text + `"}`
		if w.Code != c.status || w.Body.String() != want {
			t.Errorf("%s: %d %s, want %d %s", c.name, w.Code, w.Body, c.status, want)
		}
	}
}

func TestExactPathsOnly(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"//api/ingest", "/api/ingest/", "/api/ingest?x=1", "/api/../api/ingest", "/api/%69ngest", "/API/ingest"} {
		if w := f.do("POST", p, key1, body, nil, "198.51.100.7:1"); w.Code != 404 {
			t.Errorf("%s: %d, want 404", p, w.Code)
		}
	}
}

func TestTransferEncodingRefusedUnread(t *testing.T) {
	f := newFixture(t)
	r := httptest.NewRequest("POST", "/api/ingest", strings.NewReader(body))
	r.TransferEncoding = []string{"chunked"}
	r.ContentLength = -1
	r.Header.Set("Authorization", "Bearer "+key1)
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "transfer encoding not supported") {
		t.Fatalf("chunked: %d %s", w.Code, w.Body)
	}
}

func TestOtherTokenRefused(t *testing.T) {
	f := newFixture(t)
	f.post(key1, body)
	if w := f.post(key2, body); w.Code != 403 || !strings.Contains(w.Body.String(), "another token") {
		t.Fatalf("other token: %d %s", w.Code, w.Body)
	}
}

func TestRevokedTokenRefusedAfterReload(t *testing.T) {
	f := newFixture(t)
	if w := f.post(key1, body); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if err := settings.Update(f.dir, func(s *settings.Snapshot) (*settings.Snapshot, error) { return s.WithRevoked("box1") }); err != nil {
		t.Fatal(err)
	}
	f.clk.Advance(settings.CheckEvery)
	if w := f.post(key1, body); w.Code != 401 {
		t.Fatalf("revoked token: %d, want 401", w.Code)
	}
}

func TestLockoutAfterFailedTokens(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < lockoutAfter; i++ {
		f.do("POST", "/api/ingest", "nmbc_guess"+strconv.Itoa(i), body, nil, "203.0.113.9:1")
	}
	// even the right token is refused from that address now; another address is not
	if w := f.do("POST", "/api/ingest", key1, body, nil, "203.0.113.9:2"); w.Code != 401 {
		t.Fatalf("locked address: %d, want 401", w.Code)
	}
	if w := f.do("POST", "/api/ingest", key1, body, nil, "203.0.113.10:2"); w.Code != 200 {
		t.Fatalf("other address: %d, want 200", w.Code)
	}
	f.clk.Advance(lockoutFor + time.Second)
	if w := f.do("POST", "/api/poll", key1, `{"box_uid": "`+uid+`"}`, nil, "203.0.113.9:3"); w.Code != 200 {
		t.Fatalf("after the lock-out: %d, want 200", w.Code)
	}
}

func TestIPv6CountsBySlash64(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < lockoutAfter; i++ {
		f.do("POST", "/api/ingest", "nmbc_guess", body, nil, "[2001:db8:1:2::"+strconv.FormatInt(int64(i+1), 16)+"]:1")
	}
	if w := f.do("POST", "/api/ingest", key1, body, nil, "[2001:db8:1:2:ffff::1]:1"); w.Code != 401 {
		t.Fatalf("same /64: %d, want 401", w.Code)
	}
}

func TestTokenRateLimit(t *testing.T) {
	f := newFixture(t)
	codes := map[int]int{}
	for i := 0; i < oneBoxPerMinute+1; i++ {
		codes[f.post(key1, body).Code]++
	}
	if codes[429] == 0 {
		t.Fatalf("codes %v: no 429 past the token's ceiling", codes)
	}
	f.clk.Advance(rateWindow)
	if w := f.post(key1, body); w.Code != 200 {
		t.Fatalf("after the window: %d", w.Code)
	}
}

func TestBrokenSettingsFailClosed(t *testing.T) {
	f := newFixture(t)
	if err := writeFile(f.dir+"/"+settings.FileName, "{broken"); err != nil {
		t.Fatal(err)
	}
	f.clk.Advance(settings.CheckEvery)
	if w := f.post(key1, body); w.Code != 200 {
		t.Fatalf("inside the stale window: %d", w.Code)
	}
	if w := f.do("GET", "/health", "", "", nil, "127.0.0.1:1"); w.Code != 503 {
		t.Errorf("health with a broken file: %d", w.Code)
	}
	f.clk.Advance(settings.StaleFor + time.Second)
	if w := f.post(key1, body); w.Code != 503 || !strings.Contains(w.Body.String(), "settings unavailable") {
		t.Fatalf("after the stale window: %d %s", w.Code, w.Body)
	}
}

func TestLoopbackPeerHasNoAddressLimitsUnlessTrusted(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < lockoutAfter+1; i++ {
		f.do("POST", "/api/ingest", "nmbc_guess", body, nil, "127.0.0.1:1")
	}
	if w := f.do("POST", "/api/ingest", key1, body, nil, "127.0.0.1:1"); w.Code != 200 {
		t.Fatalf("loopback proxy locked out: %d", w.Code)
	}
}

func TestHealth(t *testing.T) {
	f := newFixture(t)
	if w := f.do("GET", "/health", "", "", nil, "127.0.0.1:1"); w.Code != 200 || w.Body.String() != `{"ok": true}` {
		t.Fatalf("health %d %s", w.Code, w.Body)
	}
	if w := f.do("POST", "/health", "", "x", nil, "127.0.0.1:1"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST health %d", w.Code)
	}
}

// FuzzIngestRoute: any body through the whole route gives one of the protocol's answers, never
// a 500, and never echoes the body.
func FuzzIngestRoute(f *testing.F) {
	f.Add([]byte(body))
	f.Add([]byte(`{"box_uid": "` + uid + `", "corrections": [{"cid": 1, "id": 1, "field": "down_bps", "value": "1e400"}]}`))
	f.Add([]byte(`{"box_uid": "` + uid + `", "share_diagnostics": true, "diagnostics": {"ts": 1, "markdown": "\ud800"}}`))
	f.Add([]byte(`[[[[[[[[[[[[`))
	fx := newFixture(f)
	f.Fuzz(func(t *testing.T, payload []byte) {
		fx.clk.Advance(rateWindow) // every input meets fresh rate windows
		w := fx.post(key1, string(payload))
		switch w.Code {
		case 200, 400, 403, 413, 507:
		default:
			t.Fatalf("status %d for %q", w.Code, payload)
		}
		if len(payload) > 8 && strings.Contains(w.Body.String(), string(payload)) {
			t.Fatal("answer echoes the body")
		}
	})
}

// TestBodyToken: a request without an Authorization header may carry the token as the body's
// first line (the router's broker); a wrong or missing line is refused like a wrong header and
// counts toward the lock-out, and a header request does not read a token from the body.
func TestBodyToken(t *testing.T) {
	f := newFixture(t)
	if w := f.post("", "token="+key1+"\n"+body); w.Code != 200 {
		t.Fatalf("body token: %d %s", w.Code, w.Body)
	}
	cases := []struct{ name, token, payload string }{
		{"wrong", "", "token=nmbc_wrong\n" + body},
		{"no line", "", body},
		{"line only", "", "token=" + key1 + "\n"},
		{"too long", "", "token=" + strings.Repeat("a", 300) + "\n" + body},
	}
	for _, c := range cases {
		w := newFixture(t).post(c.token, c.payload)
		if w.Code != 401 || strings.Contains(w.Body.String(), key1) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
	if w := newFixture(t).post(key1, "token="+key1+"\n"+body); w.Code != 400 {
		t.Errorf("header and body line: %d %s, want 400 (the line is no JSON)", w.Code, w.Body)
	}
}
