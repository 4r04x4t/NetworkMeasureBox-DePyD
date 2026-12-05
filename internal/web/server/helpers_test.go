//go:build !router

package server_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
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
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

// The test bed: the real server and the real login over in-memory connections (no socket), on
// the fake clock. Every test speaks HTTP to it (KF-0388: behaviour only, no source reading).

const (
	password   = "correct horse battery"
	loopback   = "127.0.0.1:80"
	client     = "127.0.0.1:40000"
	untrusted  = "192.0.2.1:80"   // a local address that is not the loopback
	farClient  = "198.51.100.7:5" // a client on that network
	hashRounds = 10000
)

type pipeConn struct {
	net.Conn
	local, remote net.Addr
}

func (c pipeConn) LocalAddr() net.Addr  { return c.local }
func (c pipeConn) RemoteAddr() net.Addr { return c.remote }

type pipeListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

func tcpAddr(s string) net.Addr { return net.TCPAddrFromAddrPort(netip.MustParseAddrPort(s)) }

func trustEverything(netip.AddrPort) server.Network { return server.NetTrusted }

// trustOf is a made-up trust source: the loopback is trusted, 192.0.2.1 is an uplink that is
// not, and it knows nothing about any other address.
func trustOf(local netip.AddrPort) server.Network {
	switch {
	case local.Addr().IsLoopback():
		return server.NetTrusted
	case local.Addr() == netip.MustParseAddr("192.0.2.1"):
		return server.NetUntrusted
	}
	return server.NetUnknown
}

func loadUI(t *testing.T) *ui.UI {
	t.Helper()
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// hangGuard is a test's one real-time guard: it only fails a test that hangs, and is never a
// pass condition. One guard spans the whole test (a guard made per wait would outlive its wait
// and fail a slow but healthy test, and a guard per connection would close the connections of
// a long test under load).
const hangGuard = 120 * time.Second

var guards sync.Map // testing.TB -> context.Context

func guard(t testing.TB) context.Context {
	if g, ok := guards.Load(t); ok {
		return g.(context.Context)
	}
	g, loaded := guards.LoadOrStore(t, tier.RealDeadline(t, hangGuard))
	if !loaded {
		t.Cleanup(func() { guards.Delete(t) })
	}
	return g.(context.Context)
}

// waitFor yields until cond holds; the test's hang guard only fails a hung test.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	ctx := guard(t)
	for !cond() {
		if ctx.Err() != nil {
			buf := make([]byte, 8<<20)
			t.Logf("goroutines when the guard fired:\n%s", buf[:runtime.Stack(buf, true)])
			t.Fatalf("not reached: %s", what)
		}
		runtime.Gosched()
	}
}

// newBedTimed is newBed with a short header timer (net/http's own timer runs on real time).
func newBedTimed(t *testing.T, header time.Duration) *bed {
	t.Helper()
	return newBedTuned(t, nil, func(s *server.Server) { server.SetHeaderTimeout(s, header) })
}

// newBed makes a server; edit may change its Config, routes are registered before it serves.
func newBed(t *testing.T, edit func(*server.Config), routes ...server.Route) *bed {
	t.Helper()
	return newBedTuned(t, edit, nil, routes...)
}

// counting is a made-up random source: different bytes on every call, the same in every run.
func counting() func([]byte) error {
	var n atomic.Uint64
	return func(p []byte) error {
		var seed [8]byte
		binary.BigEndian.PutUint64(seed[:], n.Add(1))
		for len(p) > 0 {
			sum := sha256.Sum256(seed[:])
			p = p[copy(p, sum[:]):]
			seed[0]++
		}
		return nil
	}
}

type bed struct {
	t         *testing.T
	clk       *fake.FakeClock
	srv       *server.Server
	ln        *pipeListener
	login     *login.General
	loginPath string // root's file
	ownPath   string // the daemon's own file
	health    atomic.Value
	public    atomic.Bool
	// publicRefused: PublicPeer says no (a WAN or VPN client, SMALLGAPS d)
	publicRefused atomic.Bool
	first         atomic.Bool
	notices       sync.Map
	mu            sync.Mutex
	refusals      [][]byte // every answer that was not 2xx, as received
}

