//go:build !router

package server_test

import (
	"bufio"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/web/server"
)

// REQ-RM-0032, REQ-RM-1431: net/http with keep-alive: two requests on one connection.
func TestKeepAlive(t *testing.T) {
	b := newBed(t, nil)
	c := b.dial(loopback, client)
	br := bufio.NewReader(c)
	for i := range 3 {
		a := b.exchange(c, br, req{target: "/api/health"})
		want(t, "request on the same connection", a, 200, "")
		if a.header.Get("Connection") == "close" {
			t.Fatalf("request %d: the server closes the connection", i)
		}
	}
	if n := b.srv.OpenConns(); n != 1 {
		t.Fatalf("%d open connections, want 1", n)
	}
}

func securityHeaderWants() map[string]string {
	return map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"Referrer-Policy":              "same-origin",
		"X-Frame-Options":              "DENY",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=()",
	}
}

// REQ-RM-1081: the security headers are on every answer, a refusal as much as a page; HTML
// carries the page policy, an API answer loads nothing and is never stored.
func TestHeadersOnEveryAnswer(t *testing.T) {
	b := newBed(t, nil)
	s := b.signIn()
	answers := map[string]answer{
		"shell":       b.get("/"),
		"404 page":    b.get("/no/such/page"),
		"api 404":     b.get("/api/nothing"),
		"405":         b.do(req{method: "PUT", target: "/api/health"}),
		"401":         b.post("/api/auth/logout", ""),
		"421":         b.do(req{target: "/api/health", host: "evil.example"}),
		"403 network": b.do(req{target: "/api/health", local: untrusted, remote: farClient, host: "192.0.2.1"}),
		"session":     b.get("/api/auth/session", "Cookie: nmb_sid="+s.cookie),
		"health":      b.get("/api/health"),
		"400":         b.post("/api/auth/login", `{"username":1}`),
	}
	for name, a := range answers {
		for h, v := range securityHeaderWants() {
			if a.header.Get(h) != v {
				t.Errorf("%s: %s is %q, want %q", name, h, a.header.Get(h), v)
			}
		}
		csp := a.header.Get("Content-Security-Policy")
		isAPI := strings.HasPrefix(a.header.Get("Content-Type"), "application/json")
		switch {
		case isAPI && (a.header.Get("Cache-Control") != "no-store" || !strings.Contains(csp, "default-src 'none'")):
			t.Errorf("%s: API answer with Cache-Control %q, CSP %q", name, a.header.Get("Cache-Control"), csp)
		case !strings.Contains(csp, "frame-ancestors 'none'"):
			t.Errorf("%s: CSP %q", name, csp)
		}
	}
	if csp := answers["shell"].header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") {
		t.Errorf("shell CSP %q", csp)
	}
}

// F-04e 4.5 (DNS rebinding): a Host that does not name the box is 421.
func TestHostCheck421(t *testing.T) {
	names := []string{"box.test", "Box.local", "192.0.2.9", "2001:db8::9"}
	b := newBed(t, func(c *server.Config) { c.Names = func() []string { return names } })
	good := []string{"localhost", "LOCALHOST:8080", "127.0.0.1", "127.0.0.1:80", "[::1]", "[::1]:8080", "box.test",
		"box.local", "box.test.", "192.0.2.9:80", "[2001:db8::9]"}
	for _, h := range good {
		want(t, "Host "+h, b.do(req{target: "/api/health", host: h}), 200, "")
	}
	bad := []string{"evil.example", "box.test.evil.example", "192.0.2.10", "localhost:port", "localhost:999999", "::1",
		"[::1", "[::1]x", "[127.0.0.1]", "[2001:db8::9%25eth0]", "2001:db8::9", "192.0.2.9.", "127.0.0.1."}
	for _, h := range bad {
		want(t, "Host "+h, b.do(req{target: "/api/health", host: h}), 421, server.CodeHost)
		a := b.do(req{target: "/", host: h})
		if a.status != 421 || !strings.Contains(string(a.body), `data-code="host"`) {
			t.Fatalf("Host %s on a page: %d %s", h, a.status, a.body)
		}
	}
}

