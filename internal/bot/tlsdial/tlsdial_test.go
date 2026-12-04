package tlsdial

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

// start is the fake clock's wall time; certificates are made around it.
var start = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

const hangLimit = 30 * time.Second

// authority is a test CA.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newAuthority(t *testing.T, name string) *authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: start.Add(-time.Hour), NotAfter: start.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &authority{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// leaf is a server certificate for name, valid from notBefore to notAfter.
func (a *authority) leaf(t *testing.T, name string, notBefore, notAfter time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: notBefore, NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// server is a loopback listener that serves each connection with handle.
type server struct {
	ln    net.Listener
	mu    sync.Mutex
	asked []string // the addresses the dial function was asked for
}

func serve(t *testing.T, handle func(net.Conn)) *server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go accept(ln, handle)
	return &server{ln: ln}
}

// accept serves every connection of ln with handle, each on its own goroutine.
func accept(ln net.Listener, handle func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = c.Close() }()
			handle(c)
		}()
	}
}

// tlsServer answers a completed handshake with one line.
func tlsServer(t *testing.T, cfg *tls.Config) *server {
	return serve(t, func(c net.Conn) {
		s := tls.Server(c, cfg)
		if s.Handshake() == nil {
			_, _ = io.WriteString(s, "served\n")
		}
	})
}

// dial is the test's TCP dial: whatever address is asked, it notes it and connects to the
// loopback listener.
func (s *server) dial(ctx context.Context, address string) (net.Conn, error) {
	s.mu.Lock()
	s.asked = append(s.asked, address)
	s.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, "tcp", s.ln.Addr().String())
}

// try dials the server with the given roots and returns the code ("" for a connection that
// read the server's line).
func try(t *testing.T, s *server, rootsPEM []byte) Code {
	t.Helper()
	pool, _, err := Roots(rootsPEM)
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(tclock.New(start, nil), pool, s.dial)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := d.Dial(tier.RealDeadline(t, hangLimit))
	if err != nil {
		if conn != nil {
			t.Error("a refused dial returned a connection")
		}
		if text := err.Error(); text != "tlsdial: "+string(CodeOf(err)) {
			t.Errorf("the error's text is not its code: %q", text)
		}
		return CodeOf(err)
	}
	defer func() { _ = conn.Close() }()
	line := make([]byte, 7)
	if _, err := io.ReadFull(conn, line); err != nil || string(line) != "served\n" {
		t.Fatalf("no line from the server: %q %v", line, err)
	}
	return ""
}

func valid(t *testing.T, a *authority, name string) *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{a.leaf(t, name, start.Add(-time.Minute), start.Add(time.Hour))}, MinVersion: tls.VersionTLS12}
}

