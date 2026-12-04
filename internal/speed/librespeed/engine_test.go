//go:build !router

package librespeed

import (
	"bufio"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
)

const own = "https://speed.example/backend"

// basic is a bed with one https own server.
func basic(t *testing.T) (*bed, *fakeSrv) {
	b := newBed(t)
	b.cfg.Servers = []string{own}
	return b, b.serve("speed.example:443", true)
}

// M17-R01, R13: engine code; https with a verified certificate by default.
func TestCodeAndNoStandIn(t *testing.T) {
	b, _ := basic(t)
	res := b.run(b.request(), true)
	m := rec(t, res)
	if (&Engine{}).Code() != "librespeed" || m["engine"] != "librespeed" {
		t.Fatalf("engine code %v", m["engine"])
	}
	if res.Reason != "" || res.DownBps == nil || res.UpBps == nil {
		t.Fatalf("not measured: %q %v %v", res.Reason, res.DownBps, res.UpBps)
	}
}

func TestHTTPSDefault(t *testing.T) {
	b, _ := basic(t)
	m := rec(t, b.run(b.request(), true))
	if m["scheme"] != "https" || !strings.HasPrefix(fmt.Sprint(m["tls_version"]), "TLS 1.") {
		t.Fatalf("scheme %v tls %v", m["scheme"], m["tls_version"])
	}
}

// M17-R02: download requests and chunked and fixed bodies.
func TestDownloadChunkedAndFixed(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		b, s := basic(t)
		if fixed {
			s.handle = fixedBody(s)
		}
		req := b.request()
		req.Plan.Direction = speed.DirectionDown
		res := b.run(req, true)
		if res.DownBps == nil || res.Up != nil || res.Reason != "" {
			t.Fatalf("fixed=%v: %+v", fixed, res)
		}
		dl := paths(s.requests(), "/backend/garbage.php")
		if len(dl) < 2 || !strings.Contains(dl[0].Target, "?ckSize=100&r=") || dl[0].Method != "GET" {
			t.Fatalf("fixed=%v: download requests %+v", fixed, dl)
		}
	}
}

// M17-R03: upload request shape.
func TestUploadRequestShapeAndStop(t *testing.T) {
	b, s := basic(t)
	req := b.request()
	req.Plan.Direction = speed.DirectionUp
	res := b.run(req, true)
	if res.UpBps == nil || res.Down != nil {
		t.Fatalf("%+v", res)
	}
	ul := paths(s.requests(), "/backend/empty.php")
	var post *fakeReq
	for i := range ul {
		if ul[i].Method == "POST" {
			post = &ul[i]
			break
		}
	}
	if post == nil || post.Header.Get("Content-Length") != "20971520" ||
		post.Header.Get("Content-Type") != "application/octet-stream" || post.Header.Get("User-Agent") != testUA ||
		post.Header.Get("Accept-Encoding") != "identity" {
		t.Fatalf("upload request %+v", post)
	}
	if res.Usage.BytesUp == 0 {
		t.Fatal("upload bytes not counted")
	}
}

// M17-R05: grace bytes and the counted length.
func TestGraceExcluded(t *testing.T) {
	b, _ := basic(t)
	res := b.run(b.request(), true)
	m := rec(t, res)
	down := m["download"].(map[string]any)
	up := m["upload"].(map[string]any)
	if down["counted_ms"].(float64) != 8500 || up["counted_ms"].(float64) != 7000 {
		t.Fatalf("counted windows %v %v", down["counted_ms"], up["counted_ms"])
	}
	if uint64(down["counted_bytes"].(float64)) >= res.Usage.BytesDown {
		t.Fatal("grace bytes counted")
	}
	want := down["counted_bytes"].(float64) * 8 / 8.5
	if math.Abs(*res.DownBps-want) > 1e-6*want {
		t.Fatalf("rate %v want %v", *res.DownBps, want)
	}
}