// The address a connection arrived on is one of the box's own: it is allowed as Host without
// being listed, another address is not.
func TestHostArrivalAddress(t *testing.T) {
	trustAll := func(c *server.Config) { c.Trust = trustEverything }
	b := newBed(t, trustAll)
	want(t, "own address", b.do(req{target: "/api/health", local: untrusted, remote: farClient, host: "192.0.2.1"}), 200, "")
	want(t, "other address", b.do(req{target: "/api/health", local: untrusted, remote: farClient, host: "192.0.2.2"}), 421, server.CodeHost)
}

// F-04e 4.1 rule 2: only GET, HEAD and POST are routed; OPTIONS is 405 too (no CORS).
func TestOptions405(t *testing.T) {
	b := newBed(t, nil)
	for _, m := range []string{"OPTIONS", "PUT", "DELETE", "PATCH"} {
		a := b.do(req{method: m, target: "/api/health"})
		want(t, m+" health", a, 405, server.CodeMethodNotAllowed)
		if a.header.Get("Allow") != "GET, HEAD" || a.header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s: headers %v", m, a.header)
		}
		a = b.do(req{method: m, target: "/api/auth/login"})
		want(t, m+" login", a, 405, server.CodeMethodNotAllowed)
		if a.header.Get("Allow") != "POST" {
			t.Fatalf("%s login: Allow %q", m, a.header.Get("Allow"))
		}
		if a = b.do(req{method: m, target: "/speed"}); a.status != 405 || a.header.Get("Allow") != "GET, HEAD" {
			t.Fatalf("%s on a page: %d %v", m, a.status, a.header)
		}
	}
	want(t, "GET on a POST route", b.get("/api/auth/login"), 405, server.CodeMethodNotAllowed)
	a := b.do(req{method: "HEAD", target: "/api/health"})
	if a.status != 200 || len(a.body) != 0 || a.header.Get("Content-Length") == "" {
		t.Fatalf("HEAD: %d %q %v", a.status, a.body, a.header)
	}
}

// F-04e 4.17 health; 4.8: "failed" is 503 with its own body, and an unknown state is never good.
func TestHealth503(t *testing.T) {
	b := newBed(t, nil)
	for state, status := range map[string]int{"ok": 200, "degraded": 200, "starting": 200, "failed": 503} {
		b.health.Store(state)
		a := b.get("/api/health")
		if a.status != status || string(a.body) != `{"state":"`+state+`"}` {
			t.Fatalf("%s: %d %s", state, a.status, a.body)
		}
	}
	b.health.Store("fine, really")
	if a := b.get("/api/health"); a.status != 503 || string(a.body) != `{"state":"failed"}` {
		t.Fatalf("unknown state: %d %s", a.status, a.body)
	}
}

// KF-0083, REQ-RM-1211: the web server is never made as root.
func TestRefusesRoot(t *testing.T) {
	b := newBed(t, nil)
	cfg := server.Config{Clock: b.clk, Auth: b.login, Health: func() string { return "ok" }, UI: loadUI(t)}
	cfg.Getuid = func() int { return 0 }
	if _, err := server.New(cfg); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("made as root: %v", err)
	}
	cfg.Getuid = func() int { return 372 }
	if _, err := server.New(cfg); err != nil {
		t.Fatalf("refused as a service user: %v", err)
	}
}

type errListener struct{ net.Listener }

// fakeListen answers each address with the error listed for it, or a listener.
func fakeListen(errs map[string]error, calls *[]string) server.ListenFunc {
	return func(network, address string) (net.Listener, error) {
		*calls = append(*calls, network+" "+address)
		if err := errs[address]; err != nil {
			return nil, &net.OpError{Op: "listen", Net: network, Err: &osSyscallError{err}}
		}
		return errListener{}, nil
	}
}

type osSyscallError struct{ err error }

func (e *osSyscallError) Error() string { return "bind: " + e.err.Error() }
func (e *osSyscallError) Unwrap() error { return e.err }

