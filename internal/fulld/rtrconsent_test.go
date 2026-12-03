//go:build !router

package fulld

import (
	"bufio"
	"bytes"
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
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed/rtr"
	tclock "nmb/internal/testbed/clock"
)

// termsServer is RTR's settings call over TLS on loopback for the name control.test: it
// answers the terms and records whether a client UUID or an acceptance was sent.
func termsServer(t *testing.T) (addr string, pool *x509.CertPool, bodies *[]string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	from, to := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "control.test"},
		NotBefore: from, NotAfter: to, DNSNames: []string{"control.test"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool = x509.NewCertPool()
	pool.AddCert(cert)
	cfg := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	got := []string{}
	var wg sync.WaitGroup
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			serveTerms(tls.Server(c, cfg), &mu, &got)
		}
	}()
	return ln.Addr().String(), pool, &got
}

func serveTerms(c net.Conn, mu *sync.Mutex, got *[]string) {
	defer func() { _ = c.Close() }()
	rq, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		return
	}
	b, _ := io.ReadAll(io.LimitReader(rq.Body, 1<<16))
	mu.Lock()
	*got = append(*got, string(b))
	mu.Unlock()
	ans := `{"settings":[{"terms_and_conditions":{"version":231018,"url":"https://control.test/tc.html"}}],"error":[]}`
	_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nConnection: close\r\nContent-Length: "+
		strconv.Itoa(len(ans))+"\r\n\r\n"+ans)
}

// consentPlaces are bed places (a persistent file system, as the state folder must be) with the
// daemon's folder made.
func consentPlaces(t *testing.T) Places {
	t.Helper()
	p := bedPlaces(t)
	if err := os.Mkdir(filepath.Join(p.StateRoot, folderName), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func consentDeps(t *testing.T, p Places, uid int) RTRConsentDeps {
	addr, pool, _ := termsServer(t)
	return consentDepsAt(p, uid, addr, pool)
}

func consentDepsAt(p Places, uid int, addr string, pool *x509.CertPool) RTRConsentDeps {
	return RTRConsentDeps{Places: p, UID: uid, Clock: tclock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil),
		Read: func() (*debug.BuildInfo, bool) { return nil, false },
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
		Engine: func(deps rtr.Deps) (*rtr.Engine, error) {
			deps.Roots = pool
			return rtr.New(deps, rtr.Config{ControlURL: "https://control.test"})
		}}
}

// M-08 (owner, 2026-12-03): nmbd --rtr-accept reads the terms with no client UUID and no
// acceptance sent, and writes the consent file the daemon's engine reads (mode 0600).
func TestRTRAcceptWritesConsent(t *testing.T) {
	p := consentPlaces(t)
	addr, pool, bodies := termsServer(t)
	var out, errOut bytes.Buffer
	if code := RTRConsent(context.Background(), consentDepsAt(p, 0, addr, pool), false, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	path := filepath.Join(p.StateRoot, folderName, "rmbt-control.test.consent.json")
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(out.String(), "accepted terms version 231018") {
		t.Fatalf("consent %v %v %q", fi, err, out.String())
	}
	svc, _ := rtr.ParseControlURL("https://control.test")
	st := rtrState{o: StateOpener{Open: p.openState, Rule: p.fileRule()}}
	if c, ok := rtr.Consent(st, svc); !ok || c.TermsVersion != 231018 {
		t.Fatalf("daemon's reader sees %+v %v", c, ok)
	}
	if len(*bodies) != 1 || strings.Contains((*bodies)[0], `"uuid"`) || strings.Contains((*bodies)[0], `"terms_and_conditions_accepted":true`) {
		t.Fatalf("settings bodies %v", *bodies)
	}
	if code := RTRConsent(context.Background(), consentDeps(t, p, 1000), false, &out, &errOut); code == 0 {
		t.Fatal("a non-root caller accepted")
	}
}

// M-08: nmbd --rtr-withdraw removes the consent, the client UUID and the loop series; a second
// withdraw finds nothing and still succeeds.
func TestRTRWithdrawRemovesState(t *testing.T) {
	p := consentPlaces(t)
	dir := filepath.Join(p.StateRoot, folderName)
	for _, n := range []string{"rmbt-control.test.consent.json", "rmbt-control.test.uuid", "rmbt-control.test.loop.json"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := consentDeps(t, p, 0)
	var out, errOut bytes.Buffer
	for i := 0; i < 2; i++ {
		if code := RTRConsent(context.Background(), d, true, &out, &errOut); code != 0 {
			t.Fatalf("withdraw %d: exit %d %s", i, code, errOut.String())
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, "rmbt-*"))
	if len(left) != 0 || !strings.Contains(out.String(), "withdrawn") {
		t.Fatalf("left %v out %q", left, out.String())
	}
	if code := RTRConsent(context.Background(), consentDeps(t, p, 1000), true, &out, &errOut); code == 0 {
		t.Fatal("a non-root caller withdrew")
	}
}
