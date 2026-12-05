//go:build !router

package fastcom

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed"
)

const testUA = "NetworkMeasureBox/0.0.0-test"

func seeded() func([]byte) error {
	var mu sync.Mutex
	r := rand.NewChaCha8([32]byte{7})
	return func(p []byte) error {
		mu.Lock()
		defer mu.Unlock()
		_, _ = r.Read(p)
		return nil
	}
}

func shortTiming() timing {
	return timing{window: 1500 * time.Millisecond, warmup: 300 * time.Millisecond, sample: 100 * time.Millisecond,
		probeEvery: 100 * time.Millisecond, probeLimit: 300 * time.Millisecond, connect: 2 * time.Second,
		head: time.Second, gap: 5 * time.Millisecond, retry: 20 * time.Millisecond}
}

func newEngine(t *testing.T, f *fakeFast) (*Engine, *[]string) {
	t.Helper()
	var logs []string
	var mu sync.Mutex
	e, err := New(Deps{Random: seeded(), Version: testUA, Roots: f.pool,
		Logf: func(c string) { mu.Lock(); logs = append(logs, c); mu.Unlock() }}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	e.tm = shortTiming()
	e.peerOK = func(netip.Addr) bool { return true } // the fake is on loopback
	return e, &logs
}

func request(f *fakeFast, clk nmbclock.Clock) speed.Request {
	return speed.Request{Dial: f.dial, Clock: clk, Budget: speed.Budget{Decided: true, Unlimited: true},
		Trigger: speed.TriggerPerson}
}

func runOnce(t *testing.T, e *Engine, req speed.Request) (speed.Result, record) {
	t.Helper()
	res, err := e.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var rec record
	if err := json.Unmarshal(res.RawJSON, &rec); err != nil {
		t.Fatalf("raw_json: %v", err)
	}
	return res, rec
}

// T-M07-01, -03, -05, -06, -11, -12, -13, -14, -20: a full run against the fake over TLS.
func TestFullRun(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	clk := nmbclock.New(nil, nil)
	res, rec := runOnce(t, e, request(f, clk))
	checkMeasured(t, e, res, rec)
	checkServers(t, rec)
	checkStreamsAndClient(t, res, rec)
	checkLoadedAndUsage(t, res, rec)
	checkHeaders(t, f)
}

// checkMeasured: both directions measured, and the record's identity.
func checkMeasured(t *testing.T, e *Engine, res speed.Result, rec record) {
	t.Helper()
	if res.Reason != "" || res.DownBps == nil || res.UpBps == nil || *res.DownBps <= 0 || *res.UpBps <= 0 {
		t.Fatalf("not measured: reason %q down %v up %v", res.Reason, res.DownBps, res.UpBps)
	}
	if e.Code() != "fastcom" || rec.Engine != "fastcom" || rec.Schema != 2 || rec.Transport != "https" {
		t.Fatalf("code/record: %q %+v", e.Code(), rec)
	}
}

// checkServers: five servers, each with its timed latency samples.
func checkServers(t *testing.T, rec record) {
	t.Helper()
	if len(rec.Servers) != 5 || rec.PingUs == nil || rec.JitterUs == nil || rec.TokenSource != "page" {
		t.Fatalf("servers %d ping %v jitter %v token %q", len(rec.Servers), rec.PingUs, rec.JitterUs, rec.TokenSource)
	}
	for _, s := range rec.Servers {
		if len(s.SamplesMs) != latencyTimed || s.TCPConnectMs == nil || s.Label == "" || s.Kind != "ix" {
			t.Fatalf("server %+v", s)
		}
	}
}

// checkStreamsAndClient: the stream counts, the client and the server columns.
func checkStreamsAndClient(t *testing.T, res speed.Result, rec record) {
	t.Helper()
	if rec.Download.StreamsEff != streamCount || rec.Upload.StreamsEff != streamCount || *res.Streams != 16 {
		t.Fatalf("streams %d %d", rec.Download.StreamsEff, rec.Upload.StreamsEff)
	}
	if rec.Client == nil || rec.ISPName != "Example ISP" || rec.ClientIP != "192.0.2.7" || rec.Colo == nil || *rec.Colo != "TST" {
		t.Fatalf("client/colo %+v %v", rec.Client, rec.Colo)
	}
	if !strings.HasPrefix(rec.ServerName, "Fast.com (Netflix): ") || rec.ServerLocation == nil {
		t.Fatalf("server columns %q %v", rec.ServerName, rec.ServerLocation)
	}
}

// checkLoadedAndUsage: loaded latency, usage and server fields; no token in raw_json.
func checkLoadedAndUsage(t *testing.T, res speed.Result, rec record) {
	t.Helper()
	if rec.Download.LoadedMs == nil || res.UpLoadedMs == nil || rec.BloatDeltaMs == nil {
		t.Fatalf("loaded latency missing")
	}
	if res.Usage.BytesDown == 0 || res.Usage.BytesUp == 0 || res.ServerIP == "" || res.IPVersion == nil {
		t.Fatalf("usage/server %+v", res)
	}
	if strings.Contains(string(res.RawJSON), fakeToken) || strings.Contains(string(res.RawJSON), "SIGNED") {
		t.Fatal("token or signed query in raw_json")
	}
}

// T-M07-11: own agent, no Origin, Referer or other browser header (D1, D5).
func checkHeaders(t *testing.T, f *fakeFast) {
	t.Helper()
	allowed := map[string]bool{"Host": true, "User-Agent": true, "Accept": true, "Accept-Encoding": true,
		"Connection": true, "Content-Type": true, "Content-Length": true}
	for _, r := range f.requests() {
		if r.Header.Get("User-Agent") != testUA {
			t.Fatalf("agent %q", r.Header.Get("User-Agent"))
		}
		for k := range r.Header {
			if !allowed[k] {
				t.Fatalf("header %q sent", k)
			}
		}
	}
}

// T-M07-01: the token is kept (24 h on Mono): the second run reads no page.
func TestTokenCached(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	e.tm.window = 600 * time.Millisecond
	clk := nmbclock.New(nil, nil)
	runOnce(t, e, request(f, clk))
	_, rec := runOnce(t, e, request(f, clk))
	if n := f.count(pageHost, "/app-"); n != 1 || rec.TokenSource != "cache" {
		t.Fatalf("page fetched %d times, source %q", n, rec.TokenSource)
	}
}

// T-M07-02: no token → fastcom_token_missing, no API request, no built-in token.
func TestNoToken(t *testing.T) {
	f := newFake(t)
	f.script = `x={urlCount:5}`
	e, _ := newEngine(t, f)
	res, _ := runOnce(t, e, request(f, nmbclock.New(nil, nil)))
	if res.Reason != ReasonTokenMissing || f.count(apiHost, "") != 0 || res.DownBps != nil {
		t.Fatalf("reason %q api %d", res.Reason, f.count(apiHost, ""))
	}
}

// T-M07-24: 429 with Retry-After of 72 h → refused, exact pause, no values, token dropped.
func TestAPIRefusal(t *testing.T) {
	f := newFake(t)
	f.api = func() (int, string, string) { return 429, "259200", "" }
	e, _ := newEngine(t, f)
	res, _ := runOnce(t, e, request(f, nmbclock.New(nil, nil)))
	if res.Reason != ReasonRefused || res.Refused == nil || res.Refused.RetryAfter != 72*time.Hour || res.DownBps != nil {
		t.Fatalf("got %q %+v", res.Reason, res.Refused)
	}
	if _, ok := e.cachedToken(nil); ok {
		t.Fatal("token kept after a refusal")
	}
	if n := f.count(apiHost, ""); n != 1 {
		t.Fatalf("api asked %d times", n)
	}
}

// T-M07-24: a 403 from an Open Connect server mid-transfer stops the run: refused, no speed.
func TestOCARefusalMidTransfer(t *testing.T) {
	f := newFake(t)
	f.oca = func(rq fakeReq) int {
		if strings.Contains(rq.Target, "/range/0-26214400") && strings.HasPrefix(rq.Host, "ipv4-c003") {
			return 403
		}
		return 0
	}
	e, _ := newEngine(t, f)
	res, _ := runOnce(t, e, request(f, nmbclock.New(nil, nil)))
	if res.Reason != ReasonRefused || res.Refused == nil || res.DownBps != nil || res.UpBps != nil {
		t.Fatalf("got %q %+v", res.Reason, res.Refused)
	}
	if res.Refused.RetryAfter != 120*time.Second {
		t.Fatalf("retry after %v", res.Refused.RetryAfter)
	}
}

// T-M07-24 (B11 proposal): 401 on a cached token → one fresh fetch; a second 401 → refusal.
func TestUnauthorizedCachedToken(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	clk := nmbclock.New(nil, nil)
	e.keepToken(clk, "OLDtoken")
	f.api = func() (int, string, string) { return 401, "", "" }
	res, _ := runOnce(t, e, request(f, clk))
	if res.Reason != ReasonRefused || f.count(pageHost, "/app-") != 1 || f.count(apiHost, "") != 2 {
		t.Fatalf("reason %q page %d api %d", res.Reason, f.count(pageHost, "/app-"), f.count(apiHost, ""))
	}
}

// T-M07-23: bad targets dropped; over-size answers refused.
func TestValidateTarget(t *testing.T) {
	good := "https://ipv4-c001-tst001-isp.oca.example.net/speedtest?c=1"
	if _, ok := validateTarget(good, true); !ok {
		t.Fatal("good target dropped")
	}
	for _, bad := range []string{"http://a.example.net/speedtest", "https://a.example.net:8080/speedtest",
		"https://a.example.net/other", "https://u:p@a.example.net/speedtest", "ftp://a.example.net/speedtest",
		"https:///speedtest", "https://a.example.net/speedtest?" + strings.Repeat("q", 1100)} {
		if _, ok := validateTarget(bad, true); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "100.64.1.1", "169.254.1.1", "::1",
		"fd00::1", "fe80::1", "192.0.2.1", "2001:db8::1", "224.0.0.1"} {
		if publicAddr(netip.MustParseAddr(a)) {
			t.Fatalf("%s counted as public", a)
		}
	}
	if !publicAddr(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public address refused")
	}
}

func TestOversizeAPI(t *testing.T) {
	f := newFake(t)
	f.api = func() (int, string, string) { return 200, "", strings.Repeat(" ", apiMax+10) }
	e, _ := newEngine(t, f)
	res, _ := runOnce(t, e, request(f, nmbclock.New(nil, nil)))
	if res.Reason != ReasonAPIError {
		t.Fatalf("reason %q", res.Reason)
	}
}

// Over-limit targets and a private server dropped: the default peer rule refuses loopback.
func TestPrivatePeerNotUsed(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	e.peerOK = publicAddr
	res, _ := runOnce(t, e, request(f, nmbclock.New(nil, nil)))
	if res.Reason != ReasonPageUnreachable || len(f.requests()) != 0 {
		t.Fatalf("reason %q, %d requests", res.Reason, len(f.requests()))
	}
}

// T-M07-16: upload failing → error partial, download kept, upload NULL (D4).
func TestPartial(t *testing.T) {
	f := newFake(t)
	f.failUp = true
	e, _ := newEngine(t, f)
	res, _ := runOnce(t, e, request(f, nmbclock.New(nil, nil)))
	if res.Reason != speed.ReasonPartial || res.DownBps == nil || res.UpBps != nil || res.Up.Measured {
		t.Fatalf("reason %q down %s up %s", res.Reason, bps(res.DownBps), bps(res.UpBps))
	}
}

// bps prints a measured value or null (not the pointer).
func bps(v *float64) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(*v)
}