// REQ-RM-0034, REQ-RE-0106, KF-0061: port 80 without the right to bind it becomes 8080.
func TestBindFallbackPort(t *testing.T) {
	var calls []string
	bound, err := server.Listen(fakeListen(map[string]error{"0.0.0.0:80": syscall.EACCES}, &calls), "0.0.0.0", 80)
	if err != nil || bound.Port != 8080 || !bound.PortFallback || bound.HostFallback || bound.Host != "0.0.0.0" || bound.Listener == nil {
		t.Fatalf("bound %+v, %v", bound, err)
	}
	if strings.Join(calls, "|") != "tcp 0.0.0.0:80|tcp 0.0.0.0:8080" {
		t.Fatalf("calls %v", calls)
	}
	// a port of 1024 or more has no fallback, and neither has a port that is in use
	calls = nil
	if _, err = server.Listen(fakeListen(map[string]error{"0.0.0.0:3000": syscall.EACCES}, &calls), "0.0.0.0", 3000); err == nil || len(calls) != 1 {
		t.Fatalf("EACCES on 3000: %v, calls %v", err, calls)
	}
	_, err = server.Listen(fakeListen(map[string]error{"0.0.0.0:80": syscall.EADDRINUSE}, &calls), "0.0.0.0", 80)
	if err == nil || strings.Contains(err.Error(), "0.0.0.0") {
		t.Fatalf("EADDRINUSE: %v", err)
	}
}

// REQ-RE-0230, REQ-CL-0434, KF-0061: an address that cannot be bound becomes all addresses.
func TestBindFallbackHost(t *testing.T) {
	var calls []string
	errs := map[string]error{"192.0.2.77:80": syscall.EADDRNOTAVAIL}
	bound, err := server.Listen(fakeListen(errs, &calls), "192.0.2.77", 80)
	if err != nil || bound.Host != "" || bound.Port != 80 || !bound.HostFallback || bound.PortFallback {
		t.Fatalf("bound %+v, %v", bound, err)
	}
	if strings.Join(calls, "|") != "tcp 192.0.2.77:80|tcp :80" {
		t.Fatalf("calls %v", calls)
	}
	// both at once, and a host that is no address is never resolved
	calls = nil
	errs = map[string]error{"192.0.2.77:80": syscall.EACCES, "192.0.2.77:8080": syscall.EADDRNOTAVAIL}
	bound, err = server.Listen(fakeListen(errs, &calls), "192.0.2.77", 80)
	if err != nil || bound.Host != "" || bound.Port != 8080 || !bound.HostFallback || !bound.PortFallback {
		t.Fatalf("both: %+v, %v", bound, err)
	}
	calls = nil
	bound, err = server.Listen(fakeListen(nil, &calls), "box.test", 8080)
	if err != nil || !bound.HostFallback || strings.Join(calls, "|") != "tcp :8080" {
		t.Fatalf("a name as host: %+v, %v, calls %v", bound, err, calls)
	}
}

// REQ-RM-0034 "never written back": Listen takes values and a listen function and nothing it
// could write a setting through; what was asked stays with the caller, the fallback is only
// in the result.
func TestFallbackNotSaved(t *testing.T) {
	host, port := "192.0.2.77", 80
	var calls []string
	errs := map[string]error{"192.0.2.77:80": syscall.EACCES, "192.0.2.77:8080": syscall.EADDRNOTAVAIL}
	bound, err := server.Listen(fakeListen(errs, &calls), host, port)
	if err != nil || host != "192.0.2.77" || port != 80 {
		t.Fatalf("%v %s %d", err, host, port)
	}
	if bound.Host == host || bound.Port == port || !bound.HostFallback || !bound.PortFallback {
		t.Fatalf("the result does not carry the run-time facts: %+v", bound)
	}
	if _, err := server.Listen(nil, host, port); err == nil {
		t.Fatal("no listen function accepted")
	}
	if _, err := server.Listen(fakeListen(nil, &calls), host, 70000); err == nil {
		t.Fatal("port 70000 accepted")
	}
}

