package lite

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

// shared holds the copies of web/'s test data and English texts that tools/webbuild keeps in
// testdata (round 2, finding f): embedded, so the test binary reads no file and runs from any
// folder; webbuild -check fails when a copy differs from web/.
//
//go:embed testdata
var shared embed.FS

// private4, linkLocal6 and unique6 are LAN addresses, built here because a test file names only
// reserved, loopback and unspecified addresses in its texts.
func private4(host byte) netip.Addr { return netip.AddrFrom4([4]byte{192, 168, 1, host}) }
func linkLocal6() netip.Addr        { return netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}) }
func unique6() netip.Addr           { return netip.AddrFrom16([16]byte{0: 0xfd, 1: 0x12, 15: 1}) }

// pipeListener hands the server in-memory connections; no socket is opened.
type pipeListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

type addr string

func (a addr) Network() string { return "tcp" }
func (a addr) String() string  { return string(a) }

type peerConn struct {
	net.Conn
	remote addr
}

func (c peerConn) RemoteAddr() net.Addr { return c.remote }

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, errors.New("listener closed")
	}
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Addr() net.Addr { return addr("192.0.2.1:8080") }

// bed is one server on a fake clock with a fake source.
type bed struct {
	t       *testing.T
	clk     *fake.FakeClock
	srv     *Server
	ln      *pipeListener
	mu      sync.Mutex
	record  []byte
	subs    []chan []byte
	watches atomic.Int64
	stops   atomic.Int64
	notices sync.Map
	results func(before int64, limit int) (ResultPage, error)
}

