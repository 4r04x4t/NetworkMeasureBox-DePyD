//go:build !router

package server_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"nmb/internal/web/server"
)

// Verifier (S-01g round 2): "OPTIONS *" is answered by net/http's general options handler with
// 200 and no security headers, before the network and Host checks. Fails on ec9802b.
func TestVerifyOptionsStarChecked(t *testing.T) {
	b := newBed(t, nil)
	a := b.do(req{method: "OPTIONS", target: "*", local: untrusted, remote: farClient, host: "evil.example"})
	if a.status == 200 || a.header.Get("Content-Security-Policy") == "" {
		t.Fatalf("OPTIONS * from an untrusted network with a foreign Host: %d, CSP %q", a.status,
			a.header.Get("Content-Security-Policy"))
	}
}

// Verifier: kills the mutants "zone check removed" and "Unmap removed" in host.go, which the
// package's own tests let survive.
func TestVerifyHostZoneAndMapped(t *testing.T) {
	local := netip.MustParseAddr("192.0.2.1")
	for h, want := range map[string]bool{"[::1%25lo]": false, "[::1%lo]": false,
		"[::ffff:192.0.2.1]": true, "[::ffff:192.0.2.1]:80": true} {
		if got := server.HostAllowed(h, local, nil); got != want {
			t.Errorf("%s: %v, want %v", h, got, want)
		}
	}
}

// h2Transports are n HTTP/2 clients of b, one connection each, each checked to speak HTTP/2.
func h2Transports(t *testing.T, b *bed, clientTLS *tls.Config, n int) []*http.Transport {
	t.Helper()
	var trs []*http.Transport
	for range n {
		tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: clientTLS, MaxConnsPerHost: 1,
			HTTP2:       &http.HTTP2Config{StrictMaxConcurrentRequests: true},
			DialContext: func(context.Context, string, string) (net.Conn, error) { return b.dial(loopback, client), nil }}
		t.Cleanup(tr.CloseIdleConnections)
		r0, _ := http.NewRequestWithContext(t.Context(), "GET", "https://localhost/api/health", nil)
		resp, err := tr.RoundTrip(r0)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.ProtoMajor != 2 {
			t.Fatalf("HTTP/%d, want HTTP/2", resp.ProtoMajor)
		}
		trs = append(trs, tr)
	}
	return trs
}

// Verifier (S-01g security, KF-0273/KF-0278): over TLS the server speaks HTTP/2 with net/http's
// default of 250 concurrent streams per connection. The connection limits (64 in all, 16 per
// address) then no longer bound the requests in flight: one connection holds far more than
// 16 login bodies that are being read (class l has no rate table here).
func TestVerifyH2StreamsUnbounded(t *testing.T) {
	cert, pool := testCert(t)
	b := newBed(t, func(c *server.Config) {
		c.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, Time: certTime, MinVersion: tls.VersionTLS12}
	})
	clientTLS := &tls.Config{RootCAs: pool, ServerName: "localhost", Time: certTime, MinVersion: tls.VersionTLS12}
	// MaxConnsPerAddr connections from one address, each with MaxStreamsPerConn login streams:
	// without a bound on the bodies, all of them are read at once.
	const conns, perConn = server.MaxConnsPerAddr, server.MaxStreamsPerConn
	const streams = conns * perConn
	trs := h2Transports(t, b, clientTLS, conns)
	// Every stream ends in a known state: its body is being read (it stays there, the body never
	// ends), or its round trip returned (503 "overloaded"). The test waits until all of them
	// are accounted for, so it does not depend on timing.
	var returned atomic.Int64
	var writers []*io.PipeWriter
	for i := range streams {
		pr, pw := io.Pipe()
		writers = append(writers, pw)
		req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://localhost/api/auth/login", pr)
		req.Header.Set("Content-Type", "application/json")
		tr := trs[i/perConn]
		go func() {
			defer returned.Add(1)
			if resp, err := tr.RoundTrip(req); err == nil {
				_ = resp.Body.Close()
			}
		}()
		go func() { _, _ = pw.Write([]byte(`{"username":"admin",`)) }()
	}
	defer func() {
		for _, w := range writers {
			_ = w.Close()
		}
	}()
	reading := 0
	buf := make([]byte, 64<<20)
	waitFor(t, "every stream reads its body or returned", func() bool {
		reading = strings.Count(string(buf[:runtime.Stack(buf, true)]), "server.(*Server).readBody(")
		return reading+int(returned.Load()) >= streams
	})
	if reading > server.MaxConnsPerAddr {
		t.Fatalf("%d open connection(s) (limit %d per address) carry %d login bodies being read at once",
			b.srv.OpenConns(), server.MaxConnsPerAddr, reading)
	}
	if reading == 0 {
		t.Fatal("no body was read at all; the test proves nothing")
	}
}

// Fix round 3 (V2-3): a handler that aborts with http.ErrAbortHandler cuts the connection; it is
// neither answered with 500 "internal" nor counted as a panic.
func TestAbortHandlerNotAPanic(t *testing.T) {
	b := newBed(t, nil, server.Route{ID: "test.abort", Method: "GET", Pattern: "/api/test/abort", Role: server.RoleAnyone,
		Rate: server.RateRead, Handler: func(*server.Request) server.Answer { panic(http.ErrAbortHandler) }})
	c := b.dial(loopback, client)
	defer func() { _ = c.Close() }()
	go func() { _, _ = io.WriteString(c, "GET /api/test/abort HTTP/1.1\r\nHost: localhost\r\n\r\n") }()
	if resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "GET"}); err == nil {
		t.Fatalf("an aborted handler was answered: %d", resp.StatusCode)
	}
	if n := b.noticed(server.NoticePanic); n != 0 {
		t.Fatalf("an aborted handler counted %d panic(s)", n)
	}
	want(t, "the server lives on", b.get("/api/health"), 200, "")
}