// KF-0273, KF-0278: at most 16 connections of one address and 64 in all; one over gets a
// fixed 503 "overloaded" and is closed, and a closed connection gives its place back.
func TestConnLimits(t *testing.T) {
	b := newBed(t, nil)
	var held []net.Conn
	for i := range server.MaxConnsPerAddr {
		c := b.dial(loopback, client)
		a := b.exchange(c, bufio.NewReader(c), req{target: "/api/health"})
		want(t, "connection within the limit", a, 200, "")
		held = append(held, c)
		if n := b.srv.OpenConns(); n != i+1 {
			t.Fatalf("%d open, want %d", n, i+1)
		}
	}
	over := b.dial(loopback, "127.0.0.1:40001") // the same address, another port
	a := b.exchange(over, bufio.NewReader(over), req{target: "/api/health"})
	want(t, "17th connection of one address", a, 503, server.CodeOverloaded)
	if _, err := over.Read(make([]byte, 1)); err == nil || b.noticed(server.NoticeOverloaded) != 1 {
		t.Fatalf("the refused connection stays open (%v), notices %d", err, b.noticed(server.NoticeOverloaded))
	}
	// other addresses fill the rest
	for i := server.MaxConnsPerAddr; i < server.MaxConns; i++ {
		c := b.dial(loopback, "198.51.100."+strconv.Itoa(i/server.MaxConnsPerAddr)+":7")
		want(t, "another address", b.exchange(c, bufio.NewReader(c), req{target: "/api/health"}), 200, "")
		held = append(held, c)
	}
	last := b.dial(loopback, "203.0.113.5:9")
	want(t, "65th connection", b.exchange(last, bufio.NewReader(last), req{target: "/api/health"}), 503, server.CodeOverloaded)
	_ = held[0].Close()
	waitFor(t, "a closed connection frees its place", func() bool { return b.srv.OpenConns() == server.MaxConns-1 })
	again := b.dial(loopback, client)
	want(t, "after a close", b.exchange(again, bufio.NewReader(again), req{target: "/api/health"}), 200, "")
}

// KF-0278 (slowloris): a client that does not finish its headers is dropped by the header
// timer, and a body that does not arrive by the body timer (on the injected clock).
func TestSlowloris(t *testing.T) {
	b := newBedTimed(t, 150*time.Millisecond)
	c := b.dial(loopback, client)
	go func() { _, _ = io.WriteString(c, "GET /api/health HTTP/1.1\r\nHost: localhost\r\nX-Slow: ") }()
	rest, err := io.ReadAll(c) // returns when the server gives up and closes
	if err != nil && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("read: %v", err)
	}
	if strings.Contains(string(rest), "200 OK") {
		t.Fatalf("an unfinished request was answered: %q", rest)
	}
	waitFor(t, "the slow connection is gone", func() bool { return b.srv.OpenConns() == 0 })
}

func TestSlowBody(t *testing.T) {
	b := newBed(t, nil)
	c := b.dial(loopback, client)
	head := "POST /api/auth/login HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 50\r\n\r\n{\"username\":"
	go func() { _, _ = io.WriteString(c, head) }()
	if err := b.clk.BlockUntilPending(1, 0); err != nil { // the body timer is set
		t.Fatal(err)
	}
	b.clk.Advance(31 * time.Second)
	raw, _ := io.ReadAll(c)
	if !strings.HasPrefix(string(raw), "HTTP/1.1 400 ") || !strings.Contains(string(raw), `"code":"invalid"`) {
		t.Fatalf("answer to a body that never came: %q", raw)
	}
	if b.login.Stats().Failed != 0 {
		t.Fatal("the login ran on half a body")
	}
}

// F-04e 4.2: the request line and headers end at 16 KiB, a JSON body at 64 KiB.
func TestSizeLimits(t *testing.T) {
	b := newBed(t, nil)
	want(t, "8 KiB of headers", b.get("/api/health", "X-Fill: "+strings.Repeat("a", 8<<10)), 200, "")
	if a := b.get("/api/health", "X-Fill: "+strings.Repeat("a", 17<<10)); a.status != 431 {
		t.Fatalf("17 KiB of headers: %d", a.status)
	}
	var many []string
	for range 70 {
		many = append(many, "X-One: 1")
	}
	want(t, "70 headers", b.get("/api/health", many...), 400, server.CodeInvalid)
	big := `{"username":"admin","password":"` + strings.Repeat("a", 64<<10) + `"}`
	a := b.post("/api/auth/login", big)
	want(t, "body over 64 KiB", a, 413, server.CodePayloadTooLarge)
	a = b.do(req{method: "POST", target: "/api/auth/login", body: "5\r\n{\"a\":\r\n" + "10000\r\n" + strings.Repeat(" ", 65536) + "\r\n0\r\n\r\n",
		headers: []string{"Transfer-Encoding: chunked", "Content-Type: application/json"}})
	want(t, "chunked body over 64 KiB", a, 413, server.CodePayloadTooLarge)
	if b.login.Stats().Failed != 0 {
		t.Fatal("the login ran")
	}
}