// fixtureRecord is the status record of web/test/data/record-status.json (the client's answer
// form: its member "record").
func fixtureRecord(t testing.TB) []byte {
	t.Helper()
	raw, err := shared.ReadFile("testdata/data_record-status.json")
	if err != nil {
		t.Fatal(err)
	}
	var wrap struct {
		Record json.RawMessage `json:"record"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil || len(wrap.Record) == 0 {
		t.Fatalf("fixture: %v", err)
	}
	return wrap.Record
}

func newBed(t *testing.T, change func(*Config)) *bed {
	t.Helper()
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	b := &bed{t: t, clk: fake.New(time.Date(2026, 11, 28, 14, 3, 5, 0, time.UTC), nil), record: fixtureRecord(t),
		ln: &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}}
	cfg := Config{Clock: b.clk, UI: u, Auth: openAuth{}, Notice: func(kind string) {
		n, _ := b.notices.LoadOrStore(kind, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
	}}
	cfg.Source = Source{
		Record: func() ([]byte, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.record == nil {
				return nil, errors.New("no record")
			}
			return b.record, nil
		},
		Watch: func() (<-chan []byte, func()) {
			b.watches.Add(1)
			ch := make(chan []byte, 4)
			b.mu.Lock()
			b.subs = append(b.subs, ch)
			b.mu.Unlock()
			return ch, func() { b.stops.Add(1) }
		},
		Outages: func() OutageList {
			return OutageList{Store: "usb", Rows: []OutageRow{{ID: 2, StartTS: 1795871400000, EndTS: 1795871442500, DurationMs: 42500, Cause: "all_targets_lost", Lost: 340}}}
		},
		Results: func(before int64, limit int) (ResultPage, error) { return b.results(before, limit) },
	}
	b.results = func(int64, int) (ResultPage, error) { return ResultPage{}, nil }
	if change != nil {
		change(&cfg)
	}
	if b.srv, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() { _ = b.srv.Serve(b.ln); close(served) }()
	t.Cleanup(func() { b.srv.Close(); <-served })
	return b
}

func (b *bed) noticed(kind string) int64 {
	if n, ok := b.notices.Load(kind); ok {
		return n.(*atomic.Int64).Load()
	}
	return 0
}

// publish gives every open stream a record and makes it the current one.
func (b *bed) publish(raw []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.record = raw
	for _, ch := range b.subs {
		ch <- raw
	}
}

// dial opens a connection from the given peer address; a test that hangs on it is ended by the
// bed's real deadline, which closes the connection.
// clientLimit bounds one test connection: the server answers in milliseconds, so a mutation that
// leaves a connection open (a refusal removed) fails in seconds.
const clientLimit = 10 * time.Second

func (b *bed) dial(from string) net.Conn {
	b.t.Helper()
	client, server := net.Pipe()
	hung := tier.RealDeadline(b.t, clientLimit)
	select {
	case b.ln.ch <- peerConn{Conn: server, remote: addr(from)}:
	case <-hung.Done():
		b.t.Fatal("the server does not accept")
	}
	stop := context.AfterFunc(hung, func() { _ = client.Close() })
	b.t.Cleanup(func() { stop(); _ = client.Close() })
	return client
}

type response struct {
	status int
	header map[string]string
	body   []byte
}

// send writes raw request bytes and reads one answer.
func send(t *testing.T, c net.Conn, br *bufio.Reader, raw string, head bool) response {
	t.Helper()
	// a pipe has no buffer: a server that answers before it has read everything (a refusal)
	// would wait for this write for ever, so it runs beside the read
	go func() { _, _ = io.WriteString(c, raw) }()
	return readResponse(t, br, head)
}

func readResponse(t *testing.T, br *bufio.Reader, head bool) response {
	t.Helper()
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	parts := strings.SplitN(strings.TrimSpace(line), " ", 3)
	r := response{header: map[string]string{}}
	if len(parts) < 2 || parts[0] != "HTTP/1.1" {
		t.Fatalf("status line %q", line)
	}
	r.status, _ = strconv.Atoi(parts[1])
	for {
		h, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("header: %v", err)
		}
		if h = strings.TrimRight(h, "\r\n"); h == "" {
			break
		}
		name, value, _ := strings.Cut(h, ": ")
		r.header[strings.ToLower(name)] = value
	}
	if n, _ := strconv.Atoi(r.header["content-length"]); n > 0 && !head {
		r.body = make([]byte, n)
		if _, err := io.ReadFull(br, r.body); err != nil {
			t.Fatalf("body: %v", err)
		}
	}
	return r
}

// get is one GET on a connection of its own, from a LAN address, with gzip accepted.
func (b *bed) get(target string, headers ...string) response {
	b.t.Helper()
	c := b.dial("127.0.0.1:40000")
	defer func() { _ = c.Close() }()
	raw := "GET " + target + " HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nAccept-Encoding: gzip\r\nConnection: close\r\n"
	for _, h := range headers {
		raw += h + "\r\n"
	}
	return send(b.t, c, bufio.NewReader(c), raw+"\r\n", false)
}

func unzip(t *testing.T, r response) string {
	t.Helper()
	if r.header["content-encoding"] != "gzip" {
		t.Fatalf("not gzip: %v", r.header)
	}
	zr, err := gzip.NewReader(bytes.NewReader(r.body))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// RTWEB-R10, R1: every page address gets the shell (200), an unknown one the same shell with
// 404, never a redirect; the language follows ?lang, then Accept-Language, then English.
func TestShellForPageAddresses(t *testing.T) {
	b := newBed(t, nil)
	for target, want := range map[string]int{"/": 200, "/speed": 200, "/outages": 200, "/speed?before=7": 200,
		"/nothing": 404, "/speed/": 404, "/outages/x": 404, "/index.html": 404} {
		r := b.get(target)
		doc := unzip(t, r)
		if r.status != want || !strings.Contains(doc, `<html lang="en"`) || !strings.HasPrefix(r.header["content-type"], "text/html") {
			t.Errorf("%s: %d %v, want %d and the English shell", target, r.status, r.header, want)
		}
		if r.header["cache-control"] != "no-cache" || r.header["etag"] == "" || !strings.Contains(r.header["vary"], "Accept-Language") || r.header["location"] != "" {
			t.Errorf("%s: headers %v", target, r.header)
		}
	}
	for _, c := range []struct{ target, accept, want string }{
		{"/?lang=hu", "", "hu"}, {"/speed?lang=pt_br", "de", "pt-BR"}, {"/", "de-AT,de;q=0.9,en;q=0.5", "de"},
		{"/", "pt-BR, pt;q=0.8", "pt-BR"}, {"/", "zh-CN", "zh"}, {"/", "xx, *;q=0.1", "en"}, {"/?lang=nope", "fr", "fr"},
		{"/", "en;q=0.1, uk;q=0.9", "uk"}, {"/", "hu;q=0, ro", "ro"},
	} {
		r := b.get(c.target, "Accept-Language: "+c.accept)
		if doc := unzip(t, r); !strings.Contains(doc, `<html lang="`+c.want+`"`) {
			t.Errorf("%s with %q: not the %s shell", c.target, c.accept, c.want)
		}
	}
}

// checkAsset asks for one asset and holds its answer against RTWEB-R3.
func checkAsset(t *testing.T, b *bed, ref string) {
	t.Helper()
	r := b.get(ref)
	if r.status != 200 || r.header["cache-control"] != cacheForever || r.header["etag"] == "" || len(unzip(t, r)) == 0 {
		t.Fatalf("%s: %d %v", ref, r.status, r.header)
	}
	if !strings.Contains(ref, strings.Trim(r.header["etag"], `"`)) {
		t.Errorf("%s: the name does not carry the hash %s", ref, r.header["etag"])
	}
	if csp := r.header["content-security-policy"]; !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") ||
		r.header["x-content-type-options"] != "nosniff" || r.header["x-frame-options"] != "DENY" {
		t.Errorf("%s: security headers %v", ref, r.header)
	}
	again := b.get(ref, "If-None-Match: "+r.header["etag"])
	if again.status != 304 || len(again.body) != 0 || again.header["etag"] != r.header["etag"] {
		t.Errorf("%s: revalidation gave %d", ref, again.status)
	}
	if other := b.get(ref, `If-None-Match: "000000000000"`); other.status != 200 {
		t.Errorf("%s: another tag gave %d", ref, other.status)
	}
}

