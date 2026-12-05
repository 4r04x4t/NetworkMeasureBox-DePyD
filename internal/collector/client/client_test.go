//go:build !router

package client

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/collector/wire"
	"nmb/internal/speedstore"
	fake "nmb/internal/testbed/clock"
)

const (
	token  = "test-token-1"
	boxUID = "nmb-abcd-efgh-jkmn"
)

func ptr[T any](v T) *T { return &v }

func rowN(id int64) speedstore.Row {
	return speedstore.Row{ID: id, TS: 1_764_000_000_000 + id*60_000, Trigger: "schedule", Status: "ok", Engine: "librespeed",
		DownBps: ptr(int64(95_000_000)), UpBps: ptr(int64(40_000_000)), PingUs: ptr(int64(12_000)), LossPct: ptr(0.0),
		ServerName: ptr("Test server " + strconv.FormatInt(id, 10)), Error: ptr("contains " + token)}
}

// T-CLI-01, -07: the body passes the collector's own decoder; members not measured stay null;
// codes outside the lists, ranges and non-finite numbers become null; flags are false; the token
// never appears in the body after the scrubber.
func TestBodyAgainstWire(t *testing.T) {
	r := rowN(1)
	r.Trigger, r.JitterUs, r.DownLoadedLatMs = "invented", ptr(int64(-5)), ptr(math.Inf(1))
	r.ServerIP, r.BoxMode = ptr("not an ip"), ptr("mode_a")
	scrub := func(s string) string { return strings.ReplaceAll(s, token, "[secret]") }
	b, err := Body(Head{BoxUID: boxUID, BoxName: "Box", CaseID: "case-1", Version: "1.2.3", SentAtMs: 1_764_100_000_000},
		[]speedstore.Row{r, rowN(2)}, scrub)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), token) || strings.Contains(string(b), "\n") {
		t.Fatalf("body: %s", b)
	}
	in, ref := wire.ParseIngest(b, wire.Options{Limits: wire.IngestLimits(), NowMs: 1_764_100_000_000})
	if ref != wire.RefNone {
		t.Fatalf("refused %s: %s", ref.Code(), b)
	}
	if in.BoxUID != boxUID || in.ShareDiagnostics || in.AllowRemoteControl {
		t.Fatalf("%+v", in)
	}
	it := in.Speedtests()
	var row wire.SpeedRow
	n := 0
	for it.Next(&row) {
		n++
		if n == 1 {
			checkFirstRow(t, &row)
		}
	}
	if n != 2 || !it.Complete() {
		t.Fatalf("%d rows", n)
	}
}

func checkFirstRow(t *testing.T, row *wire.SpeedRow) {
	t.Helper()
	for _, f := range []int{wire.SpTrigger, wire.SpJitterUs, wire.SpDownLoadedLatMs, wire.SpServerIP, wire.SpUpLoadedLatMs} {
		if row.Vals[f].Kind != wire.Null {
			t.Errorf("%s: kind %v", wire.SpeedFieldName(f), row.Vals[f].Kind)
		}
	}
	if row.Vals[wire.SpDownBps].I != 95_000_000 || string(row.Vals[wire.SpBoxMode].B) != "mode_a" {
		t.Errorf("values: %+v", row.Vals[wire.SpDownBps])
	}
}

// collector is a fake collector over TLS: it records requests and answers by a function.
type collector struct {
	mu     sync.Mutex
	next   chan struct{} // closed at the next request (expect)
	srv    *httptest.Server
	reqs   []*http.Request
	bodies [][]byte
	answer func(n int, body []byte) (int, string, http.Header)
}

func newCollector(t *testing.T) *collector {
	c := &collector{answer: func(int, []byte) (int, string, http.Header) { return 200, `{"ok": true, "added": {}}`, nil }}
	c.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.reqs, c.bodies = append(c.reqs, r), append(c.bodies, b)
		n := len(c.reqs)
		if c.next != nil {
			close(c.next)
			c.next = nil
		}
		c.mu.Unlock()
		code, body, h := c.answer(n, b)
		for k, v := range h {
			w.Header()[k] = v
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// expect is closed at the next request.
func (c *collector) expect() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next = make(chan struct{})
	return c.next
}

func (c *collector) count() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.reqs) }

func (c *collector) roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(c.srv.Certificate())
	return p
}

type memCursors struct {
	c   Cursor
	err error
}

func (m *memCursors) Load() (Cursor, error) { return m.c, m.err }
func (m *memCursors) Save(c Cursor) error   { m.c = c; return m.err }

type bed struct {
	t    *testing.T
	clk  *fake.FakeClock
	col  *collector
	s    Settings
	rows []speedstore.Row
	cur  *memCursors
	uid  string
	w    *Worker
}