func newBedTuned(t *testing.T, edit func(*server.Config), tune func(*server.Server), routes ...server.Route) *bed {
	t.Helper()
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), nil)}
	b.health.Store(server.HealthOK)
	dir := t.TempDir()
	b.loginPath, b.ownPath = filepath.Join(dir, "web-login"), filepath.Join(dir, "own-web-login")
	b.setPassword(password)
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	l, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: b.clk, Path: b.loginPath, Owner: own, Random: counting()},
		OwnPath: b.ownPath, OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	l.SetIterations(hashRounds)
	b.login = l
	cfg := server.Config{Clock: b.clk, UI: loadUI(t), Auth: l, Getuid: func() int { return 1000 },
		Health:         func() string { return b.health.Load().(string) },
		PublicResults:  b.public.Load,
		PublicPeer:     func(p netip.Addr, _ netip.AddrPort) bool { return !b.publicRefused.Load() },
		FirstStartOpen: b.first.Load,
		Notice: func(kind string) {
			n, _ := b.notices.LoadOrStore(kind, new(atomic.Int64))
			n.(*atomic.Int64).Add(1)
		}}
	if edit != nil {
		edit(&cfg)
	}
	if b.srv, err = server.New(cfg); err != nil {
		t.Fatal(err)
	}
	if tune != nil {
		tune(b.srv)
	}
	for _, rt := range routes {
		if err := b.srv.Register(rt); err != nil {
			t.Fatal(err)
		}
	}
	b.ln = &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}
	served := make(chan error, 1)
	go func() { served <- b.srv.Serve(b.ln) }()
	t.Cleanup(func() {
		b.srv.Close()
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
		b.noSecretInRefusals()
	})
	return b
}

func (b *bed) setPassword(pw string) {
	b.t.Helper()
	h, err := login.NewHash([]byte(pw), hashRounds, counting())
	if err != nil {
		b.t.Fatal(err)
	}
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	if err := login.WriteFile(b.loginPath, h.Format(), own); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bed) noticed(kind string) int64 {
	n, ok := b.notices.Load(kind)
	if !ok {
		return 0
	}
	return n.(*atomic.Int64).Load()
}

// dial opens a connection as the server sees it: its local and the client's address.
func (b *bed) dial(local, remote string) net.Conn {
	b.t.Helper()
	c, s := net.Pipe()
	b.t.Cleanup(func() { _ = c.Close() })
	stop := context.AfterFunc(guard(b.t), func() { _ = c.Close() })
	b.t.Cleanup(func() { stop() })
	select {
	case b.ln.ch <- pipeConn{Conn: s, local: tcpAddr(local), remote: tcpAddr(remote)}:
	case <-b.ln.done:
		b.t.Fatal("the listener is closed")
	}
	return c
}