// M17-R06: streams from the configuration, upload min(n, 3).
func TestStreamsAndStagger(t *testing.T) {
	b, _ := basic(t)
	b.cfg.Streams = 5
	res := b.run(b.request(), true)
	m := rec(t, res)
	d := m["download"].(map[string]any)
	u := m["upload"].(map[string]any)
	if d["streams"].(float64) != 5 || u["streams"].(float64) != 3 || len(d["stream_bytes"].([]any)) != 5 ||
		*res.Streams != 5 {
		t.Fatalf("streams %v %v", d["streams"], u["streams"])
	}
	if b.net.count("speed.example:443") < 1+1+1+5+3 { // probe, check, ping, 5 down, 3 up
		t.Fatalf("connections %d", b.net.count("speed.example:443"))
	}
	// Dials 3..7 are the 5 download streams, each started streamStagger after the one before:
	// the last starts 800 ms after the first's start (600 ms leaves the first stream 200 ms of
	// fake time to reach its dial). Without the stagger all five dial at one fake instant.
	at := b.net.dialTimes("speed.example:443")
	if span := at[7].Sub(at[3]); span < 3*streamStagger {
		t.Fatalf("download streams started within %v, want at least %v", span, 3*streamStagger)
	}
}

// M17-R07: the stored rate is the payload rate; the 1.06 figure is record only.
func TestStoredRateIsPayload(t *testing.T) {
	b, _ := basic(t)
	res := b.run(b.request(), true)
	d := rec(t, res)["download"].(map[string]any)
	if v := d["librespeed_bps"].(float64); math.Abs(v-*res.DownBps*1.06) > 1e-6*v {
		t.Fatalf("librespeed_bps %v down %v", v, *res.DownBps)
	}
}

// M17-R22: undecided budget refuses before any dial.
func TestBudgetUndecidedNoDial(t *testing.T) {
	b, _ := basic(t)
	req := b.request()
	req.Budget = speed.Budget{}
	res := b.run(req, true)
	if res.Reason != speed.ReasonBudgetUndecided || b.net.count("speed.example:443") != 0 {
		t.Fatalf("%q dials %d", res.Reason, b.net.count("speed.example:443"))
	}
}

func TestStopsAtBudget(t *testing.T) {
	b, _ := basic(t)
	req := b.request()
	req.Budget = speed.Budget{Decided: true, MaxBytes: 1 << 20}
	res := b.run(req, true)
	if res.Reason != speed.ReasonDataBudget || res.Down.Reason != speed.ReasonDataBudget {
		t.Fatalf("%q %+v", res.Reason, res.Down)
	}
	if u := res.Usage.BytesDown + res.Usage.BytesUp; u < 1<<20 || u > 1<<20+8*(64<<10)+(4<<10) {
		t.Fatalf("usage %d", u)
	}
	if req.Meter.Load() != res.Usage {
		t.Fatal("meter differs from usage")
	}
}

func TestUsageOnFailure(t *testing.T) {
	b, s := basic(t)
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		if strings.Contains(rq.Target, "garbage.php") {
			_, _ = w.WriteString("HTTP/1.1 500 x\r\nContent-Length: 0\r\n\r\n")
			return true
		}
		return s.backend(w, rq)
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req, true)
	if res.Reason != speed.ReasonServerError || res.DownBps != nil {
		t.Fatalf("%q", res.Reason)
	}
	if res.Usage != req.Meter.Load() {
		t.Fatal("usage not filled")
	}
}

// M17-R22: every payload byte is counted: the list, the choice's check, the pings, getIP and the
// upload answers (the exact sum the fakes sent), besides the transfers.
func TestUsageCountsEveryByte(t *testing.T) {
	const pong, ipBody = "pong!!!", `{"processedString":"192.0.2.9","rawIspInfo":""}`
	b, s := basic(t)
	b.cfg.GetIP = true
	b.cfg.ListURL = "https://list.example/servers.php"
	b.deps.Store = cacheOf(t, b.clk.Wall().Add(-25*time.Hour), listJSON(entryJSON(1, "x", "https://a.example/")))
	list := listJSON(entryJSON(2, "y", "https://b.example/"))
	answer(b.serve("list.example:443", true), list)
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		switch {
		case rq.Method == "GET" && strings.Contains(rq.Target, "/empty.php"):
			fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(pong), pong)
		case strings.Contains(rq.Target, "/getIP.php"):
			fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(ipBody), ipBody)
		default:
			_, _ = w.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
		}
		return true
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionUp
	res := b.run(req, true)
	gets := 0
	for _, r := range paths(s.requests(), "/backend/empty.php") {
		if r.Method == "GET" {
			gets++
		}
	}
	want := uint64(len(list) + gets*len(pong) + len(ipBody)) // #nosec G115 -- small sums
	if gets != 1+pingCount+1 || res.Usage.BytesDown != want || res.Usage.BytesUp == 0 {
		t.Fatalf("pings %d, bytes down %d want %d, up %d", gets, res.Usage.BytesDown, want, res.Usage.BytesUp)
	}
	if req.Meter.Load() != res.Usage || rec(t, res)["list_source"] != "fetched" {
		t.Fatalf("meter %+v usage %+v source %v", req.Meter.Load(), res.Usage, rec(t, res)["list_source"])
	}
}