var assetRef = regexp.MustCompile(`/assets/[A-Za-z0-9_.]+`)

// RTWEB-R3: assets have a content hash in their name, are served compressed with a long cache
// life and a strong ETag, and answer 304 to a matching If-None-Match; every answer carries the
// security headers; a client without gzip gets 406 (parity table).
func TestAssets(t *testing.T) {
	b := newBed(t, nil)
	refs := assetRef.FindAllString(unzip(t, b.get("/")), -1)
	if len(refs) < 6 {
		t.Fatalf("the shell names %d assets", len(refs))
	}
	for _, ref := range refs {
		checkAsset(t, b, ref)
	}
	if r := b.get("/assets/shell.000000000000.js"); r.status != 404 || !strings.Contains(string(r.body), `"key":"error.not_found"`) {
		t.Errorf("unknown asset: %d %s", r.status, r.body)
	}
	c := b.dial("127.0.0.1:40001")
	if r := send(t, c, bufio.NewReader(c), "GET "+refs[0]+" HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n", false); r.status != 406 {
		t.Errorf("without gzip: %d, want 406", r.status)
	}
}

// RTWEB-R7: /api/status gives every topic from the daemon's record; values the record does not
// carry are absent.
func TestStatusTopics(t *testing.T) {
	b := newBed(t, nil)
	r := b.get("/api/status")
	if r.status != 200 || r.header["cache-control"] != "no-store" || r.header["content-type"] != "application/json" {
		t.Fatalf("%d %v", r.status, r.header)
	}
	var got struct {
		Topics map[string]json.RawMessage `json:"topics"`
	}
	if err := json.Unmarshal(r.body, &got); err != nil {
		t.Fatal(err)
	}
	// the same values the page modules are tested on (web/test/ui.test.mjs)
	topicsRaw, err := shared.ReadFile("testdata/data_topics.json")
	if err != nil {
		t.Fatal(err)
	}
	var topics map[string]json.RawMessage
	if err := json.Unmarshal(topicsRaw, &topics); err != nil || len(topics) != len(Topics()) {
		t.Fatalf("topics.json: %d topics, %v", len(topics), err)
	}
	want := map[string]string{}
	for topic, value := range topics {
		var compact bytes.Buffer
		if err := json.Compact(&compact, value); err != nil {
			t.Fatal(err)
		}
		want[topic] = compact.String()
	}
	for topic, w := range want {
		if string(got.Topics[topic]) != w {
			t.Errorf("%s:\n got %s\nwant %s", topic, got.Topics[topic], w)
		}
	}
	b.mu.Lock()
	b.record = nil
	b.mu.Unlock()
	if r := b.get("/api/status"); r.status != 503 || !strings.Contains(string(r.body), `"key":"error.unavailable"`) {
		t.Errorf("without a record: %d %s", r.status, r.body)
	}
}

// RTWEB-R4 (paged on the box): limit and before are checked, passed on, and a failing store is 503.
func TestResultsPaging(t *testing.T) {
	b := newBed(t, nil)
	var gotBefore int64
	var gotLimit int
	down := int64(5)
	b.results = func(before int64, limit int) (ResultPage, error) {
		gotBefore, gotLimit = before, limit
		return ResultPage{Rows: []ResultRow{{ID: 9, TS: 1, Status: "ok", DownBps: &down}}, More: true}, nil
	}
	if r := b.get("/api/speed/results"); r.status != 200 || gotBefore != 0 || gotLimit != defaultLimit ||
		string(r.body) != `{"rows":[{"id":9,"ts":1,"status":"ok","down_bps":5}],"more":true}` {
		t.Errorf("default page: %d %s (before %d limit %d)", r.status, r.body, gotBefore, gotLimit)
	}
	if r := b.get("/api/speed/results?limit=50&before=41"); r.status != 200 || gotBefore != 41 || gotLimit != 50 {
		t.Errorf("limit 50 before 41: %d (before %d limit %d)", r.status, gotBefore, gotLimit)
	}
	for _, q := range []string{"limit=0", "limit=51", "limit=x", "limit=", "before=0", "before=x", "limit=1&limit=2",
		"before=99999999999999999999", "a=1&b=2&c=3&d=4&e=5", "limit=-1", "limit=1;before=2"} {
		if r := b.get("/api/speed/results?" + q); r.status != 400 {
			t.Errorf("%s: %d, want 400", q, r.status)
		}
	}
	b.results = func(int64, int) (ResultPage, error) { return ResultPage{}, errors.New("stick gone") }
	if r := b.get("/api/speed/results"); r.status != 503 || strings.Contains(string(r.body), "stick") {
		t.Errorf("failing store: %d %s", r.status, r.body)
	}
	b.results = func(int64, int) (ResultPage, error) { return ResultPage{}, nil }
	if r := b.get("/api/speed/results"); string(r.body) != `{"rows":[],"more":false}` {
		t.Errorf("no rows: %s", r.body)
	}
	if r := b.get("/api/outages"); r.status != 200 || !strings.Contains(string(r.body), `"store":"usb","rows":[{"id":2,`) {
		t.Errorf("outages: %d %s", r.status, r.body)
	}
}