// req is one request; the zero value of a field is its usual value.
type req struct {
	method, target, body string
	headers              []string // whole "Name: value" lines
	local, remote        string
	host                 string
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

// errorOf is the error object of an answer ({} when the body is none).
func (a answer) errorOf(t *testing.T) server.Error {
	t.Helper()
	var doc struct {
		Error server.Error `json:"error"`
	}
	if err := json.Unmarshal(a.body, &doc); err != nil {
		t.Fatalf("status %d: the body is no error object: %v: %q", a.status, err, a.body)
	}
	return doc.Error
}

func rawRequest(r req) string {
	if r.method == "" {
		r.method = "GET"
	}
	if r.host == "" {
		r.host = "localhost"
	}
	raw := r.method + " " + r.target + " HTTP/1.1\r\nHost: " + r.host + "\r\n"
	hasType := false
	for _, h := range r.headers {
		raw += h + "\r\n"
		hasType = hasType || strings.HasPrefix(strings.ToLower(h), "content-type:")
	}
	if r.body != "" && !hasType {
		raw += "Content-Type: application/json\r\n"
	}
	if (r.body != "" || r.method == "POST") && !strings.Contains(raw, "Transfer-Encoding:") {
		raw += "Content-Length: " + strconv.Itoa(len(r.body)) + "\r\n"
	}
	return raw + "\r\n" + r.body
}

// do sends one request on its own connection and reads the answer.
func (b *bed) do(r req) answer {
	b.t.Helper()
	if r.local == "" {
		r.local = loopback
	}
	if r.remote == "" {
		r.remote = client
	}
	r.headers = append(r.headers, "Connection: close")
	c := b.dial(r.local, r.remote)
	defer func() { _ = c.Close() }()
	return b.exchange(c, bufio.NewReader(c), r)
}

// exchange writes a request on an open connection and reads its answer.
func (b *bed) exchange(c net.Conn, br *bufio.Reader, r req) answer {
	b.t.Helper()
	raw := rawRequest(r)
	go func() { _, _ = io.WriteString(c, raw) }()
	method := r.method
	if method == "" {
		method = "GET"
	}
	resp, err := http.ReadResponse(br, &http.Request{Method: method})
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, r.target, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	a := answer{status: resp.StatusCode, header: resp.Header, body: body}
	if a.status >= 300 {
		var dump bytes.Buffer
		_ = resp.Header.Write(&dump)
		dump.Write(body)
		b.mu.Lock()
		b.refusals = append(b.refusals, dump.Bytes())
		b.mu.Unlock()
	}
	return a
}

func (b *bed) get(target string, headers ...string) answer {
	b.t.Helper()
	return b.do(req{target: target, headers: headers})
}

func (b *bed) post(target, body string, headers ...string) answer {
	b.t.Helper()
	return b.do(req{method: "POST", target: target, body: body, headers: headers})
}

// session is a logged-in browser: its cookie and CSRF token.
type session struct {
	cookie, csrf string
}

func (s session) headers() []string {
	return []string{"Cookie: nmb_sid=" + s.cookie, "X-NMB-CSRF: " + s.csrf}
}

// signIn logs in with the right password.
func (b *bed) signIn() session {
	b.t.Helper()
	b.clk.Advance(time.Second) // the login package spaces password checks by a second
	a := b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	if a.status != 200 {
		b.t.Fatalf("login: %d %s", a.status, a.body)
	}
	var out struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(a.body, &out); err != nil {
		b.t.Fatal(err)
	}
	value, _, _ := strings.Cut(strings.TrimPrefix(a.header.Get("Set-Cookie"), "nmb_sid="), ";")
	if len(value) != 43 || len(out.CSRF) != 43 {
		b.t.Fatalf("cookie %d chars, csrf %d chars", len(value), len(out.CSRF))
	}
	return session{cookie: value, csrf: out.CSRF}
}

// noSecretInRefusals: no refusal the test saw carries the password (brief section 6).
func (b *bed) noSecretInRefusals() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, raw := range b.refusals {
		if bytes.Contains(raw, []byte(password)) {
			b.t.Errorf("a refusal carries the password: %q", raw)
		}
	}
}

func want(t *testing.T, what string, a answer, status int, code string) {
	t.Helper()
	if a.status != status {
		t.Fatalf("%s: status %d, want %d (%s)", what, a.status, status, a.body)
	}
	if code == "" {
		return
	}
	if got := a.errorOf(t).Code; got != code {
		t.Fatalf("%s: code %q, want %q", what, got, code)
	}
}

func gunzipBody(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// echo is a made-up route of another area: it counts its runs and answers what it was given.
type echo struct{ runs atomic.Int64 }

func (e *echo) route(id, method, pattern string, role server.Role, rate string) server.Route {
	return server.Route{ID: id, Method: method, Pattern: pattern, Role: role, Rate: rate,
		Handler: func(r *server.Request) server.Answer {
			e.runs.Add(1)
			return server.Answer{Body: map[string]any{"route": r.RouteID, "session": r.Session, "path": r.Path}}
		}}
}