// answer makes s answer every request with body.
func answer(s *fakeSrv, body string) {
	s.handle = func(w *bufio.Writer, _ fakeReq) bool {
		fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		return true
	}
}

// M17-R23: 429, and 503 with Retry-After, are a refusal for the pause; 503 without Retry-After
// is a server error.
func TestRefusalReported(t *testing.T) {
	cases := []struct {
		head    string
		reason  speed.Reason
		refused bool
	}{
		{"429 Too Many\r\nRetry-After: 600", speed.ReasonServerRefused, true},
		{"503 Busy\r\nRetry-After: 600", speed.ReasonServerRefused, true},
		{"503 Busy", speed.ReasonServerError, false},
	}
	for _, c := range cases {
		b, s := basic(t)
		s.handle = func(w *bufio.Writer, rq fakeReq) bool {
			_, _ = w.WriteString("HTTP/1.1 " + c.head + "\r\nContent-Length: 0\r\n\r\n")
			return true
		}
		res := b.run(b.request(), true)
		ok := res.Reason == c.reason && (res.Refused != nil) == c.refused
		if ok && c.refused {
			ok = res.Refused.Service == "librespeed:speed.example" && res.Refused.RetryAfter.Seconds() == 600
		}
		if !ok {
			t.Errorf("%q: %q %+v", c.head, res.Reason, res.Refused)
		}
	}
}

// M17-R24: the checks of a result.
func TestResultChecks(t *testing.T) {
	v := 1.0
	m, n := &dirResult{rate: &v}, &dirResult{reason: speed.ReasonNoData}
	// A stop after the grace keeps a rate (judge): the stop still decides (M17-R22).
	full := &dirResult{rate: &v, reason: speed.ReasonDataBudget}
	stopped := &dirResult{rate: &v, reason: speed.ReasonCancelled}
	cases := []struct {
		d, u *dirResult
		want speed.Reason
	}{{m, m, ""}, {m, n, speed.ReasonPartial}, {n, nil, speed.ReasonNoData}, {nil, m, ""},
		{full, nil, speed.ReasonDataBudget}, {m, full, speed.ReasonDataBudget}, {full, n, speed.ReasonDataBudget},
		{stopped, nil, speed.ReasonCancelled}}
	for _, c := range cases {
		if got := overall(c.d, c.u); got != c.want {
			t.Errorf("overall %v", got)
		}
	}
	b, _ := basic(t)
	req := b.request()
	req.Link.SpeedBps = 1000
	res := b.run(req, true)
	if res.DownBps != nil || res.Down.Reason != speed.ReasonImpossibleResult {
		t.Fatalf("impossible kept: %+v", res.Down)
	}
}

// M17-R25: no telemetry, no getIP by default; getIP when asked.
func TestNoTelemetryNoGetIP(t *testing.T) {
	b, s := basic(t)
	res := b.run(b.request(), true)
	for _, r := range s.requests() {
		p, _, _ := strings.Cut(r.Target, "?")
		if p != "/backend/garbage.php" && p != "/backend/empty.php" {
			t.Fatalf("unexpected request %s", r.Target)
		}
	}
	if _, ok := rec(t, res)["client_ip"]; ok {
		t.Fatal("client address without getip")
	}
	b2, _ := basic(t)
	b2.cfg.GetIP = true
	if ip := rec(t, b2.run(b2.request(), true))["client_ip"]; ip != "192.0.2.7" {
		t.Fatalf("client_ip %v", ip)
	}
}