// S01g-SEC-1, verifier's repro (TestVerifyUntrustedPeersStarveTrusted): 64 connections from
// an untrusted network, each answered 403 or turned away 503 by its own pool, and the
// trusted owner still gets 200.
func TestUntrustedPeersCannotStarveTrusted(t *testing.T) {
	b := newBed(t, func(c *server.Config) { c.Trust = trustOf })
	var held []net.Conn
	for i := range server.MaxConns {
		c := b.dial("192.0.2.1:80", "203.0.113."+strconv.Itoa(1+i/server.MaxConnsPerAddr)+":7")
		a := b.exchange(c, bufio.NewReader(c), req{target: "/api/health", local: "192.0.2.1:80"})
		if a.status != 403 && a.status != 503 {
			t.Fatalf("untrusted connection %d: status %d", i, a.status)
		}
		held = append(held, c)
	}
	c := b.dial(loopback, client)
	a := b.exchange(c, bufio.NewReader(c), req{target: "/api/health"})
	if a.status != 200 {
		t.Fatalf("trusted owner refused after %d untrusted connections: status %d", len(held), a.status)
	}
}

// S01g-SEC-1: connections from a network that is not trusted (an unknown one included) have
// their own pool of MaxUntrustedConns, MaxUntrustedPerAddr from one address.
func TestUntrustedPoolSeparate(t *testing.T) {
	b := newBed(t, func(c *server.Config) { c.Trust = trustOf })
	var held []net.Conn
	for i := range server.MaxUntrustedConns {
		c := b.dial("192.0.2.1:80", "203.0.113."+strconv.Itoa(1+i/server.MaxUntrustedPerAddr)+":7")
		a := b.exchange(c, bufio.NewReader(c), req{target: "/api/health", local: "192.0.2.1:80"})
		want(t, "untrusted within its pool", a, 403, server.CodeUntrustedNetwork)
		held = append(held, c)
	}
	over := b.dial("192.0.2.1:80", "203.0.113.200:7")
	a := b.exchange(over, bufio.NewReader(over), req{target: "/api/health", local: "192.0.2.1:80"})
	want(t, "untrusted pool full", a, 503, server.CodeOverloaded)
	unk := b.dial("198.18.0.1:80", "203.0.113.201:7")
	a = b.exchange(unk, bufio.NewReader(unk), req{target: "/api/health", local: "198.18.0.1:80"})
	want(t, "unknown network counts in the untrusted pool", a, 503, server.CodeOverloaded)
	if n := b.srv.OpenConns(); n != server.MaxUntrustedConns {
		t.Fatalf("%d open, want %d", n, server.MaxUntrustedConns)
	}
	_ = held[0].Close()
	waitFor(t, "a closed untrusted connection frees its place", func() bool { return b.srv.OpenConns() == server.MaxUntrustedConns-1 })
	again := b.dial("192.0.2.1:80", "203.0.113.200:7")
	a = b.exchange(again, bufio.NewReader(again), req{target: "/api/health", local: "192.0.2.1:80"})
	want(t, "after a close", a, 403, server.CodeUntrustedNetwork)
}

// S01g-SEC-1: an untrusted IPv6 peer is counted by its /64, so new addresses in one /64 do
// not get past the per-address cap.
func TestUntrustedV6PerPrefix(t *testing.T) {
	b := newBed(t, func(c *server.Config) { c.Trust = trustOf })
	var held []net.Conn
	for i := range server.MaxUntrustedPerAddr {
		c := b.dial("192.0.2.1:80", "[2001:db8:1:2::"+strconv.Itoa(i+1)+"]:7")
		a := b.exchange(c, bufio.NewReader(c), req{target: "/api/health", local: "192.0.2.1:80"})
		want(t, "v6 within the cap", a, 403, server.CodeUntrustedNetwork)
		held = append(held, c)
	}
	same := b.dial("192.0.2.1:80", "[2001:db8:1:2:ffff::9]:7")
	a := b.exchange(same, bufio.NewReader(same), req{target: "/api/health", local: "192.0.2.1:80"})
	want(t, "same /64", a, 503, server.CodeOverloaded)
	other := b.dial("192.0.2.1:80", "[2001:db8:1:3::1]:7")
	a = b.exchange(other, bufio.NewReader(other), req{target: "/api/health", local: "192.0.2.1:80"})
	want(t, "another /64", a, 403, server.CodeUntrustedNetwork)
	if len(held) != server.MaxUntrustedPerAddr {
		t.Fatal("held")
	}
}
