package login_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/ui"
)

// End to end: the real login behind the real server, over in-memory connections (no socket).

type pipeConn struct {
	net.Conn
	remote net.Addr
}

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

type e2e struct {
	t   *testing.T
	clk *fake.FakeClock
	ln  *pipeListener
}

func counting() func([]byte) error {
	var n byte
	return func(p []byte) error {
		n++
		for i := range p {
			p[i] = n ^ byte(i)
		}
		return nil
	}
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	clk := fake.New(time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil)
	path := filepath.Join(t.TempDir(), "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	h, err := login.NewHash([]byte("correct horse battery"), 10000, counting())
	if err != nil {
		t.Fatal(err)
	}
	if err := login.WriteFile(path, h.Format(), own); err != nil {
		t.Fatal(err)
	}
	l, err := login.New(login.Config{Clock: clk, Path: path, Owner: own, Random: counting()})
	if err != nil {
		t.Fatal(err)
	}
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	record := []byte(`{"schema":"nmb-status/1","state":"ok","details":{}}`)
	srv, err := lite.New(lite.Config{Clock: clk, UI: u, Auth: l, Source: lite.Source{
		Record: func() ([]byte, error) { return record, nil },
		Watch:  func() (<-chan []byte, func()) { return make(chan []byte), func() {} },
	}})
	if err != nil {
		t.Fatal(err)
	}
	ln := &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}
	served := make(chan struct{})
	go func() { _ = srv.Serve(ln); close(served) }()
	t.Cleanup(func() { srv.Close(); <-served })
	return &e2e{t: t, clk: clk, ln: ln}
}

// do sends one request and reads the answer with net/http's reader (test binary only).
func (e *e2e) do(method, target, body string, headers ...string) *http.Response {
	e.t.Helper()
	client, server := net.Pipe()
	e.t.Cleanup(func() { _ = client.Close() })
	stop := context.AfterFunc(tier.RealDeadline(e.t, 10*time.Second), func() { _ = client.Close() })
	e.t.Cleanup(func() { stop() })
	e.ln.ch <- pipeConn{Conn: server, remote: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 20), Port: 40000}}
	raw := method + " " + target + " HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nAccept-Encoding: gzip\r\nConnection: close\r\n"
	for _, h := range headers {
		raw += h + "\r\n"
	}
	if method == "POST" {
		raw += "Origin: http://127.0.0.1:8080\r\n"
	}
	if body != "" {
		raw += "Content-Type: application/x-www-form-urlencoded\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n"
	}
	go func() { _, _ = io.WriteString(client, raw+"\r\n"+body) }()
	r, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, target, err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(b)))
	return r
}

// want fails the test when an answer's status is not the one wanted.
func (e *e2e) want(what string, r *http.Response, status int) {
	e.t.Helper()
	if r.StatusCode != status {
		e.t.Fatalf("%s: %d, want %d", what, r.StatusCode, status)
	}
}

// login logs in with the right password and returns the cookie's token.
func (e *e2e) login() string {
	e.t.Helper()
	e.clk.Advance(time.Second)
	r := e.do("POST", "/api/login", "password=correct+horse+battery")
	e.want("login", r, 204)
	c := r.Header.Get("Set-Cookie")
	tok, _, _ := strings.Cut(strings.TrimPrefix(c, "nmb_s="), ";")
	if len(tok) != 64 || !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "SameSite=Strict") || strings.Contains(c, "Secure") {
		e.t.Fatalf("cookie %q", c)
	}
	return tok
}

func TestEndToEnd(t *testing.T) {
	e := newE2E(t)
	e.want("status without a session", e.do("GET", "/api/status", ""), 401)
	e.want("stream without a session", e.do("GET", "/api/stream?topics=line", ""), 401)
	e.want("login page", e.do("GET", "/login", ""), 200)
	tok := e.login()
	if r := e.do("GET", "/api/status", "", "Cookie: nmb_s="+tok); r.StatusCode != 200 {
		t.Fatalf("status with the session: %d", r.StatusCode)
	}
	// a forged cookie: one hex digit changed
	forged := tok[:63] + "0"
	if tok[63] == '0' {
		forged = tok[:63] + "1"
	}
	if r := e.do("GET", "/api/status", "", "Cookie: nmb_s="+forged); r.StatusCode != 401 {
		t.Fatalf("forged cookie: %d", r.StatusCode)
	}
	// brute force: after three failures the fourth is locked, the right password included
	for i := range 3 {
		e.clk.Advance(time.Second)
		if r := e.do("POST", "/api/login", "password=wrong+password+"+strconv.Itoa(i)); r.StatusCode != 401 {
			t.Fatalf("failure %d: %d", i, r.StatusCode)
		}
	}
	e.clk.Advance(time.Second)
	r := e.do("POST", "/api/login", "password=correct+horse+battery")
	if r.StatusCode != 429 || r.Header.Get("Retry-After") == "" || r.Header.Get("Set-Cookie") != "" {
		t.Fatalf("locked: %d %v", r.StatusCode, r.Header)
	}
	// logout ends the session
	// (package RT-WEB-2, R5: the logout takes no body; one is refused and ends nothing)
	if r := e.do("POST", "/api/logout", "x", "Cookie: nmb_s="+tok); r.StatusCode != 400 {
		t.Fatalf("logout with a body: %d", r.StatusCode)
	}
	if r := e.do("POST", "/api/logout", "", "Cookie: nmb_s="+tok); r.StatusCode != 204 {
		t.Fatalf("logout: %d", r.StatusCode)
	}
	if r := e.do("GET", "/api/status", "", "Cookie: nmb_s="+tok); r.StatusCode != 401 {
		t.Fatalf("after logout: %d", r.StatusCode)
	}
}