// D5: the built-in root is the recorded one and nothing else.
func TestPinnedRootIsTheRecordedOne(t *testing.T) {
	block, rest := pem.Decode(builtin)
	if block == nil || len(trimSpace(rest)) != 0 {
		t.Fatal("the built-in set is not one PEM certificate")
	}
	sum := sha256.Sum256(block.Bytes)
	if hex.EncodeToString(sum[:]) != BuiltinSHA256 {
		t.Fatalf("the pinned root's SHA-256 is %x", sum)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.Subject.CommonName != "Go Daddy Root Certificate Authority - G2" || !cert.IsCA || cert.NotAfter.Year() != 2037 {
		t.Fatalf("the pinned root: %v %v", cert.Subject, err)
	}
	if _, n, err := Roots(nil); err != nil || n != 1 {
		t.Fatalf("built-in roots: %d %v", n, err)
	}
}

// B-R12: a server with a certificate for the host under the pinned root is served, and the
// dial function is asked for the one host and port only.
func TestVerifiedHandshake(t *testing.T) {
	ca := newAuthority(t, "test root")
	s := tlsServer(t, valid(t, ca, Host))
	if code := try(t, s, ca.pem); code != "" {
		t.Fatalf("a valid server: %s", code)
	}
	if len(s.asked) != 1 || s.asked[0] != Host+":443" {
		t.Errorf("asked for %v", s.asked)
	}
}

// B-R12, attack test 6: another root, the built-in root against a test server, another name, a
// certificate that expired or is not yet valid, and TLS 1.1 are refused with their code.
func TestWrongRootRefused(t *testing.T) {
	ca, other := newAuthority(t, "test root"), newAuthority(t, "test root")
	s := tlsServer(t, valid(t, other, Host))
	if code := try(t, s, ca.pem); code != CodeUntrusted {
		t.Errorf("a certificate under another root with the same name: %q", code)
	}
	if code := try(t, s, nil); code != CodeUntrusted {
		t.Errorf("a test certificate against the built-in root: %q", code)
	}
}

func TestWrongNameRefused(t *testing.T) {
	ca := newAuthority(t, "test root")
	for _, name := range []string{reserved.Host("api"), strings.TrimPrefix(Host, "api."), "x." + Host, "*.org"} {
		if code := try(t, tlsServer(t, valid(t, ca, name)), ca.pem); code != CodeUntrusted {
			t.Errorf("a certificate for %s: %q", name, code)
		}
	}
}

func TestExpiredRefused(t *testing.T) {
	ca := newAuthority(t, "test root")
	expired := &tls.Config{Certificates: []tls.Certificate{ca.leaf(t, Host, start.Add(-time.Hour), start.Add(-time.Second))}}
	early := &tls.Config{Certificates: []tls.Certificate{ca.leaf(t, Host, start.Add(time.Second), start.Add(time.Hour))}}
	if code := try(t, tlsServer(t, expired), ca.pem); code != CodeUntrusted {
		t.Errorf("an expired certificate: %q", code)
	}
	if code := try(t, tlsServer(t, early), ca.pem); code != CodeUntrusted {
		t.Errorf("a certificate not yet valid: %q", code)
	}
}

func TestOldProtocolRefused(t *testing.T) {
	ca := newAuthority(t, "test root")
	cfg := valid(t, ca, Host)
	cfg.MinVersion, cfg.MaxVersion = tls.VersionTLS10, tls.VersionTLS11 // #nosec G402 -- the old server under test
	if code := try(t, tlsServer(t, cfg), ca.pem); code != CodeTLS {
		t.Errorf("a TLS 1.1 server: %q", code)
	}
}

// B-R12, attack test 6: a plain HTTP answer is no connection, and port 80 is never asked for.
func TestPlainHTTPNeverDialled(t *testing.T) {
	ca := newAuthority(t, "test root")
	s := serve(t, func(c net.Conn) {
		_, _ = io.WriteString(c, "HTTP/1.1 301 Moved Permanently\r\nLocation: http://"+reserved.Host("other")+"/\r\nContent-Length: 0\r\n\r\n")
		_, _ = io.Copy(io.Discard, c)
	})
	if code := try(t, s, ca.pem); code != CodeTLS {
		t.Errorf("a plain HTTP answer: %q", code)
	}
	for _, a := range s.asked {
		if a != Host+":"+Port || strings.HasSuffix(a, ":80") {
			t.Errorf("asked for %s", a)
		}
	}
	// a dial that fails is offline
	pool, _, _ := Roots(ca.pem)
	d, _ := New(tclock.New(start, nil), pool, func(context.Context, string) (net.Conn, error) { return nil, io.EOF })
	if _, err := d.Dial(context.Background()); CodeOf(err) != CodeOffline {
		t.Errorf("a failed TCP dial: %v", err)
	}
	if _, err := New(nil, pool, s.dial); err == nil {
		t.Error("a dialer without a clock")
	}
}

// B-R12, attack test 6: proxy variables change nothing: the system dial connects straight to
// the address it is given, and the dialer still asks for the one host.
func TestProxyEnvIgnored(t *testing.T) {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "")
	ca := newAuthority(t, "test root")
	s := tlsServer(t, valid(t, ca, Host))
	system := SystemDial()
	s2 := &server{ln: s.ln}
	direct := func(ctx context.Context, address string) (net.Conn, error) {
		s2.asked = append(s2.asked, address)
		return system(ctx, s.ln.Addr().String())
	}
	pool, _, _ := Roots(ca.pem)
	d, _ := New(tclock.New(start, nil), pool, direct)
	conn, err := d.Dial(tier.RealDeadline(t, hangLimit))
	if err != nil {
		t.Fatalf("with proxy variables set: %v", err)
	}
	_ = conn.Close()
	if len(s2.asked) != 1 || s2.asked[0] != Host+":"+Port {
		t.Errorf("asked for %v", s2.asked)
	}
}