// M17-R27: row fields.
func TestRowFields(t *testing.T) {
	b := newBed(t)
	b.cfg.ListURL = "https://list.example/servers.php"
	b.cfg.Server = "50"
	b.deps.Store = cacheOf(t, b.clk.Wall(), listJSON(entryJSON(50, "Frankfurt, Germany (Example)", "https://fra.example/backend")))
	b.serve("fra.example:443", true)
	res := b.run(b.request(), true)
	m := rec(t, res)
	if m["server_id"].(float64) != 50 || m["server_name"] != "Frankfurt, Germany (Example)" ||
		m["server_location"] != "Frankfurt, Germany" || m["server_host"] != "fra.example" {
		t.Fatalf("server fields %v", m)
	}
	if res.ServerIP != "127.0.0.1" || res.ServerPort != 443 || *res.IPVersion != 4 || m["ping_us"] == nil {
		t.Fatalf("%+v", res)
	}
	if m["jitter_us"] == nil || len(m["ping_samples_ms"].([]any)) != 10 {
		t.Fatalf("ping fields %v", m)
	}
}

// M17-R30: logs carry codes only.
func TestLogHasNoAddress(t *testing.T) {
	b := newBed(t)
	b.cfg.Servers = []string{"https://bad_host.example/", own}
	b.cfg.ListURL = "https://list.example/servers.php"
	b.serve("speed.example:443", true)
	b.run(b.request(), true)
	if len(b.logs) == 0 {
		t.Fatal("no log")
	}
	for _, l := range b.logs {
		if strings.ContainsAny(l, ".:/") {
			t.Fatalf("log %q has an address", l)
		}
	}
}

// Constants against their sources (brief M-17 2, 9).
func TestConstantsMatchUpstream(t *testing.T) {
	cases := []struct {
		name      string
		got, want float64
	}{
		{"ckSize (worker garbagePhp_chunkSize)", ckSize, 100},
		{"upload blob MiB (worker xhr_ul_blob_megabytes)", uploadBlob >> 20, 20},
		{"count_ping (worker)", pingCount, 10},
		{"overheadCompensationFactor (worker)", overheadFactor, 1.06},
		{"time_dlGraceTime s (worker)", graceDown.Seconds(), 1.5},
		{"time_ulGraceTime s (worker)", graceUp.Seconds(), 3},
		{"stagger ms (CLI)", float64(streamStagger.Milliseconds()), 200},
		{"down streams (worker xhr_dlMultistream; PERF: 4 gave 700-745, 6 gave 820-883 Mbps on 1 GbE)", defaultStreams, 6},
		{"up streams (worker xhr_ulMultistream)", maxUpStreams, 3},
		{"window s (brief Q4)", defaultWindow.Seconds(), 10},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
		}
	}
}

// fixedBody answers garbage.php with a Content-Length body of 128 KiB.
func fixedBody(s *fakeSrv) handler {
	return func(w *bufio.Writer, rq fakeReq) bool {
		if !strings.Contains(rq.Target, "garbage.php") {
			return s.backend(w, rq)
		}
		fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", 128<<10)
		_, _ = w.Write(make([]byte, 128<<10))
		s.tick()
		return true
	}
}

// PERF: a server with a smaller body limit answers 413; the stream goes on with a quarter of the
// body on a new connection (20 MiB, 5 MiB, 1.25 MiB) and the upload is measured.
func TestUpload413ShrinksTheBody(t *testing.T) {
	b, s := basic(t)
	base := s.handle
	s.quietOver = 2 << 20
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		if rq.Method == "POST" && rq.Body > 2<<20 {
			_, _ = w.WriteString("HTTP/1.1 413 Request Entity Too Large\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
			return false
		}
		return base(w, rq)
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionUp
	res := b.run(req, true)
	if res.UpBps == nil || res.Reason != "" {
		t.Fatalf("upload not measured: %q %s", res.Reason, res.RawJSON)
	}
	sizes := map[string]bool{}
	for _, rq := range paths(s.requests(), "/backend/empty.php") {
		if rq.Method == "POST" {
			sizes[rq.Header.Get("Content-Length")] = true
		}
	}
	for _, want := range []string{"20971520", "5242880", "1310720"} {
		if !sizes[want] {
			t.Errorf("no upload of %s bytes: %v", want, sizes)
		}
	}
}