// keep-alive and HEAD: several requests on one connection, HEAD without a body.
func TestKeepAliveAndHead(t *testing.T) {
	b := newBed(t, nil)
	c := b.dial("127.0.0.1:40003")
	br := bufio.NewReader(c)
	req := "GET /api/status HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n"
	for i := range 3 {
		if r := send(t, c, br, req, false); r.status != 200 || r.header["connection"] != "" {
			t.Fatalf("request %d: %d %v", i, r.status, r.header)
		}
	}
	r := send(t, c, br, "HEAD / HTTP/1.1\r\nHost: 127.0.0.1\r\nAccept-Encoding: gzip\r\n\r\n", true)
	if n, _ := strconv.Atoi(r.header["content-length"]); r.status != 200 || n == 0 {
		t.Fatalf("HEAD: %d %v", r.status, r.header)
	}
	if r := send(t, c, br, "GET /api/status HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n", false); r.status != 200 || r.header["connection"] != "close" {
		t.Fatalf("after HEAD: %d %v", r.status, r.header)
	}
	if _, err := br.ReadByte(); err == nil {
		t.Error("the connection stays open after HTTP/1.0")
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	hung := tier.RealDeadline(t, 30*time.Second)
	for !ok() {
		select {
		case <-hung.Done():
			t.Fatalf("timed out waiting for %s", what)
		default:
			runtime.Gosched()
		}
	}
}

// Resource bounds: connections over the bound get a short 503; an idle connection is closed by
// the timer.
func TestConnectionBoundAndIdleTimer(t *testing.T) {
	b := newBed(t, func(c *Config) { c.MaxConns = 2 })
	first, second := b.dial("127.0.0.1:1"), b.dial("127.0.0.1:1")
	waitFor(t, "two connections", func() bool { n, _ := b.srv.Conns(); return n == 2 })
	third := b.dial("127.0.0.1:1")
	if r := readResponse(t, bufio.NewReader(third), false); r.status != 503 || r.header["retry-after"] != "2" {
		t.Errorf("third connection: %d %v", r.status, r.header)
	}
	if b.noticed(NoticeBusy) != 1 {
		t.Errorf("busy counted %d", b.noticed(NoticeBusy))
	}
	_, _ = io.WriteString(second, "GET / HT") // half a request, then silence
	b.clk.Advance(idleTimeout + time.Second)
	for _, c := range []net.Conn{first, second} {
		if buf, err := io.ReadAll(c); err != nil || len(buf) != 0 {
			t.Errorf("idle connection: %q %v", buf, err)
		}
	}
	waitFor(t, "no connection", func() bool { n, _ := b.srv.Conns(); return n == 0 })
}

// A panic in a source ends that connection only, is counted, and the server goes on.
func TestPanicIsContained(t *testing.T) {
	b := newBed(t, nil)
	b.results = func(int64, int) (ResultPage, error) { panic("boom") }
	c := b.dial("127.0.0.1:40005")
	_, _ = io.WriteString(c, "GET /api/speed/results HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	if buf, _ := io.ReadAll(c); strings.Contains(string(buf), "boom") {
		t.Errorf("the panic text reached the client: %q", buf)
	}
	waitFor(t, "the panic to be counted", func() bool { return b.noticed(NoticePanic) == 1 })
	if r := b.get("/api/status"); r.status != 200 {
		t.Errorf("after a panic: %d", r.status)
	}
}

// Every error key the server can answer with has a text in the catalog.
func TestErrorKeysHaveTexts(t *testing.T) {
	raw, err := shared.ReadFile("testdata/i18n_en.json")
	if err != nil {
		t.Fatal(err)
	}
	var texts map[string]string
	if err := json.Unmarshal(raw, &texts); err != nil {
		t.Fatal(err)
	}
	for _, key := range ErrorKeys() {
		if texts[key] == "" {
			t.Errorf("no text for %s", key)
		}
	}
}