func newBed(t *testing.T, nrows int) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), col: newCollector(t), cur: &memCursors{}, uid: boxUID}
	for i := 1; i <= nrows; i++ {
		b.rows = append(b.rows, rowN(int64(i)))
	}
	b.s = Settings{Enabled: true, URL: b.col.srv.URL + "/", Token: token, IntervalMin: 15}
	w, err := New(Deps{Clock: b.clk, Settings: func() Settings { return b.s }, BoxUID: func() string { return b.uid },
		Version: "test", Rows: b.source, Cursors: b.cur, Post: NewHTTPS(b.col.roots(), "test")})
	if err != nil {
		t.Fatal(err)
	}
	b.w = w
	return b
}

func (b *bed) source(after int64, limit int) ([]speedstore.Row, bool, error) {
	var out []speedstore.Row
	for _, r := range b.rows {
		if r.ID > after && len(out) < limit {
			out = append(out, r)
		}
	}
	more := len(out) > 0 && out[len(out)-1].ID < b.rows[len(b.rows)-1].ID
	return out, more, nil
}

func (b *bed) round(forced bool) Status { return b.w.Round(context.Background(), forced) }

// T-CLI-02, -05, -08, -12: nothing is sent while off, without a token, address or box id; the
// request has the path, the bearer token, the agent and Content-Length; the cursor moves on ok.
func TestRoundBasics(t *testing.T) {
	b := newBed(t, 3)
	for _, c := range []struct {
		name string
		set  func()
		want string
	}{
		{"off", func() { b.s.Enabled = false }, StateOff},
		{"no token", func() { b.s.Enabled, b.s.Token = true, "" }, StateNotConfigured},
		{"no id", func() { b.s.Token, b.uid = token, "" }, StateNoBoxID},
	} {
		c.set()
		if st := b.round(true); st.State != c.want || b.col.count() != 0 {
			t.Fatalf("%s: %+v", c.name, st)
		}
	}
	b.uid = boxUID
	if st := b.round(false); st.State != StateOK || st.Sent != 3 || b.cur.c.SpeedID != 3 || b.cur.c.Key != b.s.Key() {
		t.Fatalf("ok: %+v %+v", st, b.cur.c)
	}
	checkIngestRequest(t, b.col.reqs[0])
	if st := b.round(false); st.Sent != 0 || b.col.count() != 2 {
		t.Fatalf("heartbeat: %+v", st)
	}
	var body struct {
		Speedtests []json.RawMessage `json:"speedtests"`
	}
	_ = json.Unmarshal(b.col.bodies[1], &body)
	if len(body.Speedtests) != 0 {
		t.Fatal("rows sent twice")
	}
	b.s.URL = b.col.srv.URL + "/other"
	if st := b.round(false); st.Sent != 3 {
		t.Fatalf("a new collector starts from the beginning: %+v", st)
	}
}

// checkIngestRequest: the path, the bearer token, the agent and a Content-Length.
func checkIngestRequest(t *testing.T, r *http.Request) {
	t.Helper()
	if r.URL.Path != "/api/ingest" || r.Header.Get("Authorization") != "Bearer "+token || r.ContentLength <= 0 ||
		len(r.TransferEncoding) != 0 || !strings.HasPrefix(r.UserAgent(), "NetworkMeasureBox/test") {
		t.Fatalf("%v %v %v", r.URL, r.Header, r.TransferEncoding)
	}
}

// T-CLI-08, -14, -15: every other answer is a code and the cursor stays; the worker goes on.
func TestAnswers(t *testing.T) {
	for _, c := range []struct {
		code int
		body string
		want string
	}{
		{200, `{"ok": false}`, StateBadAnswer}, {200, `not json`, StateBadAnswer}, {200, `{}`, StateBadAnswer},
		{401, `{"ok": false, "error": "invalid token"}`, StateTokenRefused}, {403, `{}`, StateBoundOther},
		{400, `{}`, StateRefused}, {500, ``, StateRefused}, {507, ``, StateStorageRefused}, {429, ``, StateRateLimited},
		{503, ``, StateUnreachable}, {302, ``, StateRedirectRefused},
	} {
		b := newBed(t, 2)
		b.col.answer = func(int, []byte) (int, string, http.Header) { return c.code, c.body, nil }
		if st := b.round(true); st.State != c.want || b.cur.c.SpeedID != 0 {
			t.Errorf("%d %s: %+v", c.code, c.body, st)
		}
		b.col.answer = func(int, []byte) (int, string, http.Header) { return 200, `{"ok": true}`, nil }
		if st := b.round(true); st.State != StateOK || b.cur.c.SpeedID != 2 {
			t.Errorf("%d: after: %+v", c.code, st)
		}
	}
}

// T-CLI-17: a 413 halves the batch until it fits; a single row that is too large is a code.
func TestTooLargeHalves(t *testing.T) {
	b := newBed(t, 8)
	b.col.answer = func(_ int, body []byte) (int, string, http.Header) {
		if strings.Count(string(body), `"id":`) > 2 {
			return 413, `{"ok": false, "error": "body too large"}`, nil
		}
		return 200, `{"ok": true}`, nil
	}
	if st := b.round(true); st.State != StateOK || b.cur.c.SpeedID != 8 || st.Sent != 8 {
		t.Fatalf("%+v", st)
	}
	b = newBed(t, 1)
	b.col.answer = func(int, []byte) (int, string, http.Header) { return 413, ``, nil }
	if st := b.round(true); st.State != StateTooLarge || b.cur.c.SpeedID != 0 {
		t.Fatalf("%+v", st)
	}
}

