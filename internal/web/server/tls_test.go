//go:build !router

package server_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/server"
)

// testCert is a made-up certificate for "localhost", valid around the fake clock's date.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

func certTime() time.Time { return time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC) }

// REQ-RM-0032, REQ-PP-0039 (brief Q4): HTTP/2 with TLS, never without; TLS 1.2 at least; the
// session cookie is Secure over TLS.
func TestH2OnlyWithTLS(t *testing.T) {
	cert, pool := testCert(t)
	b := newBed(t, func(c *server.Config) {
		// #nosec G402 -- the test gives a too-low minimum on purpose: the server must raise it to TLS 1.2
		c.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, Time: certTime, MinVersion: tls.VersionTLS10}
	})
	clientTLS := &tls.Config{RootCAs: pool, ServerName: "localhost", Time: certTime, MinVersion: tls.VersionTLS12}
	tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: clientTLS,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return b.dial(loopback, client), nil }}
	defer tr.CloseIdleConnections()
	b.clk.Advance(time.Second)
	body := strings.NewReader(`{"username":"admin","password":"` + password + `"}`)
	post, err := http.NewRequestWithContext(t.Context(), "POST", "https://localhost/api/auth/login", body)
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set("Content-Type", "application/json")
	resp, err := tr.RoundTrip(post)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.ProtoMajor != 2 || resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("over TLS: HTTP/%d, %d, cookie %q", resp.ProtoMajor, resp.StatusCode, resp.Header.Get("Set-Cookie"))
	}
	if resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("headers over HTTP/2: %v", resp.Header)
	}
	// TLS 1.1 is refused although the given configuration allowed 1.0
	// #nosec G402 -- a client that offers TLS 1.1 at most, to prove the server refuses it
	old := tls.Client(b.dial(loopback, client), &tls.Config{RootCAs: pool, ServerName: "localhost", Time: certTime,
		MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11})
	if err := old.HandshakeContext(t.Context()); err == nil {
		t.Fatal("a TLS 1.1 handshake succeeded")
	}
	// without TLS the HTTP/2 preface gets no HTTP/2
	p := newBed(t, nil)
	c := p.dial(loopback, client)
	go func() { _, _ = io.WriteString(c, "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n") }()
	line, _ := bufio.NewReader(c).ReadString('\n')
	if !strings.HasPrefix(line, "HTTP/1.1 4") && !strings.HasPrefix(line, "HTTP/1.1 5") {
		t.Fatalf("plain HTTP/2 preface answered with %q", line)
	}
}

// F-04e 4.2 (KF-0279, fail closed): TLS switched on but not started serves only the failure:
// every /api/ address 503 tls_failed, every page the failure document, no login, no session.
func TestTLSFailClosed(t *testing.T) {
	e := &echo{}
	b := newBed(t, func(c *server.Config) { c.TLSFailed = true }, e.route("test.owner", "GET", "/api/test/owner", server.RoleOwner, server.RateRead))
	b.clk.Advance(time.Second)
	login := b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	want(t, "login", login, 503, server.CodeTLSFailed)
	if login.header.Get("Set-Cookie") != "" || b.login.Stats().OK != 0 {
		t.Fatal("a login over the plain listener")
	}
	for _, path := range []string{"/api/health", "/api/auth/session", "/api/test/owner", "/api/nothing"} {
		want(t, path, b.get(path), 503, server.CodeTLSFailed)
	}
	for _, path := range []string{"/", "/speed", "/nothing"} {
		a := b.get(path)
		if a.status != 503 || !strings.Contains(string(a.body), `data-code="tls_failed"`) || strings.Contains(string(a.body), "<script") {
			t.Fatalf("%s: %d %s", path, a.status, a.body)
		}
	}
	if e.runs.Load() != 0 {
		t.Fatal("a handler ran")
	}
	if _, err := server.New(server.Config{Clock: b.clk, UI: loadUI(t), Auth: b.login, Health: func() string { return "ok" },
		Getuid: func() int { return 1000 }, TLS: &tls.Config{MinVersion: tls.VersionTLS12}, TLSFailed: true}); err == nil {
		t.Fatal("TLS set and failed at once was accepted")
	}
}
