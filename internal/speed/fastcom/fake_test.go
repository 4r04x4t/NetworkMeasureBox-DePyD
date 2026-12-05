//go:build !router

package fastcom

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeToken is an obviously fake token value.
const fakeToken = "FAKEtoken0000test"

// fakeReq is one request the fake read.
type fakeReq struct {
	Host, Method, Target string
	Header               textproto.MIMEHeader
}

// fakeFast is a scripted fast.com, api.fast.com and Open Connect servers on one TLS listener
// on loopback (brief 8.3).
type fakeFast struct {
	t      *testing.T
	ln     net.Listener
	tls    *tls.Config
	pool   *x509.CertPool
	mu     sync.Mutex
	reqs   []fakeReq
	wg     sync.WaitGroup
	page   string
	script string
	api    func() (int, string, string) // status, Retry-After, body
	oca    func(rq fakeReq) int         // status for an OCA request; 0 = serve
	failUp bool                         // a POST closes the connection and every later dial fails
	upSeen atomic.Bool
}

func targetsJSON(n int) string {
	var parts []string
	for i := 1; i <= n; i++ {
		parts = append(parts, fmt.Sprintf(`{"url":"https://ipv4-c00%d-tst00%d-ix.oca.example.net/speedtest?c=xx&n=1&v=1&e=1&t=SIGNED",`+
			`"location":{"city":"Testcity","country":"ZZ"}}`, i, i))
	}
	return `{"client":{"ip":"192.0.2.7","asn":"64500","isp":"Example ISP","location":{"city":"Testcity","country":"ZZ"}},` +
		`"targets":[` + strings.Join(parts, ",") + `]}`
}

func newFake(t *testing.T) *fakeFast {
	t.Helper()
	return newFakeWith(t, false)
}

// newFailUpFake is a fake whose uploads fail (failUp). Its listening socket gets a small
// receive buffer before any connection is accepted, so the window the client sees from the
// handshake on is small and the bytes the kernel acknowledges stay a few KiB, all sent at the
// upload's start, never inside its window. Set after accept (as before), the client's first
// window was the default one and how much it moved depended on when serve ran (the flaky
// TestPartial: up 152210 bit/s measured).
func newFailUpFake(t *testing.T) *fakeFast {
	t.Helper()
	return newFakeWith(t, true)
}

func newFakeWith(t *testing.T, failUp bool) *fakeFast {
	t.Helper()
	pool, cfg := testCA(t)
	var lc net.ListenConfig
	if failUp {
		lc.Control = smallRcvBuf
	}
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeFast{t: t, ln: ln, tls: cfg, pool: pool,
		page:   `<html><script defer src="/app-0a1b2c.js"></script></html>`,
		script: `x={apiEndpoint:"api.fast.com/netflix/speedtest/v2",token:"` + fakeToken + `",urlCount:5}`,
		api:    func() (int, string, string) { return 200, "", targetsJSON(5) },
		oca:    func(fakeReq) int { return 0 }, failUp: failUp}
	f.wg.Add(1)
	go f.accept()
	t.Cleanup(func() { _ = ln.Close(); f.wg.Wait() })
	return f
}

// failUpBuffer is the receive buffer of the fake's connections when the upload fails.
const failUpBuffer = 4096

func (f *fakeFast) accept() {
	defer f.wg.Done()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.wg.Add(1)
		go f.serve(c)
	}
}

// dial is the test's bound dialer: every address goes to the fake.
func (f *fakeFast) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	if f.upSeen.Load() {
		return nil, errors.New("unreachable")
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", f.ln.Addr().String())
}

func (f *fakeFast) requests() []fakeReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeReq(nil), f.reqs...)
}

func (f *fakeFast) count(host, prefix string) int {
	n := 0
	for _, r := range f.requests() {
		if (host == "" || r.Host == host) && strings.HasPrefix(r.Target, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeFast) serve(c net.Conn) {
	defer f.wg.Done()
	tc := tls.Server(c, f.tls)
	defer tc.Close()
	if tc.Handshake() != nil {
		return
	}
	br := bufio.NewReader(tc)
	w := bufio.NewWriterSize(tc, 64<<10)
	for {
		rq, err := readReq(br)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, rq)
		f.mu.Unlock()
		if !f.answer(br, w, rq) || w.Flush() != nil {
			if tcp, ok := c.(*net.TCPConn); ok && f.upSeen.Load() {
				_ = tcp.SetLinger(0) // a reset, as a dropped upload, not an orderly close
			}
			return
		}
	}
}

func readReq(br *bufio.Reader) (fakeReq, error) {
	tr := textproto.NewReader(br)
	line, err := tr.ReadLine()
	if err != nil {
		return fakeReq{}, err
	}
	p := strings.Fields(line)
	if len(p) != 3 {
		return fakeReq{}, fmt.Errorf("bad line")
	}
	h, err := tr.ReadMIMEHeader()
	if err != nil {
		return fakeReq{}, err
	}
	return fakeReq{Host: h.Get("Host"), Method: p[0], Target: p[1], Header: h}, nil
}

func reply(w *bufio.Writer, status int, extra, body string) {
	fmt.Fprintf(w, "HTTP/1.1 %d X\r\nContent-Length: %d\r\n%s\r\n%s", status, len(body), extra, body)
}

func (f *fakeFast) answer(br *bufio.Reader, w *bufio.Writer, rq fakeReq) bool {
	switch {
	case rq.Host == pageHost && rq.Target == "/":
		reply(w, 200, "", f.page)
	case rq.Host == pageHost:
		reply(w, 200, "", f.script)
	case rq.Host == apiHost:
		st, ra, body := f.api()
		extra := ""
		if ra != "" {
			extra = "Retry-After: " + ra + "\r\n"
		}
		reply(w, st, extra, body)
	default:
		return f.ocaAnswer(br, w, rq)
	}
	return true
}

func (f *fakeFast) ocaAnswer(br *bufio.Reader, w *bufio.Writer, rq fakeReq) bool {
	if st := f.oca(rq); st != 0 {
		reply(w, st, "Retry-After: 120\r\n", "")
		return true
	}
	if rq.Method == "POST" {
		if f.failUp {
			f.upSeen.Store(true)
			return false
		}
		n, _ := strconv.ParseInt(rq.Header.Get("Content-Length"), 10, 64)
		if _, err := io.CopyN(io.Discard, br, n); err != nil {
			return false
		}
		reply(w, 200, "", "")
		return true
	}
	if strings.Contains(rq.Target, "/range/0-0?") {
		reply(w, 200, "", "x")
		return true
	}
	const size = 26214401
	fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", size)
	buf := make([]byte, 64<<10)
	for left := size; left > 0; {
		n, err := w.Write(buf[:min(left, len(buf))])
		left -= n
		if err != nil {
			return false
		}
	}
	return true
}

// testCA is a CA and a server certificate for the fake's names (tests only).
func testCA(t *testing.T) (*x509.CertPool, *tls.Config) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: now, NotAfter: now.AddDate(20, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "fake"},
		NotBefore: now, NotAfter: now.AddDate(20, 0, 0), DNSNames: []string{pageHost, apiHost, "*.oca.example.net"},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return pool, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion: tls.VersionTLS12}
}