// T-M07-15: the budget stops the run: aborted, no values, bytes reported.
func TestBudget(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	req := request(f, nmbclock.New(nil, nil))
	req.Budget = speed.Budget{Decided: true, MaxBytes: 20 << 20}
	res, _ := runOnce(t, e, req)
	if res.Reason != speed.ReasonDataBudget || res.DownBps != nil || res.Usage.BytesDown < 20<<20 {
		t.Fatalf("reason %q usage %+v", res.Reason, res.Usage)
	}
	req.Budget = speed.Budget{}
	if res, _ := runOnce(t, e, req); res.Reason != speed.ReasonBudgetUndecided {
		t.Fatalf("undecided: %q", res.Reason)
	}
}

// T-M07-21: a cancel mid-transfer returns quickly without values.
func TestCancel(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	e.tm.window = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(700*time.Millisecond, cancel)
	start := time.Now()
	res, err := e.Run(ctx, request(f, nmbclock.New(nil, nil)))
	if err != nil || res.Reason != speed.ReasonCancelled || res.DownBps != nil {
		t.Fatalf("reason %q err %v", res.Reason, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("returned after %v", d)
	}
}

// T-M07-07: Python's vector and edge cases.
func TestStableMbps(t *testing.T) {
	if v, ok := stableMbps([]float64{50, 200, 400, 500, 510, 490, 500, 505}); !ok || v != 501.0 {
		t.Fatalf("got %v", v)
	}
	if _, ok := stableMbps(nil); ok {
		t.Fatal("empty measured")
	}
	if v, _ := stableMbps([]float64{7}); v != 7 {
		t.Fatalf("one sample %v", v)
	}
}

// T-M07-17: the upload payload is incompressible.
func TestPayloadIncompressible(t *testing.T) {
	r := rand.NewChaCha8([32]byte{1})
	b := make([]byte, 1<<20)
	_, _ = r.Read(b)
	var out bytes.Buffer
	w, _ := flate.NewWriter(&out, flate.BestCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	if out.Len() < len(b)*99/100 {
		t.Fatalf("compressed to %d", out.Len())
	}
}

// T-M07-18 and F-M07-2: no wall clock and no token-like constant in the package's code.
func TestSourceRules(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	wall := regexp.MustCompile(`time\.(Now|Since|Until|Sleep|After|NewTimer|NewTicker|Tick)\(`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name) // #nosec G304 -- the package's own files
		if err != nil {
			t.Fatal(err)
		}
		if wall.Match(b) || bytes.Contains(b, []byte(`"Origin`)) || bytes.Contains(b, []byte(`"Referer`)) {
			t.Fatalf("%s: wall clock or browser header", name)
		}
		if regexp.MustCompile(`"[A-Za-z0-9]{24,}"`).Match(b) {
			t.Fatalf("%s: token-like constant", name)
		}
	}
}

func TestParseLabel(t *testing.T) {
	if s, k := parseLabel("ipv4-c012-abc001-isp.1.oca.example.net"); s != "ABC001" || k != "isp" {
		t.Fatalf("%q %q", s, k)
	}
	if s, _ := parseLabel("example.net"); s != "" {
		t.Fatalf("%q", s)
	}
}