// T-CLI-18: a redirect is not followed and the token is not sent to the other place.
func TestRedirectRefused(t *testing.T) {
	other := newCollector(t)
	b := newBed(t, 1)
	b.col.answer = func(int, []byte) (int, string, http.Header) {
		return 307, ``, http.Header{"Location": {other.srv.URL + "/api/ingest"}}
	}
	if st := b.round(true); st.State != StateRedirectRefused || other.count() != 0 {
		t.Fatalf("%+v %d", st, other.count())
	}
}

// T-CLI-19: 401 stops automatic rounds for a day unless the settings change or send now;
// Retry-After holds for its time.
func TestHolds(t *testing.T) {
	b := newBed(t, 1)
	b.col.answer = func(int, []byte) (int, string, http.Header) { return 401, ``, nil }
	b.round(false)
	b.col.answer = func(int, []byte) (int, string, http.Header) { return 200, `{"ok": true}`, nil }
	b.clk.Advance(23 * time.Hour)
	if b.round(false); b.col.count() != 1 {
		t.Fatal("sent while refused")
	}
	if st := b.round(true); st.State != StateOK || b.col.count() != 2 {
		t.Fatalf("send now: %+v", st)
	}
	b.col.answer = func(int, []byte) (int, string, http.Header) { return 429, ``, http.Header{"Retry-After": {"600"}} }
	b.round(false)
	b.clk.Advance(9 * time.Minute)
	if b.round(false); b.col.count() != 3 {
		t.Fatal("sent inside Retry-After")
	}
	b.clk.Advance(2 * time.Minute)
	if b.round(false); b.col.count() != 4 {
		t.Fatal("not sent after Retry-After")
	}
	if retryAfter("99999999999999999") != maxRetryAfter || retryAfter("-1") != 0 || retryAfter("Wed, 21 Oct 2015") != 0 {
		t.Fatal("retryAfter")
	}
}

// T-CLI-03: https only; the certificate is verified (the system roots do not know the test
// server's); proxy variables of the environment are ignored.
func TestTransport(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	col := newCollector(t)
	if _, err := NewHTTPS(col.roots(), "t")(context.Background(), "http://"+strings.TrimPrefix(col.srv.URL, "https://")+"/api/ingest", token, "", []byte("{}")); err == nil {
		t.Fatal("http taken")
	}
	if a, err := NewHTTPS(nil, "t")(context.Background(), col.srv.URL+"/api/ingest", token, "", []byte("{}")); err == nil || a.Status != 0 || col.count() != 0 {
		t.Fatal("an unknown certificate was taken")
	}
	if a, err := NewHTTPS(col.roots(), "t")(context.Background(), col.srv.URL+"/api/ingest", token, "", []byte("{}")); err != nil || a.Status != 200 {
		t.Fatalf("through the proxy variable? %v %d", err, a.Status)
	}
	big := []byte(`{"x":"` + strings.Repeat("a", expectFrom+10) + `"}`)
	if _, err := NewHTTPS(col.roots(), "t")(context.Background(), col.srv.URL+"/api/ingest", token, "", big); err != nil ||
		col.reqs[len(col.reqs)-1].Header.Get("Expect") != "100-continue" {
		t.Fatalf("expect: %v", err)
	}
	for _, u := range []string{"http://c.example", "https://user:pw@c.example", "https://c.example/?a=1", "https://", "ftp://c.example", "https://c.example/#x"} {
		if ValidURL(u) {
			t.Errorf("%s taken", u)
		}
	}
	if !ValidURL("https://c.example:8443/nmb") || ValidToken("a b") || !ValidToken(token) {
		t.Fatal("valid forms")
	}
}

// The loop: first round after 30 s, then every interval, and at once when woken.
func TestRun(t *testing.T) {
	b := newBed(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.w.Run(ctx); close(done) }()
	if err := b.clk.BlockUntilPending(1, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	b.clk.Advance(29 * time.Second)
	if b.col.count() != 0 {
		t.Fatal("early")
	}
	first := b.col.expect()
	b.clk.Advance(time.Second)
	if b.clk.Bound(first, 10*time.Second) {
		t.Fatal("no first round")
	}
	woken := b.col.expect()
	b.w.Wake()
	if b.clk.Bound(woken, 10*time.Second) {
		t.Fatal("no round when woken")
	}
	cancel()
	<-done
}

func FuzzApply(f *testing.F) {
	f.Add("url", "https://c.example")
	f.Add("token", "abc")
	f.Fuzz(func(t *testing.T, k, v string) {
		s := Apply(Defaults(), map[string]string{k: v})
		if s.URL != "" && !ValidURL(s.URL) || s.Token != "" && !ValidToken(s.Token) || !ValidCaseID(s.CaseID) ||
			s.IntervalMin < MinInterval || s.IntervalMin > MaxInterval {
			t.Fatalf("%+v", s)
		}
	})
}