// D5: the roots file replaces the built-in set, and is refused whole unless it is 1 to 4 CA
// certificates.
func TestRootsFile(t *testing.T) {
	ca := newAuthority(t, "test root")
	leaf := ca.leaf(t, Host, start, start.Add(time.Hour))
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Certificate[0]})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})
	cases := map[string]struct {
		data []byte
		n    int
	}{
		"one":                {ca.pem, 1},
		"four":               {bytes.Repeat(ca.pem, 4), 4},
		"with white space":   {append([]byte("\n \r\n"), append(ca.pem, '\n', '\n')...), 1},
		"five":               {bytes.Repeat(ca.pem, 5), 0},
		"empty":              {[]byte{}, 0},
		"text":               {[]byte("not a certificate"), 0},
		"text after":         {append(append([]byte{}, ca.pem...), "trailing"...), 0},
		"a leaf":             {leafPEM, 0},
		"a key":              {keyPEM, 0},
		"a broken body":      {pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("broken")}), 0},
		"over the size":      {append(bytes.Repeat([]byte("\n"), MaxRootsBytes), ca.pem...), 0},
		"built-in when nil":  {nil, 1},
		"the built-in bytes": {builtin, 1},
	}
	for name, c := range cases {
		pool, n, err := Roots(c.data)
		if n != c.n || (err == nil) != (c.n > 0) || (pool == nil) != (c.n == 0) {
			t.Errorf("%s: %d certificates, %v", name, n, err)
		}
		if err != nil && CodeOf(err) != CodeRoots {
			t.Errorf("%s: code %s", name, CodeOf(err))
		}
	}
	// the file's set replaces the built-in one: only then is the test server trusted
	s := tlsServer(t, valid(t, ca, Host))
	if try(t, s, nil) != CodeUntrusted || try(t, s, ca.pem) != "" {
		t.Error("the roots file does not replace the built-in set")
	}
}

// names reports which of the texts in names text holds.
func names(text string, names ...string) []string {
	var found []string
	for _, n := range names {
		if strings.Contains(text, n) {
			found = append(found, n)
		}
	}
	return found
}

// B-R12, B-R01: no source of the bot can switch the certificate check off, only this package
// imports crypto/tls and crypto/x509, and nothing of the bot imports net/http or reads a proxy
// setting or the environment. The general build's client (S-11g, internal/bot/tgapi) is the
// one exception: net/http with the system's roots and no proxy (brief S-11 4.1 point 2), and
// its tls and x509 imports name the certificate errors only; it is not linked into the router
// build, and it too may not switch the check off or read the environment.
func TestOnlyThisPackageDoesTLS(t *testing.T) {
	switches := []string{"Insecure" + "SkipVerify", "VerifyPeer" + "Certificate", "Verify" + "Connection"}
	tlsImports := []string{`"crypto/tls"`, `"crypto/x509"`}
	refused := []string{`"net/http"`, "ProxyFromEnvironment", "Getenv", "LookupEnv", "Environ("}
	read := 0
	for _, root := range []string{"..", "../../../cmd/nmb-bot"} {
		files, err := bottest.Sources(root)
		if err != nil {
			t.Fatal(err)
		}
		for p, text := range files {
			read++
			if found := names(text, switches...); len(found) != 0 {
				t.Errorf("%s names a switch of the certificate check: %v", p, found)
			}
			if strings.HasSuffix(p, "_test.go") || strings.Contains(p, "bottest/") {
				continue
			}
			if strings.HasPrefix(p, "tgapi/") {
				errorIfFound(t, names(text, "ProxyFromEnvironment", "Getenv", "LookupEnv", "Environ("), "%s reads the environment: %v", p)
				continue // the general build's client (above); the switches were checked
			}
			if found := names(text, tlsImports...); len(found) != 0 && !strings.HasPrefix(p, "tlsdial/") {
				t.Errorf("%s imports TLS outside tlsdial: %v", p, found)
			}
			if found := names(text, refused...); len(found) != 0 {
				t.Errorf("%s imports net/http or reads the environment: %v", p, found)
			}
		}
	}
	if read < 40 {
		t.Errorf("only %d sources were read", read)
	}
}

// errorIfFound fails the test with format (p, found) when found names anything.
func errorIfFound(t *testing.T, found []string, format, p string) {
	t.Helper()
	if len(found) != 0 {
		t.Errorf(format, p, found)
	}
}
