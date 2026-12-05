package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// testServer is a small SMTP server on loopback for the tests: implicit TLS, STARTTLS, or a
// plain server that offers no STARTTLS. It records what it saw.
type testServer struct {
	ln                     net.Listener
	cfg                    *tls.Config
	implicit               bool
	noTLS                  bool
	mu                     sync.Mutex
	authPlain, authInClear bool
	data                   string
	roots                  *x509.CertPool
	rcpt                   []string
}

func testCert(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func newServer(t *testing.T, cert tls.Certificate, implicit, noTLS bool) *testServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{ln: ln, cfg: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, implicit: implicit, noTLS: noTLS}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *testServer) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", s.ln.Addr().String())
}

// session is one connection of the test server.
type session struct {
	s      *testServer
	c      net.Conn
	r      *bufio.Reader
	secure bool
}

func (x *session) say(l string) { _, _ = x.c.Write([]byte(l + "\r\n")) }

// upgrade turns the connection into TLS.
func (x *session) upgrade() bool {
	tc := tls.Server(x.c, x.s.cfg)
	if tc.Handshake() != nil {
		return false
	}
	x.c, x.r, x.secure = tc, bufio.NewReader(tc), true
	return true
}

func (s *testServer) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	x := &session{s: s, c: c, r: bufio.NewReader(c)}
	if s.implicit && !x.upgrade() {
		return
	}
	x.say("220 test ESMTP")
	for {
		line, err := x.r.ReadString('\n')
		if err != nil || !x.command(line) {
			return
		}
	}
}

// command answers one line; false ends the session.
func (x *session) command(line string) bool {
	cmd := strings.ToUpper(strings.TrimSpace(line))
	switch {
	case strings.HasPrefix(cmd, "EHLO"):
		x.say("250-test")
		if !x.secure && !x.s.noTLS {
			x.say("250-STARTTLS")
		}
		x.say("250 AUTH PLAIN")
	case cmd == "STARTTLS":
		x.say("220 go")
		return x.upgrade()
	case strings.HasPrefix(cmd, "AUTH PLAIN"):
		x.auth(line)
	case strings.HasPrefix(cmd, "MAIL FROM"):
		x.say("250 ok")
	case strings.HasPrefix(cmd, "RCPT TO"):
		x.s.mu.Lock()
		x.s.rcpt = append(x.s.rcpt, strings.TrimSpace(line[8:]))
		x.s.mu.Unlock()
		x.say("250 ok")
	case cmd == "DATA":
		x.data()
	case cmd == "QUIT":
		x.say("221 bye")
		return false
	default:
		x.say("502 no")
	}
	return true
}

func (x *session) auth(line string) {
	x.s.mu.Lock()
	x.s.authPlain, x.s.authInClear = true, x.s.authInClear || !x.secure
	x.s.mu.Unlock()
	f := strings.Fields(strings.TrimSpace(line))
	dec, _ := base64.StdEncoding.DecodeString(f[len(f)-1])
	if string(dec) == "\x00user\x00secret" {
		x.say("235 ok")
		return
	}
	x.say("535 no")
}

func (x *session) data() {
	x.say("354 go")
	var b strings.Builder
	for {
		l, err := x.r.ReadString('\n')
		if err != nil || l == ".\r\n" {
			break
		}
		b.WriteString(l)
	}
	x.s.mu.Lock()
	x.s.data = b.String()
	x.s.mu.Unlock()
	x.say("250 queued")
}
